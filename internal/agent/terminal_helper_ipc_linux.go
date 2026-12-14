//go:build linux

package agent

import (
	"net"

	"golang.org/x/sys/unix"
)

// The expected identity must come from the trusted local launcher, not
// from an IPC frame. SO_PEERCRED is kernel supplied. Return a pidfd so
// the caller can keep the authenticated peer lifetime pinned and monitor
// exit. This is a prerequisite, not proof of the peer executable or GUI.
func verifyHelperUnixPeer(conn *net.UnixConn, expectedUID uint32, expectedPID int32) (int, error) {
	if conn == nil || expectedPID <= 0 {
		return -1, ErrDenied
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1, ErrDenied
	}
	var cred *unix.Ucred
	var socketErr error
	if err := raw.Control(func(fd uintptr) {
		cred, socketErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || socketErr != nil || cred == nil ||
		cred.Uid != expectedUID || cred.Pid != expectedPID {
		return -1, ErrDenied
	}
	pidfd, err := unix.PidfdOpen(int(cred.Pid), 0)
	if err != nil {
		return -1, ErrDenied
	}
	poll := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
	if n, err := unix.Poll(poll, 0); err != nil || n != 0 {
		_ = unix.Close(pidfd)
		return -1, ErrDenied
	}
	return pidfd, nil
}
