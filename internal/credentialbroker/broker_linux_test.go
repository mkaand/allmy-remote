//go:build linux

package credentialbroker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/credentialvault"
)

func TestBrokerLifecycle(t *testing.T) {
	uid := uint32(os.Geteuid())
	if uid == 0 {
		t.Skip("requires non-root client")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	vault, err := credentialvault.Open(dir, uid, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	path := filepath.Join(dir, "broker.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, uid, vault) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	state := agent.State{
		Origin:     "https://example.invalid",
		ID:         base64.RawURLEncoding.EncodeToString(make([]byte, 16)),
		Credential: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)),
	}
	call := func(request Request) Response {
		t.Helper()
		response, err := Call(ctx, path, uid, request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	if got := call(Request{Operation: "get"}); got.Enrollment != (agent.State{}) {
		t.Fatal("unexpected enrollment")
	}
	if _, err := Call(ctx, path, uid+1, Request{Operation: "import", Enrollment: state}); err == nil {
		t.Fatal("incorrect server UID accepted")
	}
	if got := call(Request{Operation: "get"}); got.Enrollment != (agent.State{}) {
		t.Fatal("sent data to an unverified peer")
	}
	call(Request{Operation: "import", Enrollment: state})
	if got := call(Request{Operation: "get"}); got.Enrollment != state {
		t.Fatal("enrollment mismatch")
	}
	call(Request{Operation: "save-restore", Enrollment: state, Restore: "synthetic"})
	if got := call(Request{Operation: "take-restore", Enrollment: state}); got.Restore != "synthetic" {
		t.Fatal("restore mismatch")
	}
	if got := call(Request{Operation: "take-restore", Enrollment: state}); got.Restore != "" {
		t.Fatal("restore replay")
	}
	call(Request{Operation: "clear", Enrollment: state})
	if got := call(Request{Operation: "get"}); got.Enrollment != (agent.State{}) {
		t.Fatal("clear failed")
	}
}

func TestBrokerRejectsOtherUID(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Geteuid()) + 1
	vault, err := credentialvault.Open(dir, uid, bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	path := filepath.Join(dir, "broker.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, uid, vault) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if _, err := Call(ctx, path, uint32(os.Geteuid()), Request{Operation: "get"}); err == nil {
		t.Fatal("unauthorized client accepted")
	}
}

func TestMessageBounds(t *testing.T) {
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], maxMessage+1)
	if err := readMessage(bytes.NewReader(header[:]), new(Request)); err == nil {
		t.Fatal("oversize accepted")
	}
	for _, body := range []string{`{"operation":"get","unexpected":true}`, `{"operation":"get"} {}`} {
		binary.BigEndian.PutUint32(header[:], uint32(len(body)))
		if err := readMessage(bytes.NewReader(append(header[:], body...)), new(Request)); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
}
