//go:build linux && cgo && linuxdesktop

package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestLinuxUpdateUID(t *testing.T) {
	if uid, err := validInstallUID("1000"); err != nil || uid != 1000 {
		t.Fatalf("valid UID rejected: %v", err)
	}
	for _, value := range []string{"0", "999", "01000", "65534", "1000.service", "-1000", "4294967296"} {
		if _, err := validInstallUID(value); err == nil {
			t.Fatalf("invalid UID accepted: %q", value)
		}
	}
}

func TestLinuxUpdatePeerIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "socket")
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
	conn, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	uid, err := linuxPeerUID(conn)
	if err != nil || uid != uint32(os.Geteuid()) {
		t.Fatalf("unexpected peer UID %s: %v", strconv.FormatUint(uint64(uid), 10), err)
	}
}

func TestLinuxUpdateRequestSuffix(t *testing.T) {
	if err := linuxEndOfRequest(bytes.NewReader(nil)); err != nil {
		t.Fatal(err)
	}
	if err := linuxEndOfRequest(bytes.NewReader([]byte("unexpected"))); err == nil {
		t.Fatal("request suffix accepted")
	}
}
