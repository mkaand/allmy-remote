//go:build linux

package agent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHelperUnixEndpointPinnedLifecycle(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	pin, err := pinHelperUnixProcess(int32(os.Getpid()), uint32(os.Geteuid()), image)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.close()
	dir := filepath.Join(t.TempDir(), "endpoint")
	e, err := newHelperUnixEndpointAt(dir, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newHelperUnixEndpointAt(dir, uint32(os.Geteuid())); err == nil {
		t.Fatal("existing endpoint reused")
	}
	info, err := os.Lstat(e.path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		t.Fatal("invalid socket mode")
	}
	c := &HelperLocalControl{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.serve(ctx, pin, c) }()
	peer, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: e.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, sequence: 1, flags: 1})
	id, result := beginLocalControl(t, c, ctx)
	status := helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, sequence: 2, flags: 1})
	if status.generation != id || status.flags != 1 {
		t.Fatal("pending generation not observed on Unix endpoint")
	}
	helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCAck, sequence: 3, generation: id})
	r := awaitLocalControl(t, result)
	if r.err != nil || r.finish == nil {
		t.Fatal("authenticated ACK rejected")
	}
	helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCStop, sequence: 4})
	r.finish(nil)
	if status := helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, sequence: 5}); status.generation != 0 {
		t.Fatal("clean stop did not release reservation")
	}
	_ = peer.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("endpoint did not close")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("owned endpoint directory not removed")
	}
}

func TestHelperUnixPinRejectsWrongImage(t *testing.T) {
	image, err := os.CreateTemp(t.TempDir(), "not-executable")
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	if pin, err := pinHelperUnixProcess(int32(os.Getpid()), uint32(os.Geteuid()), image); err == nil {
		pin.close()
		t.Fatal("wrong executable identity accepted")
	}
}
