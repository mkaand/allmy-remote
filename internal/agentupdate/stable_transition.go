package agentupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// ReviewedWindowsTransition is an explicit ordinary-user maintenance
// operation. The caller must independently verify the exact accepted CI
// artifact and old/new hashes, quiesce the installed agents and own their
// existing exclusive lock. This does not replace signed update discovery.
// No network, process launch, credential access, backup or rollback.
func ReviewedWindowsTransition(source, destination string, previous, next map[string]string) error {
	return reviewedWindowsTransition(source, destination, previous, next, durableRename)
}

func reviewedWindowsTransition(source, destination string, previous, next map[string]string, replace func(string, string) error) error {
	if privateDirectory(source) != nil || privateDirectory(destination) != nil || len(previous) != 2 || len(next) != 2 {
		return errors.New("invalid reviewed transition paths or binary set")
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	destinationInfo, err := os.Stat(destination)
	if err != nil || os.SameFile(sourceInfo, destinationInfo) {
		return errors.New("transition staging and installation must differ")
	}
	names := []string{"allmy-agent.exe", "allmy-remote.exe"}
	descriptors := make(map[string]File, len(names))
	for _, name := range names {
		oldHash, newHash := previous[name], next[name]
		if !digestPattern.MatchString(oldHash) || !digestPattern.MatchString(newHash) || oldHash == newHash {
			return errors.New("invalid independently reviewed binary identities")
		}
		src, dst := filepath.Join(source, name), filepath.Join(destination, name)
		info, err := os.Lstat(src)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("unsafe reviewed source binary")
		}
		want := File{SHA256: newHash, Bytes: info.Size()}
		if !validFile(want, MaxBinary) || !fileMatches(src, want) {
			return errors.New("reviewed source binary mismatch")
		}
		installed, err := os.Lstat(dst)
		if err != nil || !installed.Mode().IsRegular() || os.SameFile(info, installed) {
			return errors.New("unsafe installed binary")
		}
		actual, err := reviewedBinaryHash(dst)
		if err != nil || (actual != oldHash && actual != newHash) {
			return errors.New("installed binary is neither reviewed old nor new")
		}
		// Do not silently remove an unknown reserved sibling. Exact new
		// content can remain after an interruption and is safe to resume.
		tmp := replacementPath(dst)
		if _, err := os.Lstat(tmp); err == nil {
			if !fileMatches(tmp, want) {
				return errors.New("unknown replacement file requires local review")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		descriptors[name] = want
	}
	var prepared []string
	defer func() {
		for _, path := range prepared {
			_ = removeReservedFile(replacementPath(path))
		}
	}()
	for _, name := range names {
		dst := filepath.Join(destination, name)
		want := descriptors[name]
		if fileMatches(dst, want) {
			if err := removeReservedFile(replacementPath(dst)); err != nil {
				return err
			}
			continue
		}
		if err := prepareReplacement(filepath.Join(source, name), replacementPath(dst), want); err != nil {
			return err
		}
		prepared = append(prepared, dst)
	}
	for _, dst := range prepared {
		if err := replace(replacementPath(dst), dst); err != nil {
			return err
		}
	}
	for _, name := range names {
		if !fileMatches(filepath.Join(destination, name), descriptors[name]) {
			return errors.New("reviewed installed binary mismatch")
		}
	}
	return nil
}

func reviewedBinaryHash(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxBinary {
		return "", errors.New("invalid reviewed binary")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, MaxBinary+1))
	if err != nil || n != info.Size() {
		return "", errors.New("reviewed binary read failed")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
