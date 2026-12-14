package agentupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	releaseAPI         = "https://api.github.com/repos/mkaand/allmy-remote/releases?per_page=30"
	releaseRoot        = "https://github.com/mkaand/allmy-remote/releases/download/"
	tagPrefix          = "agent-"
	manifestAsset      = "agent-release.json"
	signatureAsset     = "agent-release.json.sig"
	maxReleaseResponse = 4 * 1024 * 1024
)

type githubAsset struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	State string `json:"state"`
}

type githubRelease struct {
	Tag        string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

// Source uses public GitHub releases without a user token. An optional transport
// permits deterministic tests; production uses the default HTTPS transport.
type Source struct {
	transport http.RoundTripper
}

func NewSource() Source { return Source{} }

func (s Source) request(ctx context.Context, target string, asset bool) (*http.Response, error) {
	client := &http.Client{
		Transport: s.transport,
		Timeout:   5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !asset || len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil ||
				req.URL.Port() != "" || (req.URL.Hostname() != "release-assets.githubusercontent.com" &&
				req.URL.Hostname() != "objects.githubusercontent.com") {
				return errors.New("unexpected release redirect")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "AllMyRemote-Agent-Updater")
	req.Header.Set("Accept-Encoding", "identity")
	if !asset {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || (resp.Header.Get("Content-Encoding") != "" &&
		resp.Header.Get("Content-Encoding") != "identity") {
		resp.Body.Close()
		return nil, fmt.Errorf("release HTTP status %d or unexpected encoding", resp.StatusCode)
	}
	return resp, nil
}

func (s Source) read(ctx context.Context, target string, asset bool, limit int64) ([]byte, error) {
	resp, err := s.request(ctx, target, asset)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, errors.New("invalid release response size")
	}
	return data, nil
}

func assetURL(tag, name string) string {
	return releaseRoot + url.PathEscape(tag) + "/" + url.PathEscape(name)
}

type Candidate struct {
	Tag      string
	Manifest Manifest
	Package  Package
	Platform string

	rawManifest []byte
	signature   []byte
}

// Discover returns nil, nil when no newer supported release is published. It never
// trusts API-provided URLs and does not fall back to an older release when
// the highest advertised candidate fails validation.
func (s Source) Discover(ctx context.Context, current, platform string, serverSequence uint64, key ed25519.PublicKey) (*Candidate, error) {
	old, err := ParseVersion(current)
	if err != nil {
		return nil, err
	}
	if expectedAsset(platform) == "" || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("update trust or platform unavailable")
	}
	raw, err := s.read(ctx, releaseAPI, false, maxReleaseResponse)
	if err != nil {
		return nil, err
	}
	var releases []githubRelease
	if err := json.Unmarshal(raw, &releases); err != nil || len(releases) > 30 {
		return nil, errors.New("invalid releases response")
	}
	var selected *githubRelease
	best := old
	for i := range releases {
		r := &releases[i]
		if r.Draft || !strings.HasPrefix(r.Tag, tagPrefix+"v") {
			continue
		}
		v, err := ParseVersion(strings.TrimPrefix(r.Tag, tagPrefix))
		if err == nil && r.Prerelease == (v.Patch == 0) && v.NewerThan(best) {
			selected, best = r, v
		}
	}
	if selected == nil {
		return nil, nil
	}
	expected := map[string]int64{
		manifestAsset: MaxManifest, signatureAsset: ed25519.SignatureSize,
		expectedAsset("windows/amd64"): MaxPackage, expectedAsset("linux/amd64"): MaxPackage,
	}
	assets := make(map[string]int64, len(expected))
	for _, a := range selected.Assets {
		limit, ok := expected[a.Name]
		if !ok || a.State != "uploaded" || a.Size <= 0 || a.Size > limit || assets[a.Name] != 0 {
			return nil, errors.New("unexpected release asset")
		}
		assets[a.Name] = a.Size
	}
	if len(assets) != len(expected) || assets[signatureAsset] != ed25519.SignatureSize {
		return nil, errors.New("incomplete release assets")
	}
	manifest, err := s.read(ctx, assetURL(selected.Tag, manifestAsset), true, assets[manifestAsset])
	if err != nil {
		return nil, err
	}
	sig, err := s.read(ctx, assetURL(selected.Tag, signatureAsset), true, ed25519.SignatureSize)
	if err != nil {
		return nil, err
	}
	if int64(len(manifest)) != assets[manifestAsset] {
		return nil, errors.New("manifest length mismatch")
	}
	m, err := VerifyManifest(manifest, sig, key)
	if err != nil {
		return nil, err
	}
	if tagPrefix+m.Version != selected.Tag {
		return nil, errors.New("release tag and manifest mismatch")
	}
	for _, p := range m.Platforms {
		if assets[p.Asset] != p.Bytes {
			return nil, errors.New("release asset and manifest size mismatch")
		}
	}
	p, err := m.Candidate(current, platform, serverSequence)
	if err != nil {
		return nil, err
	}
	return &Candidate{Tag: selected.Tag, Manifest: m, Package: p, Platform: platform, rawManifest: manifest, signature: sig}, nil
}

// Download streams into a caller-owned staging writer. A successful return
// authenticates the archive digest; VerifyPackage must still run before use.
func (s Source) Download(ctx context.Context, candidate Candidate, dst io.Writer) error {
	p := candidate.Package
	if candidate.Tag != tagPrefix+candidate.Manifest.Version ||
		p.Asset != expectedAsset(candidate.Platform) || !validFile(p.File, MaxPackage) {
		return errors.New("invalid download candidate")
	}
	if _, err := ParseVersion(candidate.Manifest.Version); err != nil {
		return err
	}
	resp, err := s.request(ctx, assetURL(candidate.Tag, p.Asset), true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != p.Bytes {
		return errors.New("package content length mismatch")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, p.Bytes+1))
	if err != nil || n != p.Bytes || hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
		return errors.New("download integrity mismatch")
	}
	return nil
}
