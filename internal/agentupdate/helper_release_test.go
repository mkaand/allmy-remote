package agentupdate

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
)

func helperFixture(t *testing.T) (HelperManifest, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := HelperManifest{
		Schema: 1, Purpose: HelperReleasePurpose, Version: "v0.2.1",
		Revision: strings.Repeat("a", 40), ServerSequence: 212,
		Binaries: map[string]HelperBinary{
			"linux/amd64":   {Name: "allmy-terminal-helper", File: descriptor([]byte("linux fixture"))},
			"windows/amd64": {Name: "allmy-terminal-helper.exe", File: descriptor([]byte("windows fixture"))},
		},
	}
	return m, pub, priv
}

func signedHelperFixture(t *testing.T, m HelperManifest, priv ed25519.PrivateKey) ([]byte, []byte) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw, ed25519.Sign(priv, raw)
}

func TestSignedHelperReleaseIdentityAndBytes(t *testing.T) {
	m, pub, priv := helperFixture(t)
	raw, sig := signedHelperFixture(t, m, priv)
	for p, payload := range map[string]string{"linux/amd64": "linux fixture", "windows/amd64": "windows fixture"} {
		v, err := VerifyHelperRelease(raw, sig, pub, m.Version, m.Revision, m.ServerSequence, p)
		if err != nil || v.VerifyBinary(strings.NewReader(payload)) != nil {
			t.Fatalf("valid helper release rejected for %s: %v", p, err)
		}
		for _, bad := range []string{"", payload + "x", "wrong fixture"} {
			if v.VerifyBinary(strings.NewReader(bad)) == nil {
				t.Fatal("invalid helper bytes accepted")
			}
		}
	}
	for _, tc := range []struct {
		version  string
		revision string
		sequence uint64
		platform string
	}{
		{"v0.2.2", m.Revision, m.ServerSequence, "linux/amd64"},
		{m.Version, strings.Repeat("b", 40), m.ServerSequence, "linux/amd64"},
		{m.Version, m.Revision, m.ServerSequence + 1, "linux/amd64"},
		{m.Version, m.Revision, m.ServerSequence, "linux/arm64"},
	} {
		if _, err := VerifyHelperRelease(raw, sig, pub, tc.version, tc.revision, tc.sequence, tc.platform); err == nil {
			t.Fatal("mismatched helper identity accepted")
		}
	}
	if _, err := VerifyManifest(raw, sig, pub); err == nil {
		t.Fatal("helper manifest accepted as ordinary agent update")
	}
	ordinary := []byte(`{"schema":1,"version":"v0.2.1"}`)
	if _, err := VerifyHelperRelease(ordinary, ed25519.Sign(priv, ordinary), pub, m.Version, m.Revision, m.ServerSequence, "linux/amd64"); err == nil {
		t.Fatal("ordinary manifest accepted as helper release")
	}
	corrupt := bytes.Clone(sig)
	corrupt[0] ^= 1
	if _, err := VerifyHelperRelease(raw, corrupt, pub, m.Version, m.Revision, m.ServerSequence, "linux/amd64"); err == nil {
		t.Fatal("altered helper signature accepted")
	}
	if (VerifiedHelper{}).VerifyBinary(strings.NewReader("fixture")) == nil {
		t.Fatal("unverified helper accepted")
	}
}

func TestSignedHelperReleaseRejectsUnsafeDescriptors(t *testing.T) {
	m, pub, priv := helperFixture(t)
	for _, mutate := range []func(*HelperManifest){
		func(m *HelperManifest) { m.Purpose = "ordinary-agent" },
		func(m *HelperManifest) { m.Schema = 2 },
		func(m *HelperManifest) { m.Version = "v0.2.0-preview.212.1" },
		func(m *HelperManifest) { delete(m.Binaries, "windows/amd64") },
		func(m *HelperManifest) {
			m.Binaries["linux/amd64"] = HelperBinary{Name: "../allmy-terminal-helper", File: descriptor([]byte("fixture"))}
		},
		func(m *HelperManifest) {
			m.Binaries["linux/amd64"] = HelperBinary{Name: "allmy-terminal-helper", File: File{Bytes: MaxBinary + 1, SHA256: strings.Repeat("a", 64)}}
		},
	} {
		copy := m
		copy.Binaries = map[string]HelperBinary{"linux/amd64": m.Binaries["linux/amd64"], "windows/amd64": m.Binaries["windows/amd64"]}
		mutate(&copy)
		raw, sig := signedHelperFixture(t, copy, priv)
		if _, err := VerifyHelperRelease(raw, sig, pub, copy.Version, copy.Revision, copy.ServerSequence, "linux/amd64"); err == nil {
			t.Fatal("unsafe signed helper descriptor accepted")
		}
	}
}
