package agentupdate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestPublicReleaseDiscovery(t *testing.T) {
	t.Run("legacy", func(t *testing.T) {
		testPublicReleaseDiscovery(t, "v0.2.0-preview.156.1", true)
	})
	t.Run("stable", func(t *testing.T) {
		testPublicReleaseDiscovery(t, "v0.2.1", false)
	})
}

func testPublicReleaseDiscovery(t *testing.T, version string, prerelease bool) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	win, wp := fixture(t, "windows/amd64")
	lin, lp := fixture(t, "linux/amd64")
	m := Manifest{
		Schema: 1, Version: version,
		Revision:  "1111111111111111111111111111111111111111",
		MinServer: 155, MaxServer: 156,
		Platforms: map[string]Package{"windows/amd64": wp, "linux/amd64": lp},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	tag := tagPrefix + m.Version
	files := map[string][]byte{
		manifestAsset: raw, signatureAsset: ed25519.Sign(priv, raw),
		wp.Asset: win, lp.Asset: lin,
	}
	r := githubRelease{Tag: tag, Prerelease: prerelease}
	for name, data := range files {
		r.Assets = append(r.Assets, githubAsset{Name: name, Size: int64(len(data)), State: "uploaded"})
	}
	list, _ := json.Marshal([]githubRelease{r})
	source := Source{transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "" {
			t.Fatal("unexpected authorization header")
		}
		var data []byte
		switch {
		case req.URL.String() == releaseAPI:
			data = list
		case strings.HasPrefix(req.URL.String(), releaseRoot+tag+"/"):
			data = files[strings.TrimPrefix(req.URL.String(), releaseRoot+tag+"/")]
		}
		if data == nil {
			t.Fatalf("unexpected URL %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}, nil
	})}
	ctx := context.Background()
	candidate, err := source.Discover(ctx, "v0.2.0-preview.155.1", "windows/amd64", 155, pub)
	if err != nil || candidate == nil {
		t.Fatalf("discovery: %v", err)
	}
	var dst bytes.Buffer
	if err := source.Download(ctx, *candidate, &dst); err != nil || !bytes.Equal(dst.Bytes(), win) {
		t.Fatalf("download: %v", err)
	}
	if c, err := source.Discover(ctx, m.Version, "windows/amd64", 155, pub); c != nil || err != nil {
		t.Fatal("equal release should not update")
	}
	r.Prerelease = !prerelease
	list, _ = json.Marshal([]githubRelease{r})
	if c, err := source.Discover(ctx, "v0.2.0-preview.155.1", "windows/amd64", 155, pub); c != nil || err != nil {
		t.Fatal("inconsistent release category accepted")
	}
	r.Prerelease = prerelease
	list, _ = json.Marshal([]githubRelease{r})
	files[signatureAsset][0] ^= 1
	if _, err := source.Discover(ctx, "v0.2.0-preview.155.1", "windows/amd64", 155, pub); err == nil {
		t.Fatal("accepted corrupted signature")
	}
	r.Assets = r.Assets[:3]
	list, _ = json.Marshal([]githubRelease{r})
	if _, err := source.Discover(ctx, "v0.2.0-preview.155.1", "windows/amd64", 155, pub); err == nil {
		t.Fatal("accepted incomplete release")
	}
}
