//go:build linux

package agent

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestHelperUnixPeerKernelIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peer.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	uid, pid := uint32(os.Geteuid()), int32(os.Getpid())
	fd, err := verifyHelperUnixPeer(server, uid, pid)
	if err != nil {
		t.Fatal("actual local peer rejected")
	}
	defer unix.Close(fd)
	for _, identity := range []struct {
		uid uint32
		pid int32
	}{{uid + 1, pid}, {uid, pid + 1}} {
		if fd, err := verifyHelperUnixPeer(server, identity.uid, identity.pid); err == nil {
			unix.Close(fd)
			t.Fatal("incorrect kernel peer accepted")
		}
	}
}
