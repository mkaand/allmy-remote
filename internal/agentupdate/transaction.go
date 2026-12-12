package agentupdate

import (
	"crypto/ed25519"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	pendingName   = "pending"
	completedName = "completed"
)

type Pending struct {
	root     string
	platform string
	manifest Manifest
	pkg      Package
}

// All transaction operations require an exclusively locked, private,
// installer-owned root and trusted destination paths. On Linux these must
// be root-controlled; never pass paths chosen by an unprivileged requester.
func privateDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("absolute transaction directory required")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("unsafe transaction directory")
	}
	return nil
}

func readBoundedFile(path string, max int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > max {
		return nil, errors.New("unsafe transaction metadata")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(data)) != st.Size() {
		return nil, errors.New("transaction metadata read failed")
	}
	return data, nil
}

func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}

// BeginPending publishes the authenticated new set as a forward-only
// recovery marker. It consumes stage on success. No old files are retained.
func BeginPending(root string, stage Stage, candidate Candidate, current string, serverSequence uint64, key ed25519.PublicKey) error {
	if err := privateDirectory(root); err != nil {
		return err
	}
	if filepath.Dir(stage.Dir) != root || !strings.HasPrefix(filepath.Base(stage.Dir), ".allmy-update-") {
		return errors.New("stage outside transaction root")
	}
	if err := privateDirectory(stage.Dir); err != nil {
		return err
	}
	m, err := VerifyManifest(candidate.rawManifest, candidate.signature, key)
	if err != nil {
		return err
	}
	p, err := m.Candidate(current, candidate.Platform, serverSequence)
	if err != nil || candidate.Tag != tagPrefix+m.Version {
		return errors.New("ineligible pending release")
	}
	if err := VerifyStage(stage.Dir, p, candidate.Platform); err != nil {
		return err
	}
	for _, name := range []string{pendingName, completedName} {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("existing transaction requires reconciliation")
		}
	}
	dir, err := os.MkdirTemp(root, ".allmy-transaction-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := writeNewFile(filepath.Join(dir, "manifest.json"), candidate.rawManifest); err != nil {
		return err
	}
	if err := writeNewFile(filepath.Join(dir, "manifest.sig"), candidate.signature); err != nil {
		return err
	}
	if err := durableRename(stage.Dir, filepath.Join(dir, "binaries")); err != nil {
		return err
	}
	return durableRename(dir, filepath.Join(root, pendingName))
}

// OpenPending reauthenticates the marker and every new binary before recovery.
// Equal versions are allowed only here, because the GUI may already have
// been replaced before completion was recorded. Compatibility was checked at
// the commit boundary; recovery must not depend on the server being reachable.
func OpenPending(root, current, platform string, key ed25519.PublicKey) (*Pending, error) {
	if err := privateDirectory(root); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, pendingName)
	if err := privateDirectory(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 3 {
		return nil, errors.New("invalid pending transaction contents")
	}
	raw, err := readBoundedFile(filepath.Join(dir, "manifest.json"), MaxManifest)
	if err != nil {
		return nil, err
	}
	sig, err := readBoundedFile(filepath.Join(dir, "manifest.sig"), ed25519.SignatureSize)
	if err != nil {
		return nil, err
	}
	m, err := VerifyManifest(raw, sig, key)
	if err != nil {
		return nil, err
	}
	old, err := ParseVersion(current)
	if err != nil {
		return nil, err
	}
	next, err := ParseVersion(m.Version)
	if err != nil || old.NewerThan(next) {
		return nil, errors.New("pending release is no longer eligible")
	}
	p, ok := m.Platforms[platform]
	if !ok || expectedAsset(platform) == "" {
		return nil, errors.New("invalid pending platform")
	}
	binaries := filepath.Join(dir, "binaries")
	if err := privateDirectory(binaries); err != nil {
		return nil, err
	}
	if err := VerifyStage(binaries, p, platform); err != nil {
		return nil, err
	}
	return &Pending{root: root, platform: platform, manifest: m, pkg: p}, nil
}

func (p *Pending) Version() string { return p.manifest.Version }

func (p *Pending) order() []string {
	// GUI last: if replacement stops early, the previous GUI can still
	// discover the marker and finish the new set on its next launch.
	if p.platform == "windows/amd64" {
		return []string{"allmy-agent.exe", "allmy-remote.exe"}
	}
	return []string{"allmy-agent", "allmy-credential-broker", "allmy-remote"}
}

func (p *Pending) validateTargets(targets map[string]string) error {
	names := p.order()
	if len(targets) != len(names) {
		return errors.New("incomplete install targets")
	}
	for _, name := range names {
		path := targets[name]
		if !filepath.IsAbs(path) || filepath.Base(path) != name {
			return errors.New("invalid install target")
		}
		if err := privateDirectory(filepath.Dir(path)); err != nil {
			return err
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("missing or unsafe installed file")
		}
	}
	return nil
}

