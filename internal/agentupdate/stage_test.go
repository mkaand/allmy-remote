package agentupdate

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareAndVerifyStage(t *testing.T) {
	data, p := fixture(t, "windows/amd64")
	m := Manifest{Version: "v0.2.0-preview.156.1"}
	c := Candidate{Tag: tagPrefix + m.Version, Manifest: m, Package: p, Platform: "windows/amd64"}
	s := Source{transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != assetURL(c.Tag, p.Asset) {
			t.Fatalf("unexpected request: %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}, nil
	})}
	root := t.TempDir()
	stage, err := s.Prepare(context.Background(), root, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyStage(stage.Dir, p, c.Platform); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage.Dir, "allmy-agent.exe"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if VerifyStage(stage.Dir, p, c.Platform) == nil {
		t.Fatal("modified staged binary accepted")
	}
	if err := os.RemoveAll(stage.Dir); err != nil {
		t.Fatal(err)
	}
	data[0] ^= 1
	if _, err := s.Prepare(context.Background(), root, c); err == nil {
		t.Fatal("corrupt download accepted")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed download left staging files: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Prepare(ctx, root, c); err == nil {
		t.Fatal("cancelled staging accepted")
	}
	entries, err = os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("cancelled preparation left staging files: %v", err)
	}
}
