package agentupdate

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivilegedTransfer(t *testing.T) {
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
	dir := t.TempDir()
	for _, name := range expectedBinaries("linux/amd64") {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test binary "+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := Prepared{
		Candidate: Candidate{
			Tag: tagPrefix + m.Version, Manifest: m, Package: lp, Platform: "linux/amd64",
			rawManifest: raw, signature: ed25519.Sign(priv, raw),
		},
		Stage: Stage{Dir: dir}, ServerSequence: 155,
	}
	var buf bytes.Buffer
	if err := TransferPrepared(&buf, p, pub); err != nil {
		t.Fatal(err)
	}
	wire := buf.Bytes()
	root := t.TempDir()
	got, err := ReceivePrepared(bytes.NewReader(wire), root, "0.2.0-preview.155.1", pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyStage(got.Stage.Dir, lp, "linux/amd64"); err != nil {
		t.Fatal(err)
	}
	if err := got.Stage.Discard(root); err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), wire...)
	tampered[len(tampered)-1] ^= 1
	suffix := append(append([]byte(nil), wire...), 1)
	for _, bad := range [][]byte{wire[:len(wire)-1], tampered, suffix, wire[:4]} {
		if _, err := ReceivePrepared(bytes.NewReader(bad), root, "0.2.0-preview.155.1", pub); err == nil {
			t.Fatal("invalid transfer accepted")
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 0 {
			t.Fatalf("failed transfer left staging data: %v", err)
		}
	}
	if _, err := ReceivePrepared(bytes.NewReader(wire), root, "0.2.0-preview.157.1", pub); err == nil {
		t.Fatal("downgrade accepted")
	}
}
