//go:build linux || windows

package agent

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

func TestHelperIPCFrameValidation(t *testing.T) {
	for _, f := range []helperIPCFrame{
		{kind: helperIPCPoll, flags: 1, sequence: 1},
		{kind: helperIPCAck, sequence: 2, generation: 1},
		{kind: helperIPCStop, sequence: 3},
		{kind: helperIPCStatus, flags: 12, sequence: 3, generation: 1},
	} {
		var b bytes.Buffer
		if err := writeHelperIPC(&b, f); err != nil {
			t.Fatal(err)
		}
		if got, err := readHelperIPC(&b); err != nil || got != f {
			t.Fatal("valid local frame rejected")
		}
	}
	for _, f := range []helperIPCFrame{
		{kind: 99, sequence: 1},
		{kind: helperIPCPoll, flags: 2, sequence: 1},
		{kind: helperIPCPoll, flags: 1},
		{kind: helperIPCAck, sequence: 1},
		{kind: helperIPCStop, sequence: 1, generation: 1},
		{kind: helperIPCStatus, flags: 8, sequence: 1},
		{kind: helperIPCStatus, flags: 3, sequence: 1, generation: 1},
	} {
		var b bytes.Buffer
		_ = writeHelperIPC(&b, f)
		if _, err := readHelperIPC(&b); err == nil {
			t.Fatal("invalid local frame accepted")
		}
	}
}

func helperIPCRoundtrip(t *testing.T, conn net.Conn, f helperIPCFrame) helperIPCFrame {
	t.Helper()
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := writeHelperIPC(conn, f); err != nil {
		t.Fatal(err)
	}
	got, err := readHelperIPC(conn)
	if err != nil || got.kind != helperIPCStatus || got.sequence != f.sequence {
		t.Fatalf("invalid IPC response: %v", err)
	}
	return got
}

func TestHelperIPCLocalStopAndLostCleanup(t *testing.T) {
	c := &HelperLocalControl{}
	server, peer := net.Pipe()
	defer peer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serveHelperLocalIPC(ctx, server, c) }()
	helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, flags: 1, sequence: 1})
	id, result := beginLocalControl(t, c, ctx)
	status := helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, flags: 1, sequence: 2})
	if status.flags != 1 || status.generation != id {
		t.Fatal("missing pending reservation")
	}
	helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCAck, sequence: 3, generation: id})
	r := awaitLocalControl(t, result)
	if r.err != nil || r.finish == nil {
		t.Fatal("indicator not acknowledged")
	}
	status = helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCStop, sequence: 4})
	if status.flags != 4 || !c.Busy() || c.Hooks().Available() {
		t.Fatal("Stop released active reservation")
	}
	_ = peer.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("lost IPC did not terminate")
	}
	r.finish(nil)
	if !c.Busy() || !c.Status().Failed || c.Status().Generation != id {
		t.Fatal("lost cleanup generation discarded")
	}
	if err := c.ConfirmStopped(id); err != nil || c.Busy() {
		t.Fatal("verified recovery failed")
	}
}

func TestHelperIPCRejectsReplayAndReenable(t *testing.T) {
	for _, replay := range []bool{true, false} {
		c := &HelperLocalControl{}
		server, peer := net.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- serveHelperLocalIPC(ctx, server, c) }()
		helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, flags: 1, sequence: 1})
		sequence := uint64(1)
		if !replay {
			helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCStop, sequence: 2})
			sequence = 3
		}
		_ = writeHelperIPC(peer, helperIPCFrame{kind: helperIPCPoll, flags: 1, sequence: sequence})
		select {
		case err := <-done:
			if err == nil || c.Hooks().Available() {
				t.Fatal("invalid IPC traffic did not revoke availability")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("invalid IPC traffic not rejected")
		}
		peer.Close()
		cancel()
	}
}
