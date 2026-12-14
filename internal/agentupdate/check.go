package agentupdate

import (
	"context"
	"crypto/ed25519"
	_ "embed"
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

// The public key is pinned in the tested source revision. An unprovisioned
// build fails closed without network requests.
//
//go:embed trusted-key.hex
var embeddedPublicKeyHex string

func TrustedKey() (ed25519.PublicKey, error) {
	return parseTrustKey(strings.TrimSuffix(embeddedPublicKeyHex, "\n"))
}

func parseTrustKey(value string) (ed25519.PublicKey, error) {
	if len(value) != ed25519.PublicKeySize*2 {
		return nil, errors.New("release trust key unavailable")
	}
	key, err := hex.DecodeString(value)
	if err != nil || hex.EncodeToString(key) != value {
		return nil, errors.New("invalid release trust key")
	}
	var nonzero byte
	for _, b := range key {
		nonzero |= b
	}
	if nonzero == 0 {
		return nil, errors.New("invalid release trust key")
	}
	return ed25519.PublicKey(key), nil
}

// ServerSequence obtains the protocol compatibility boundary from the paired
// server, without sending enrollment credentials or following redirects.
func ServerSequence(ctx context.Context, origin string) (uint64, error) {
	return serverSequence(ctx, origin, nil)
}

func serverSequence(ctx context.Context, origin string, transport http.RoundTripper) (uint64, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.ContainsAny(origin, "\\\r\n") {
		return 0, errors.New("invalid paired server origin")
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/version", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || (resp.Header.Get("Content-Encoding") != "" &&
		resp.Header.Get("Content-Encoding") != "identity") {
		return 0, errors.New("server identity unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(raw) == 0 || len(raw) > 4096 {
		return 0, errors.New("invalid server identity size")
	}
	var identity struct {
		Version  string `json:"version"`
		Revision string `json:"revision"`
		Sequence uint64 `json:"sequence"`
		Schema   int    `json:"expected_schema"`
	}
	if err := json.Unmarshal(raw, &identity); err != nil || identity.Sequence == 0 || identity.Schema <= 0 ||
		!validServerVersion(identity.Version, identity.Sequence) ||
		!revisionPattern.MatchString(identity.Revision) {
		return 0, errors.New("unverified server compatibility")
	}
	return identity.Sequence, nil
}

func validServerVersion(version string, sequence uint64) bool {
	if sequence == 0 {
		return false
	}
	if version == fmt.Sprintf("0.2.0-preview.%d", sequence) {
		return true
	}
	parsed, err := ParseVersion(version)
	return err == nil && parsed.Patch != 0 && !strings.HasPrefix(version, "v")
}

type Prepared struct {
	Candidate      Candidate
	Stage          Stage
	ServerSequence uint64
}

// CheckAndPrepare performs only network I/O and verified temporary staging.
// The caller must still confirm the enabled preference and idle session state
// at the commit boundary, using BeginPending before installation.
func CheckAndPrepare(ctx context.Context, origin, current, platform, root string) (*Prepared, error) {
	key, err := TrustedKey()
	if err != nil {
		return nil, err
	}
	if err := privateDirectory(root); err != nil {
		return nil, err
	}
	sequence, err := ServerSequence(ctx, origin)
	if err != nil {
		return nil, err
	}
	source := NewSource()
	candidate, err := source.Discover(ctx, current, platform, sequence, key)
	if err != nil || candidate == nil {
		return nil, err
	}
	stage, err := source.Prepare(ctx, root, *candidate)
	if err != nil {
		return nil, err
	}
	// Recheck compatibility after a potentially long download.
	latest, err := ServerSequence(ctx, origin)
	if err == nil {
		_, err = candidate.Manifest.Candidate(current, platform, latest)
	}
	if err != nil {
		_ = stage.Discard(root)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = stage.Discard(root)
		return nil, err
	}
	return &Prepared{Candidate: *candidate, Stage: stage, ServerSequence: latest}, nil
}
