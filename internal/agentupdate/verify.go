// Package agentupdate verifies release metadata and packages before installation.
// It deliberately does not execute downloaded code or alter installed files.
package agentupdate

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"
)

const (
	CheckInterval = 10 * time.Minute
	MaxManifest   = 64 * 1024
	MaxBinary     = 64 * 1024 * 1024
	MaxPackage    = 192 * 1024 * 1024
)

var (
	previewPattern  = regexp.MustCompile("^v?0[.]2[.]0-preview[.]([1-9][0-9]*)[.]([1-9][0-9]*)$")
	stablePattern   = regexp.MustCompile("^v?0[.]2[.]([1-9][0-9]*)$")
	revisionPattern = regexp.MustCompile("^[0-9a-f]{40}$")
	digestPattern   = regexp.MustCompile("^[0-9a-f]{64}$")
)

type Version struct {
	Sequence uint64
	Attempt  uint64
	Patch    uint64
}

func ParseVersion(value string) (Version, error) {
	if stable := stablePattern.FindStringSubmatch(value); stable != nil {
		patch, err := strconv.ParseUint(stable[1], 10, 64)
		if err != nil {
			return Version{}, errors.New("stable version overflow")
		}
		return Version{Patch: patch}, nil
	}
	m := previewPattern.FindStringSubmatch(value)
	if m == nil {
		return Version{}, errors.New("invalid release version")
	}
	s, e1 := strconv.ParseUint(m[1], 10, 64)
	a, e2 := strconv.ParseUint(m[2], 10, 64)
	if e1 != nil || e2 != nil {
		return Version{}, errors.New("preview version overflow")
	}
	return Version{Sequence: s, Attempt: a}, nil
}

func (v Version) NewerThan(old Version) bool {
	// Stable 0.2.x supersedes every 0.2.0 preview. Never compare a public
	// patch number with the independent CI build sequence.
	if v.Patch != 0 || old.Patch != 0 {
		return v.Patch > old.Patch
	}
	return v.Sequence > old.Sequence || v.Sequence == old.Sequence && v.Attempt > old.Attempt
}

type File struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type Package struct {
	Asset string `json:"asset"`
	File
	Binaries map[string]File `json:"binaries"`
}

type Manifest struct {
	Schema    int                `json:"schema"`
	Version   string             `json:"version"`
	Revision  string             `json:"revision"`
	MinServer uint64             `json:"min_server_sequence"`
	MaxServer uint64             `json:"max_server_sequence"`
	Platforms map[string]Package `json:"platforms"`
}

func validFile(f File, max int64) bool {
	return f.Bytes > 0 && f.Bytes <= max && digestPattern.MatchString(f.SHA256)
}

func expectedBinaries(platform string) []string {
	switch platform {
	case "windows/amd64":
		return []string{"allmy-agent.exe", "allmy-remote.exe"}
	case "linux/amd64":
		return []string{"allmy-agent", "allmy-remote", "allmy-credential-broker"}
	default:
		return nil
	}
}

func expectedAsset(platform string) string {
	switch platform {
	case "windows/amd64":
		return "allmy-agent-windows-amd64.zip"
	case "linux/amd64":
		return "allmy-agent-linux-amd64.zip"
	default:
		return ""
	}
}

// VerifyManifest authenticates the exact bytes, not a re-serialized JSON object.
// The caller must supply a trusted embedded public key, never one from a release.
func VerifyManifest(raw, signature []byte, key ed25519.PublicKey) (Manifest, error) {
	var m Manifest
	if len(raw) == 0 || len(raw) > MaxManifest || len(key) != ed25519.PublicKeySize ||
		len(signature) != ed25519.SignatureSize || !ed25519.Verify(key, raw, signature) {
		return m, errors.New("release manifest authentication failed")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("invalid manifest: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return Manifest{}, errors.New("trailing manifest data")
	}
	if _, err := ParseVersion(m.Version); err != nil || m.Version[0] != 'v' ||
		m.Schema != 1 || !revisionPattern.MatchString(m.Revision) ||
		m.MinServer == 0 || m.MaxServer < m.MinServer || len(m.Platforms) != 2 {
		return Manifest{}, errors.New("invalid release identity or compatibility range")
	}
	for _, platform := range []string{"windows/amd64", "linux/amd64"} {
		p, ok := m.Platforms[platform]
		names := expectedBinaries(platform)
		if !ok || p.Asset != expectedAsset(platform) || !validFile(p.File, MaxPackage) ||
			len(p.Binaries) != len(names) {
			return Manifest{}, errors.New("incomplete release platform")
		}
		for _, name := range names {
			if !validFile(p.Binaries[name], MaxBinary) {
				return Manifest{}, errors.New("invalid binary descriptor")
			}
		}
	}
	return m, nil
}

// Candidate rejects equal, older, development and incompatible releases.
func (m Manifest) Candidate(current, platform string, serverSequence uint64) (Package, error) {
	old, err := ParseVersion(current)
	if err != nil {
		return Package{}, err
	}
	next, err := ParseVersion(m.Version)
	if err != nil || !next.NewerThan(old) {
		return Package{}, errors.New("release is not newer")
	}
	if serverSequence < m.MinServer || serverSequence > m.MaxServer {
		return Package{}, errors.New("incompatible server release")
	}
	p, ok := m.Platforms[platform]
	if !ok || expectedAsset(platform) == "" {
		return Package{}, errors.New("unsupported update platform")
	}
	return p, nil
}

func verifyReader(r io.Reader, f File, max int64) error {
	if !validFile(f, max) {
		return errors.New("invalid expected file")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, f.Bytes+1))
	if err != nil || n != f.Bytes || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return errors.New("file integrity mismatch")
	}
	return nil
}

// VerifyPackage validates the entire archive and every member without extracting.
// The caller must keep the underlying staged file immutable until installation.
func VerifyPackage(r io.ReaderAt, size int64, p Package, platform string) error {
	names := expectedBinaries(platform)
	if len(names) == 0 || p.Asset != expectedAsset(platform) ||
		len(p.Binaries) != len(names) || size != p.Bytes || !validFile(p.File, MaxPackage) {
		return errors.New("invalid package identity")
	}
	for _, name := range names {
		if !validFile(p.Binaries[name], MaxBinary) {
			return errors.New("invalid package member descriptor")
		}
	}
	if err := verifyReader(io.NewSectionReader(r, 0, size), p.File, MaxPackage); err != nil {
		return err
	}
	z, err := zip.NewReader(r, size)
	if err != nil || len(z.File) != len(names) {
		return errors.New("invalid archive contents")
	}
	seen := make(map[string]bool, len(names))
	for _, f := range z.File {
		entry, ok := p.Binaries[f.Name]
		if !ok || seen[f.Name] || !f.Mode().IsRegular() ||
			!validFile(entry, MaxBinary) || f.UncompressedSize64 != uint64(entry.Bytes) {
			return errors.New("unexpected archive member")
		}
		seen[f.Name] = true
		member, err := f.Open()
		if err != nil {
			return err
		}
		err = verifyReader(member, entry, MaxBinary)
		closeErr := member.Close()
		if err != nil || closeErr != nil {
			return errors.New("archive member verification failed")
		}
	}
	return nil
}