func fileMatches(path string, want File) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != want.Bytes {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return verifyReader(f, want, MaxBinary) == nil
}

func removeReservedFile(path string) error {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("unsafe reserved replacement path")
	}
	return os.Remove(path)
}

func prepareReplacement(source, target string, want File) error {
	// This exact reserved sibling is used only during an authenticated
	// pending transaction. An interrupted attempt can be safely overwritten.
	if err := removeReservedFile(target); err != nil {
		return err
	}
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(dst, io.LimitReader(src, want.Bytes+1))
	modeErr := dst.Chmod(0755)
	syncErr := dst.Sync()
	closeErr := dst.Close()
	if copyErr != nil || modeErr != nil || syncErr != nil || closeErr != nil || n != want.Bytes || !fileMatches(target, want) {
		_ = os.Remove(target)
		return errors.New("replacement staging failed")
	}
	return nil
}

func replacementPath(target string) string { return target + ".allmy-update-new" }

// Install pre-stages every needed new executable before the first replacement.
// The pending directory stays intact on any error, allowing a later forward
// recovery. The caller must quiesce all affected processes before calling it.
func (p *Pending) Install(targets map[string]string) error {
	return p.install(targets, durableRename)
}

func (p *Pending) install(targets map[string]string, replace func(string, string) error) error {
	if err := p.validateTargets(targets); err != nil {
		return err
	}
	binaries := filepath.Join(p.root, pendingName, "binaries")
	if err := VerifyStage(binaries, p.pkg, p.platform); err != nil {
		return err
	}
	var prepared []string
	defer func() {
		for _, path := range prepared {
			_ = removeReservedFile(replacementPath(path))
		}
	}()
	for _, name := range p.order() {
		target := targets[name]
		next := replacementPath(target)
		if fileMatches(target, p.pkg.Binaries[name]) {
			if err := removeReservedFile(next); err != nil {
				return err
			}
			continue
		}
		if err := prepareReplacement(filepath.Join(binaries, name), next, p.pkg.Binaries[name]); err != nil {
			return err
		}
		prepared = append(prepared, target)
	}
	for _, target := range prepared {
		if err := replace(replacementPath(target), target); err != nil {
			return err
		}
	}
	return p.VerifyInstalled(targets)
}

func (p *Pending) VerifyInstalled(targets map[string]string) error {
	if err := p.validateTargets(targets); err != nil {
		return err
	}
	for _, name := range p.order() {
		if !fileMatches(targets[name], p.pkg.Binaries[name]) {
			return errors.New("installed executable set does not match signed release")
		}
	}
	return nil
}

// Finish is called only after installed files and platform-specific bookkeeping
// are verified. Renaming first prevents a partially deleted marker from being
// mistaken for an interrupted installation.
func (p *Pending) Finish(targets map[string]string) error {
	if err := p.VerifyInstalled(targets); err != nil {
		return err
	}
	completed := filepath.Join(p.root, completedName)
	if _, err := os.Lstat(completed); !errors.Is(err, os.ErrNotExist) {
		return errors.New("completed transaction requires cleanup")
	}
	if err := durableRename(filepath.Join(p.root, pendingName), completed); err != nil {
		return err
	}
	return CleanCompleted(p.root)
}

// CleanCompleted removes only the reserved completed-transaction directory.
// Caller must still own the exclusive private transaction root.
func CleanCompleted(root string) error {
	if err := privateDirectory(root); err != nil {
		return err
	}
	path := filepath.Join(root, completedName)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := privateDirectory(path); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

// PrepareWindowsHelper copies only the authenticated new GUI into the fixed
// helper path. The helper is outside the pending directory so Finish can
// remove the recovery data while the helper is running.
func (p *Pending) PrepareWindowsHelper() (string, error) {
	if p.platform != "windows/amd64" {
		return "", errors.New("Windows helper requires a Windows release")
	}
	path := filepath.Join(p.root, "allmy-update-helper.exe")
	if err := prepareReplacement(filepath.Join(p.root, pendingName, "binaries", "allmy-remote.exe"), path, p.pkg.Binaries["allmy-remote.exe"]); err != nil {
		return "", err
	}
	return path, nil
}

func (p *Pending) VerifyWindowsHelper(path string) error {
	if p.platform != "windows/amd64" || !fileMatches(path, p.pkg.Binaries["allmy-remote.exe"]) {
		return errors.New("update helper does not match authenticated release")
	}
	return nil
}

// These names are created only by os.MkdirTemp inside the dedicated updater
// root. The caller must hold its exclusive installation or agent lock and
// ensure no staging worker is still running.
var abandonedStageName = regexp.MustCompile("^\\.allmy-(update|transaction)-[0-9]+$")

func CleanAbandoned(root string) error {
	if err := privateDirectory(root); err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !abandonedStageName.MatchString(entry.Name()) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if err := privateDirectory(path); err != nil {
			return err
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return CleanCompleted(root)
}
