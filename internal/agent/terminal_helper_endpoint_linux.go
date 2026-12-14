//go:build linux

package agent

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

const linuxHelperSocketDirectory = "/run/allmy-remote-terminal"
const helperSocketName = "control.sock"

// The launcher pins the expected process before any accept. The open
// executable is independently selected by the launcher, never by IPC.
// A pidfd opened after reading SO_PEERCRED cannot provide this guarantee.
type helperUnixPeerPin struct {
	fd    int
	pid   int32
	uid   uint32
	image os.FileInfo
}

func pinHelperUnixProcess(pid int32, uid uint32, image *os.File) (*helperUnixPeerPin, error) {
	if pid <= 0 || image == nil {
		return nil, ErrDenied
	}
	info, err := image.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrDenied
	}
	fd, err := unix.PidfdOpen(int(pid), 0)
	if err != nil {
		return nil, ErrDenied
	}
	p := &helperUnixPeerPin{fd: fd, pid: pid, uid: uid, image: info}
	if !p.matchesImage() {
		p.close()
		return nil, ErrDenied
	}
	return p, nil
}

func (p *helperUnixPeerPin) alive() bool {
	if p == nil || p.fd < 0 {
		return false
	}
	fds := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, 0)
	return err == nil && n == 0
}

func (p *helperUnixPeerPin) matchesImage() bool {
	if !p.alive() {
		return false
	}
	info, err := os.Stat(fmt.Sprintf("/proc/%d/exe", p.pid))
	return err == nil && os.SameFile(p.image, info) && p.alive()
}

func (p *helperUnixPeerPin) close() {
	if p != nil && p.fd >= 0 {
		_ = unix.Close(p.fd)
		p.fd = -1
	}
}

func (p *helperUnixPeerPin) verify(conn *net.UnixConn) error {
	if conn == nil || !p.matchesImage() {
		return ErrDenied
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return ErrDenied
	}
	var cred *unix.Ucred
	var socketErr error
	if err := raw.Control(func(fd uintptr) {
		cred, socketErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || socketErr != nil || cred == nil ||
		cred.Uid != p.uid || cred.Pid != p.pid || !p.matchesImage() {
		return ErrDenied
	}
	return nil
}

// Open the installed ordinary GUI from protected ancestors. Its identity
// is an admission check, not a claim that same-UID code cannot tamper with
// a user-owned process. No trust is derived from a caller-supplied path.
func openLinuxHelperGUIImage() (*os.File, error) {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, ErrDenied
	}
	defer func() { _ = unix.Close(fd) }()
	if !protectedLinuxDirectory(fd, false) {
		return nil, ErrDenied
	}
	for _, part := range []string{"usr", "local", "bin"} {
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, ErrDenied
		}
		_ = unix.Close(fd)
		fd = next
		if !protectedLinuxDirectory(fd, false) {
			return nil, ErrDenied
		}
	}
	image, err := unix.Openat(fd, "allmy-remote", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrDenied
	}
	var st unix.Stat_t
	if unix.Fstat(image, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != 0 || st.Gid != 0 || st.Nlink != 1 || st.Mode&0022 != 0 ||
		st.Mode&0111 == 0 || st.Mode&06000 != 0 {
		_ = unix.Close(image)
		return nil, ErrDenied
	}
	return os.NewFile(uintptr(image), "allmy-remote"), nil
}

type helperUnixEndpoint struct {
	listener *net.UnixListener
	dir      string
	path     string
}

// Production entry boundary: only the already authorized privileged
// launcher may supply its independently selected GUI PID. No existing
// directory or socket is reused, replaced, or recursively removed.
func newLinuxHelperEndpoint(guiPID int32) (*helperUnixEndpoint, *helperUnixPeerPin, error) {
	consent, err := readNativeHelperConsent()
	if err != nil {
		return nil, nil, ErrDenied
	}
	if _, err := nativeHelperSession(consent.Principal); err != nil {
		return nil, nil, ErrDenied
	}
	uid, err := strconv.ParseUint(consent.Principal, 10, 32)
	if err != nil {
		return nil, nil, ErrDenied
	}
	image, err := openLinuxHelperGUIImage()
	if err != nil {
		return nil, nil, err
	}
	defer image.Close()
	pin, err := pinHelperUnixProcess(guiPID, uint32(uid), image)
	if err != nil {
		return nil, nil, err
	}
	// /run must be a root-owned, non-writable, non-symlink directory.
	run, err := unix.Open("/run", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		pin.close()
		return nil, nil, ErrDenied
	}
	defer unix.Close(run)
	if !protectedLinuxDirectory(run, false) {
		pin.close()
		return nil, nil, ErrDenied
	}
	endpoint, err := newHelperUnixEndpointAt(linuxHelperSocketDirectory, uint32(uid))
	if err != nil {
		pin.close()
		return nil, nil, err
	}
	return endpoint, pin, nil
}

// The path argument is private and permits isolated filesystem tests;
// the native entry always uses the fixed protected /run directory.
func newHelperUnixEndpointAt(dir string, uid uint32) (*helperUnixEndpoint, error) {
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, ErrDenied
	}
	path := filepath.Join(dir, helperSocketName)
	e := &helperUnixEndpoint{dir: dir, path: path}
	ok := false
	defer func() {
		if !ok {
			e.close()
		}
	}()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, ErrDenied
	}
	listener.SetUnlinkOnClose(false)
	e.listener = listener
	// Until the socket has its final mode the directory is private.
	// The enrolled user owns the socket but cannot replace it: the
	// directory is launcher-owned and never writable by that user.
	if os.Chown(path, int(uid), -1) != nil || os.Chmod(path, 0600) != nil ||
		os.Chmod(dir, 0711) != nil {
		return nil, ErrDenied
	}
	ok = true
	return e, nil
}

func (e *helperUnixEndpoint) close() {
	if e.listener != nil {
		_ = e.listener.Close()
		_ = os.Remove(e.path)
	}
	_ = os.Remove(e.dir)
}

// Exactly one authenticated stream is accepted. Cancellation closes the
// listener/stream; lifetime and image checks continue while IPC is armed.
// The caller retains the coordinator and must resolve any failed lease
// using independently verified native cleanup.
func (e *helperUnixEndpoint) serve(ctx context.Context, pin *helperUnixPeerPin, control *HelperLocalControl) error {
	if e == nil || e.listener == nil || !pin.matchesImage() || control == nil || ctx.Err() != nil {
		return ErrDenied
	}
	defer e.close()
	closed := context.AfterFunc(ctx, func() { _ = e.listener.Close() })
	defer closed()
	if err := e.listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	conn, err := e.listener.AcceptUnix()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = e.listener.Close()
	if pin.verify(conn) != nil {
		return ErrDenied
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(250 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-timer.C:
				if !pin.matchesImage() {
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
