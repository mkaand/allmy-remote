//go:build windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func helperTestPipe(t *testing.T, suffix string) (windows.Handle, string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(`\\.\pipe\AllMyRemoteTerminalHelper-test-%d-%s`, windows.GetCurrentProcessId(), suffix)
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	h, err := createHelperPipeAt(name, sa)
	if err != nil {
		t.Fatal(err)
	}
	return h, name
}

func helperTestConnectedPipes(t *testing.T, suffix string) (net.Conn, net.Conn) {
	t.Helper()
	server, name := helperTestPipe(t, suffix)
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		windows.CloseHandle(server)
		t.Fatal(err)
	}
	client, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		windows.CloseHandle(server)
		t.Fatal(err)
	}
	if err := connectHelperPipe(context.Background(), server); err != nil {
		windows.CloseHandle(server)
		windows.CloseHandle(client)
		t.Fatal(err)
	}
	if _, err := verifyHelperPipeProcess(server, windows.CurrentProcess(), true); err != nil {
		windows.CloseHandle(server)
		windows.CloseHandle(client)
		t.Fatal(err)
	}
	left, err := ownHelperPipeStream(server)
	if err != nil {
		windows.CloseHandle(client)
		t.Fatal(err)
	}
	right, err := ownHelperPipeStream(client)
	if err != nil {
		left.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { left.Close(); right.Close() })
	return left, right
}

func TestHelperWindowsPipeProtocolLifecycle(t *testing.T) {
	server, peer := helperTestConnectedPipes(t, "protocol")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := &HelperLocalControl{}
	done := make(chan error, 1)
	go func() { done <- serveHelperLocalIPC(ctx, server, c) }()
	helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, sequence: 1, flags: 1})
	id, result := beginLocalControl(t, c, ctx)
	status := helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, sequence: 2, flags: 1})
	if status.flags != 1 || status.generation != id {
		t.Fatal("pending generation not received")
	}
	helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCAck, sequence: 3, generation: id})
	r := awaitLocalControl(t, result)
	if r.err != nil || r.finish == nil {
		t.Fatal("indicator ACK failed")
	}
	status = helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCStop, sequence: 4})
	if status.flags != 4 || !c.Busy() {
		t.Fatal("Stop released reservation prematurely")
	}
	r.finish(nil)
	status = helperIPCRoundtrip(t, peer, helperIPCFrame{kind: helperIPCPoll, sequence: 5})
	if status.generation != 0 || c.Busy() {
		t.Fatal("confirmed cleanup not observed")
	}
	peer.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("pipe protocol did not exit")
	}
}

func TestHelperWindowsPipeDeadlineAndClose(t *testing.T) {
	left, _ := helperTestConnectedPipes(t, "deadline")
	if err := left.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var buf [1]byte
	if _, err := left.Read(buf[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected read deadline: %v", err)
	}
	if err := left.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := left.Read(buf[:])
		done <- err
	}()
	left.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed read succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not release pending read")
	}
}

func TestHelperWindowsPipeAcceptCancellation(t *testing.T) {
	server, _ := helperTestPipe(t, "accept-cancel")
	defer windows.CloseHandle(server)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := connectHelperPipe(ctx, server); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("accept cancellation failed: %v", err)
	}
}
