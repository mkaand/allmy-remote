//go:build windows

package agent

import (
	"context"
	"errors"
	"net"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

type helperPipeAddr struct{}

func (helperPipeAddr) Network() string { return "named-pipe" }
func (helperPipeAddr) String() string  { return "local terminal helper" }

type helperPipeStream struct {
	*os.File
}

func (*helperPipeStream) LocalAddr() net.Addr  { return helperPipeAddr{} }
func (*helperPipeStream) RemoteAddr() net.Addr { return helperPipeAddr{} }

var _ net.Conn = (*helperPipeStream)(nil)

// Takes ownership of an already authenticated, connected OVERLAPPED pipe.
// Go's pollable file adapter supplies deadlines and cancellation; reject
// a handle if the runtime cannot provide them. No synchronous I/O fallback.
func ownHelperPipeStream(h windows.Handle) (net.Conn, error) {
	if h == 0 || h == windows.InvalidHandle {
		return nil, ErrDenied
	}
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_PIPE {
		_ = windows.CloseHandle(h)
		return nil, ErrDenied
	}
	f := os.NewFile(uintptr(h), "local terminal helper")
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, ErrDenied
	}
	if err := f.SetDeadline(time.Now().Add(helperIPCTimeout)); err != nil {
		_ = f.Close()
		return nil, ErrDenied
	}
	return &helperPipeStream{File: f}, nil
}

// Connect a first-instance server pipe without blocking indefinitely. The
// event and OVERLAPPED storage remain live until the kernel has completed
// (including cancellation), before the handle can be handed to os.NewFile.
func connectHelperPipe(ctx context.Context, h windows.Handle) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	op := windows.Overlapped{HEvent: event}
	err = windows.ConnectNamedPipe(h, &op)
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		if err := bounded.Err(); err != nil {
			_ = windows.CancelIoEx(h, &op)
			var n uint32
			_ = windows.GetOverlappedResult(h, &op, &n, true)
			return err
		}
		result, waitErr := windows.WaitForSingleObject(event, 50)
		if waitErr != nil || (result != windows.WAIT_OBJECT_0 && result != uint32(windows.WAIT_TIMEOUT)) {
			_ = windows.CancelIoEx(h, &op)
			var n uint32
			_ = windows.GetOverlappedResult(h, &op, &n, true)
			return ErrDenied
		}
		if result == windows.WAIT_OBJECT_0 {
			var n uint32
			return windows.GetOverlappedResult(h, &op, &n, false)
		}
	}
}

// The privileged launcher owns the expected process handle throughout
// this operation and independently verifies the installed GUI image and
// protected endpoint ACL. This function does not select a GUI, enroll a
// credential, or start a helper process. It consumes the pipe handle.
func serveWindowsHelperPipe(ctx context.Context, h, expectedProcess windows.Handle, principal string, session uint32, control *HelperLocalControl) error {
	if h == 0 || h == windows.InvalidHandle {
		return ErrDenied
	}
	owned := true
	defer func() {
		if owned {
			_ = windows.CloseHandle(h)
		}
	}()
	if control == nil || connectHelperPipe(ctx, h) != nil ||
		verifyHelperPipePeer(h, expectedProcess, true, principal, session, false) != nil {
		return ErrDenied
	}
	owned = false
	conn, err := ownHelperPipeStream(h)
	if err != nil {
		return err
	}
	defer conn.Close()
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-ticker.C:
				result, err := windows.WaitForSingleObject(expectedProcess, 0)
				if err != nil || result != uint32(windows.WAIT_TIMEOUT) ||
					session != windows.WTSGetActiveConsoleSessionId() {
					cancel()
					return
				}
			}
		}
	}()
	err = serveHelperLocalIPC(work, conn, control)
	cancel()
	<-done
	return err
}

// Fixed, local-only client endpoint. Request exactly the data rights
// granted to the enrolled SID, not GENERIC_WRITE which also requests
// FILE_CREATE_PIPE_INSTANCE. Identification-only SQOS prevents the pipe
// server from impersonating the client to access resources.
func openWindowsHelperPipe(expectedProcess windows.Handle, principal string, session uint32) (net.Conn, error) {
	name, err := windows.UTF16PtrFromString(helperPipeName)
	if err != nil {
		return nil, ErrDenied
	}
	const (
		dataAccess     = 0x120183
		securitySQOS   = 0x00100000
		identification = 0x00010000
	)
	h, err := windows.CreateFile(name, dataAccess, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|securitySQOS|identification, 0)
	if err != nil {
		return nil, ErrDenied
	}
	// The caller must have obtained a pinned, independently verified
	// helper process handle from the trusted launch boundary.
	if verifyHelperPipePeer(h, expectedProcess, false, principal, session, true) != nil {
		_ = windows.CloseHandle(h)
		return nil, ErrDenied
	}
	return ownHelperPipeStream(h)
}
