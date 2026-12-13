package agentupdate

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

func descriptor(data []byte) File {
	sum := sha256.Sum256(data)
	return File{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}
}

func fixture(t *testing.T, platform string) ([]byte, Package) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	p := Package{Asset: expectedAsset(platform), Binaries: map[string]File{}}
	for _, name := range expectedBinaries(platform) {
		data := []byte("test binary " + name)
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		p.Binaries[name] = descriptor(data)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	p.File = descriptor(buf.Bytes())
	return buf.Bytes(), p
}

func TestPreviewVersion(t *testing.T) {
	if CheckInterval != 10*time.Minute {
		t.Fatal("unexpected interval")
	}
	for _, s := range []string{"development", "0.2.0-preview.01.1", "v0.2.0-preview.155", "v0.2.0-preview.0.1", "v0.2.0-preview.18446744073709551616.1"} {
		if _, err := ParseVersion(s); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
	old, _ := ParseVersion("v0.2.0-preview.155.9")
	newer, _ := ParseVersion("0.2.0-preview.156.1")
	if !newer.NewerThan(old) || old.NewerThan(newer) || old.NewerThan(old) {
		t.Fatal("incorrect release ordering")
	}
	retry, _ := ParseVersion("v0.2.0-preview.155.10")
	if !retry.NewerThan(old) {
		t.Fatal("incorrect attempt ordering")
	}
}

func TestSignedManifestAndPackage(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	win, wp := fixture(t, "windows/amd64")
	lin, lp := fixture(t, "linux/amd64")
	m := Manifest{
		Schema: 1, Version: "v0.2.0-preview.156.1",
		Revision:  "6b1b018ce2d3de7b9c75c75b538bf7194a615e81",
		MinServer: 155, MaxServer: 156,
		Platforms: map[string]Package{"windows/amd64": wp, "linux/amd64": lp},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, raw)
	verified, err := VerifyManifest(raw, sig, pub)
	if err != nil {
		t.Fatal(err)
	}
	p, err := verified.Candidate("v0.2.0-preview.155.1", "windows/amd64", 155)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPackage(bytes.NewReader(win), int64(len(win)), p, "windows/amd64"); err != nil {
		t.Fatal(err)
	}
	if err := VerifyPackage(bytes.NewReader(lin), int64(len(lin)), lp, "linux/amd64"); err != nil {
		t.Fatal(err)
	}
	win[0] ^= 1
	if err := VerifyPackage(bytes.NewReader(win), int64(len(win)), p, "windows/amd64"); err == nil {
		t.Fatal("accepted altered archive")
	}
	if _, err := verified.Candidate(m.Version, "windows/amd64", 155); err == nil {
		t.Fatal("accepted same version")
	}
	if _, err := verified.Candidate("v0.2.0-preview.155.1", "windows/amd64", 154); err == nil {
		t.Fatal("accepted incompatible server")
	}
	raw[0] ^= 1
	if _, err := VerifyManifest(raw, sig, pub); err == nil {
		t.Fatal("accepted altered manifest")
	}
	delete(m.Platforms, "linux/amd64")
	raw, _ = json.Marshal(m)
	if _, err := VerifyManifest(raw, ed25519.Sign(priv, raw), pub); err == nil {
		t.Fatal("accepted incomplete release")
	}
}

func TestRejectUnexpectedArchiveMember(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	p := Package{Asset: expectedAsset("windows/amd64"), Binaries: map[string]File{}}
	for _, name := range []string{"allmy-agent.exe", "../allmy-remote.exe"} {
		data := []byte(name)
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		p.Binaries["allmy-remote.exe"] = descriptor(data)
		if name == "allmy-agent.exe" {
			p.Binaries[name] = descriptor(data)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	p.File = descriptor(buf.Bytes())
	if err := VerifyPackage(bytes.NewReader(buf.Bytes()), int64(buf.Len()), p, "windows/amd64"); err == nil {
		t.Fatal("accepted traversal member")
	}
}

func TestStableReleaseVersionOrdering(t *testing.T) {
	values := []string{"v0.2.0-preview.999999.99", "v0.2.1", "0.2.2", "v0.2.10"}
	for i, value := range values {
		current, err := ParseVersion(value)
		if err != nil {
			t.Fatal(err)
		}
		for j, otherValue := range values {
			other, err := ParseVersion(otherValue)
			if err != nil || current.NewerThan(other) != (i > j) {
				t.Fatalf("incorrect release ordering: %s versus %s", value, otherValue)
			}
		}
	}
	for _, value := range []string{"v0.2.0", "v0.2.01", "v0.3.1", "v0.2.1-rc.1", "v0.2.1+build", "v0.2.18446744073709551616"} {
		if _, err := ParseVersion(value); err == nil {
			t.Fatalf("invalid stable release accepted: %s", value)
		}
	}
}
