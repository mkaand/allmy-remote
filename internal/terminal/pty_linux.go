//go:build linux

package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// LinuxPTY is a single Bash session. Native callers must enforce the
// separate terminal authorization and proof gates before starting it.
// Nothing in this package opens a network connection or starts on its own.
type LinuxPTY struct {
	master    *os.File
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
	exitCode  int
	waitErr   error
}

func openPTY(columns, rows uint16) (*os.File, *os.File, error) {
	if _, err := EncodeResize(columns, rows); err != nil {
		return nil, nil, err
	}
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	master := os.NewFile(uintptr(fd), "terminal-master")
	fail := func(err error) (*os.File, *os.File, error) {
		_ = master.Close()
		return nil, nil, err
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return fail(err)
	}
	// TIOCGPTPEER opens the exact kernel-associated slave without resolving
	// a mutable pathname in /dev/pts. Require a modern supported kernel.
	peer, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCGPTPEER),
		uintptr(unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC))
	if errno != 0 {
		return fail(errno)
	}
	slave := os.NewFile(peer, "terminal-slave")
	if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: columns, Row: rows}); err != nil {
		_ = slave.Close()
		return fail(err)
	}
	return master, slave, nil
}

func StartLinuxPTY(ctx context.Context, columns, rows uint16) (*LinuxPTY, error) {
	if os.Getuid() == 0 || os.Geteuid() != os.Getuid() {
		return nil, errors.New("terminal requires an ordinary non-root desktop user")
	}
	return startLinuxPTY(ctx, columns, rows, false)
}

// StartLinuxRootPTY is for a separately authorized, already-root local
// process. It never elevates its caller or creates a privileged endpoint.
func StartLinuxRootPTY(ctx context.Context, columns, rows uint16) (*LinuxPTY, error) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		return nil, errors.New("root terminal requires an existing root process")
	}
	return startLinuxPTY(ctx, columns, rows, true)
}

func startLinuxPTY(ctx context.Context, columns, rows uint16, root bool) (*LinuxPTY, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// PID descriptors prevent signalling a recycled PID. Fail closed on
	// kernels or execution environments which do not support them.
	probe, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		return nil, err
	}
	_ = unix.Close(probe)
	master, slave, err := openPTY(columns, rows)
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	cmd := exec.Command("/bin/bash", "--noprofile", "--norc", "-i")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if root {
		cmd.Dir = "/root"
		cmd.Env = []string{
			"HOME=/root", "USER=root", "LOGNAME=root", "SHELL=/bin/bash",
			"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
			"LANG=C.UTF-8",
		}
	} else {
		cmd.Dir, err = os.UserHomeDir()
		if err != nil {
			_ = master.Close()
			return nil, err
		}
		for _, value := range os.Environ() {
			if !strings.HasPrefix(value, "TERM=") {
				cmd.Env = append(cmd.Env, value)
			}
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := ctx.Err(); err != nil {
		_ = master.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = master.Close()
		return nil, err
	}
	pidfd, err := unix.PidfdOpen(cmd.Process.Pid, 0)
	if err != nil {
		_ = master.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	work, cancel := context.WithCancel(ctx)
	s := &LinuxPTY{master: master, cancel: cancel, done: make(chan struct{}), exitCode: -1}
	go s.supervise(work, cmd, pidfd)
	return s, nil
}

// signalLinuxSession signals only processes still belonging to the private
// session created for this PTY. Keep the leader unreaped during the scan so
// its numeric session ID cannot be reused. pidfds pin individual identities.
// A same-user shell is not a security sandbox: processes deliberately moving
// to another session or changing credentials are not contained by this.
func signalLinuxSession(session int) error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	var result error
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == os.Getpid() {
			continue
		}
		sid, err := unix.Getsid(pid)
		if err != nil || sid != session {
			continue
		}
		fd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			if !errors.Is(err, unix.ESRCH) {
				result = errors.Join(result, err)
			}
			continue
		}
		sid, err = unix.Getsid(pid)
		if err == nil && sid == session {
			err = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
			if err != nil && !errors.Is(err, unix.ESRCH) {
				result = errors.Join(result, err)
			}
		}
		_ = unix.Close(fd)
	}
	return result
}

func (s *LinuxPTY) supervise(ctx context.Context, cmd *exec.Cmd, pidfd int) {
	defer close(s.done)
	defer s.cancel()
	defer unix.Close(pidfd)
	poll := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
	for ctx.Err() == nil {
		n, err := unix.Poll(poll, 100)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			s.waitErr = err
			break
		}
		if n > 0 {
			break
		}
	}
	// Kill the leader first, then the other process groups in its session.
	// Bash job control places foreground/background jobs in separate groups.
	// Keep the leader unreaped until this cleanup has completed.
	if err := unix.PidfdSendSignal(pidfd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		s.waitErr = errors.Join(s.waitErr, err)
	}
	for i := 0; i < 3; i++ {
		s.waitErr = errors.Join(s.waitErr, signalLinuxSession(cmd.Process.Pid))
	}
	err := cmd.Wait()
	if cmd.ProcessState != nil {
		s.exitCode = cmd.ProcessState.ExitCode()
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			s.exitCode = 128 + int(status.Signal())
		}
	}
	var exited *exec.ExitError
	if err != nil && !errors.As(err, &exited) {
		s.waitErr = errors.Join(s.waitErr, err)
	}
	if ctx.Err() != nil {
		_ = s.closeMaster()
	}
}

func (s *LinuxPTY) closeMaster() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.master.Close()
	})
	return s.closeErr
}

func (s *LinuxPTY) Read(p []byte) (int, error) {
	n, err := s.master.Read(p)
	// The Linux PTY reports EIO after the last slave closes.
	if errors.Is(err, unix.EIO) {
		err = io.EOF
	}
	return n, err
}

func (s *LinuxPTY) Write(p []byte) (int, error) {
	return s.master.Write(p)
}

func (s *LinuxPTY) Resize(columns, rows uint16) error {
	if _, err := EncodeResize(columns, rows); err != nil {
		return err
	}
	raw, err := s.master.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	err = raw.Control(func(fd uintptr) {
		ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: columns, Row: rows})
	})
	return errors.Join(err, ioctlErr)
}

// Wait reports the shell's status after session cleanup. Drain output until
// EOF before closing on a normal exit; on cancellation Close unblocks I/O.
func (s *LinuxPTY) Wait() (int, error) {
	<-s.done
	return s.exitCode, s.waitErr
}

func (s *LinuxPTY) Close() error {
	s.cancel()
	err := s.closeMaster()
	_, waitErr := s.Wait()
	return errors.Join(err, waitErr)
}
