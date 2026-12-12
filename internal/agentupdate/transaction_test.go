package agentupdate

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func pendingFixture(t *testing.T, platform string) (string, map[string]string, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, wp := fixture(t, "windows/amd64")
	_, lp := fixture(t, "linux/amd64")
	m := Manifest{
		Schema: 1, Version: "v0.2.0-preview.156.1",
		Revision:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		MinServer: 155, MaxServer: 156,
		Platforms: map[string]Package{"windows/amd64": wp, "linux/amd64": lp},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	stage, err := os.MkdirTemp(root, ".allmy-update-")
	if err != nil {
		t.Fatal(err)
	}
	targets := map[string]string{}
	installed := t.TempDir()
	for _, name := range expectedBinaries(platform) {
		if err := os.WriteFile(filepath.Join(stage, name), []byte("test binary "+name), 0600); err != nil {
			t.Fatal(err)
		}
		targets[name] = filepath.Join(installed, name)
		if err := os.WriteFile(targets[name], []byte("old"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	c := Candidate{
		Tag: tagPrefix + m.Version, Manifest: m, Package: m.Platforms[platform], Platform: platform,
		rawManifest: raw, signature: ed25519.Sign(priv, raw),
	}
	if err := BeginPending(root, Stage{Dir: stage}, c, "0.2.0-preview.155.1", 155, pub); err != nil {
		t.Fatal(err)
	}
	return root, targets, pub
}

func TestForwardOnlyRecovery(t *testing.T) {
	for _, platform := range []string{"windows/amd64", "linux/amd64"} {
		t.Run(platform, func(t *testing.T) {
			root, targets, key := pendingFixture(t, platform)
			p, err := OpenPending(root, "0.2.0-preview.155.1", platform, 155, key)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			err = p.install(targets, func(from, to string) error {
				count++
				if count == 2 {
					return errors.New("simulated interruption")
				}
				return durableRename(from, to)
			})
			if err == nil || p.VerifyInstalled(targets) == nil {
				t.Fatal("incomplete installation accepted")
			}
			data, err := os.ReadFile(targets[p.order()[0]])
			if err != nil || string(data) != "test binary "+p.order()[0] {
				t.Fatal("first installed binary not preserved")
			}
			p, err = OpenPending(root, "0.2.0-preview.155.1", platform, 155, key)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Install(targets); err != nil {
				t.Fatal(err)
			}
			// Simulate a crash after GUI replacement, before final cleanup.
			p, err = OpenPending(root, p.Version(), platform, 155, key)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Finish(targets); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 {
				t.Fatalf("transaction files remain: %v", err)
			}
			entries, err = os.ReadDir(filepath.Dir(targets[p.order()[0]]))
			if err != nil || len(entries) != len(targets) {
				t.Fatalf("backup or replacement files remain: %v", err)
			}
		})
	}
}

func TestPendingRejectsTamperingAndDowngrade(t *testing.T) {
	root, targets, key := pendingFixture(t, "windows/amd64")
	if _, err := OpenPending(root, "0.2.0-preview.157.1", "windows/amd64", 155, key); err == nil {
		t.Fatal("accepted pending downgrade")
	}
	if err := os.WriteFile(filepath.Join(root, pendingName, "binaries", "allmy-agent.exe"), []byte("altered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPending(root, "0.2.0-preview.155.1", "windows/amd64", 155, key); err == nil {
		t.Fatal("accepted modified pending binary")
	}
	for _, path := range targets {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "old" {
			t.Fatal("invalid transaction modified installed files")
		}
	}
}
