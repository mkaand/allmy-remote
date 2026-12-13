package agentupdate

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestTrustKeyFailClosed(t *testing.T) {
	for _, value := range []string{"", "bad", strings.Repeat("0", 64), strings.Repeat("A", 64)} {
		if _, err := parseTrustKey(value); err == nil {
			t.Fatalf("accepted invalid key %q", value)
		}
	}
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseTrustKey(hex.EncodeToString(pub))
	if err != nil || !got.Equal(pub) {
		t.Fatalf("valid trust key rejected: %v", err)
	}
}

func TestServerCompatibilityIdentity(t *testing.T) {
	body := fmt.Sprintf("{\"version\":\"0.2.0-preview.155\",\"revision\":%q,\"sequence\":155,\"expected_schema\":5}", strings.Repeat("a", 40))
	status := http.StatusOK
	calls := 0
	transport := transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != "https://example.test/api/v1/version" || req.Header.Get("Authorization") != "" {
			t.Fatal("unexpected compatibility request")
		}
		header := make(http.Header)
		if status == http.StatusFound {
			header.Set("Location", "https://other.test/")
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, nil
	})
	ctx := context.Background()
	if seq, err := serverSequence(ctx, "https://example.test", transport); err != nil || seq != 155 {
		t.Fatalf("server identity: %d, %v", seq, err)
	}
	for _, origin := range []string{"http://example.test", "https://example.test/path", "https://user@example.test", "https://example.test?x=1"} {
		if _, err := serverSequence(ctx, origin, transport); err == nil {
			t.Fatal("invalid origin accepted")
		}
	}
	if calls != 1 {
		t.Fatal("invalid origin made a network request")
	}
	body = strings.Replace(body, "preview.155", "preview.154", 1)
	if _, err := serverSequence(ctx, "https://example.test", transport); err == nil {
		t.Fatal("inconsistent server release accepted")
	}
	status = http.StatusFound
	if _, err := serverSequence(ctx, "https://example.test", transport); err == nil || calls != 3 {
		t.Fatal("redirect was followed or accepted")
	}
}

func TestStableServerCompatibilityVersion(t *testing.T) {
	for _, tc := range []struct {
		version  string
		sequence uint64
		want     bool
	}{
		{"0.2.1", 203, true},
		{"0.2.2", 204, true},
		{"0.2.1", 0, false},
		{"v0.2.1", 203, false},
		{"0.2.01", 203, false},
		{"0.2.0-preview.203", 203, true},
		{"0.2.0-preview.202", 203, false},
		{"0.2.0-preview.203.1", 203, false},
		{"0.2.1-rc.1", 203, false},
	} {
		if validServerVersion(tc.version, tc.sequence) != tc.want {
			t.Fatalf("unexpected server version validation: %s, %d", tc.version, tc.sequence)
		}
	}
}
