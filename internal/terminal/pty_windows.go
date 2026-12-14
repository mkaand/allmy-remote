//go:build windows

package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const outputQueueSize = 16

// WindowsPTY owns one ConPTY and one job object. No network or automatic
// launch is provided here; the authenticated session controller owns that gate.
type WindowsPTY struct {
	input     windows.Handle
	output    windows.Handle
	console   windows.Handle
	job       windows.Handle
	process   windows.Handle
	cancel    context.CancelFunc
	ctx       context.Context
	done      chan struct{}
	drained   chan struct{}
	chunks    chan []byte
	readMu    sync.Mutex
	remainder []byte
	writeMu   sync.Mutex
	consoleMu sync.Mutex
	closing   bool
	exitCode  int
	waitErr   error
	outputErr error
}

func windowsTerminalIdentity(wantElevated bool) error {
	var session, elevated, returned uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil || session == 0 {
		return errors.New("terminal requires an interactive Windows user")
	}
	if err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevated)), 4, &returned); err != nil || returned != 4 || elevated > 1 ||
		(elevated == 1) != wantElevated {
		return errors.New("terminal privilege does not match requested identity")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil ||
		user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) ||
		user.User.Sid.IsWellKnown(windows.WinLocalServiceSid) ||
		user.User.Sid.IsWellKnown(windows.WinNetworkServiceSid) {
		return errors.New("terminal requires an interactive user identity")
	}
	if wantElevated {
		groups, err := windows.GetCurrentProcessToken().GetTokenGroups()
		if err != nil || groups == nil || !enabledAdministratorGroup(groups.AllGroups()) {
			return errors.New("terminal requires enabled Administrator membership")
		}
		restricted, err := windows.GetCurrentProcessToken().IsRestricted()
		if err != nil || restricted {
			return errors.New("restricted Administrator token denied")
		}
	}
	return nil
}

func enabledAdministratorGroup(groups []windows.SIDAndAttributes) bool {
	for _, group := range groups {
		if group.Sid != nil && group.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) &&
			group.Attributes&windows.SE_GROUP_ENABLED != 0 &&
			group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
			return true
		}
	}
	return false
}

// Build a fresh environment from OS-derived paths. Do not inherit user PATH,
// module lookup, startup hooks or secrets from the parent process.
func administratorEnvironment(systemDir string) []uint16 {
	root := filepath.Dir(systemDir)
	return utf16.Encode([]rune("PATH=" + systemDir + "\x00" +
		"PATHEXT=.COM;.EXE;.BAT;.CMD\x00" +
		"PSModulePath=" + filepath.Join(systemDir, "WindowsPowerShell", "v1.0", "Modules") + "\x00" +
		"SystemRoot=" + root + "\x00" +
		"WINDIR=" + root + "\x00\x00"))
}

// WindowsAdministratorIdentity verifies the local elevated interactive token.
// It does not grant elevation or authorize remote access.
func WindowsAdministratorIdentity() error {
	return windowsTerminalIdentity(true)
}

func ordinaryWindowsUser() error {
	return windowsTerminalIdentity(false)
}

func StartWindowsPTY(ctx context.Context, columns, rows uint16) (*WindowsPTY, error) {
	if err := ordinaryWindowsUser(); err != nil {
		return nil, err
	}
	return startWindowsPTY(ctx, columns, rows)
}

// StartWindowsAdministratorPTY is a local adapter for an already elevated
// interactive user. It never requests UAC or creates a privileged endpoint.
// Its future protected caller must establish authorization and a safe environment.
func StartWindowsAdministratorPTY(ctx context.Context, columns, rows uint16) (*WindowsPTY, error) {
	if err := windowsTerminalIdentity(true); err != nil {
		return nil, err
	}
	return startWindowsPTYWithDirectory(ctx, columns, rows, true)
}

func startWindowsPTY(ctx context.Context, columns, rows uint16) (*WindowsPTY, error) {
	return startWindowsPTYWithDirectory(ctx, columns, rows, false)
}

func startWindowsPTYWithDirectory(ctx context.Context, columns, rows uint16, elevated bool) (*WindowsPTY, error) {
	if _, err := EncodeResize(columns, rows); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	shell := filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe")
	app, err := windows.UTF16PtrFromString(shell)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.EscapeArg(shell) + " -NoLogo -NoProfile")
	if err != nil {
		return nil, err
	}
	home := dir
	if !elevated {
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	cwd, err := windows.UTF16PtrFromString(home)
	if err != nil {
		return nil, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	owned := true
	defer func() {
		if owned {
			_ = windows.CloseHandle(job)
		}
	}()
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, err
	}
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, err
	}
	defer func() {
		if inRead != 0 {
			_ = windows.CloseHandle(inRead)
		}
		if owned {
			_ = windows.CloseHandle(inWrite)
		}
	}()
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		return nil, err
	}
	defer func() {
		if outWrite != 0 {
			_ = windows.CloseHandle(outWrite)
		}
		if owned {
			_ = windows.CloseHandle(outRead)
		}
	}()
	var console windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: int16(columns), Y: int16(rows)}, inRead, outWrite, 0, &console); err != nil {
		return nil, err
	}
	_ = windows.CloseHandle(inRead)
	inRead = 0
	_ = windows.CloseHandle(outWrite)
	outWrite = 0
	work, cancel := context.WithCancel(ctx)
	s := &WindowsPTY{
		input: inWrite, output: outRead, console: console, job: job,
		cancel: cancel, ctx: work, done: make(chan struct{}),
		drained: make(chan struct{}), chunks: make(chan []byte, outputQueueSize),
		exitCode: -1,
	}
	// Start draining before CreateProcess, including its failure path.
	// On cancellation, discard only terminal shutdown output so closing
	// older ConPTY implementations cannot wait on an undrained pipe.
	go s.drain()
	defer func() {
		if owned {
			cancel()
			windows.ClosePseudoConsole(console)
			<-s.drained
		}
	}()
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	// The attribute's value is HPCON itself, not a pointer to a handle.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		unsafe.Pointer(console), unsafe.Sizeof(console)); err != nil {
		return nil, err
	}
	var startup windows.StartupInfoEx
	startup.StartupInfo.Cb = uint32(unsafe.Sizeof(startup))
	// Prevent CreateProcess from duplicating redirected parent stdio into
	// the child. Null standard handles let ConPTY establish its own console
	// handles even when the agent or CI runner has redirected output.
	startup.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	startup.ProcThreadAttributeList = attrs.List()
	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED)
	var environment *uint16
	if elevated {
		block := administratorEnvironment(dir)
		environment = &block[0]
		flags |= windows.CREATE_UNICODE_ENVIRONMENT
	}
	if err := windows.CreateProcess(app, line, nil, nil, false,
		flags, environment, cwd, &startup.StartupInfo, &pi); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(pi.Thread)
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		_ = windows.CloseHandle(pi.Process)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		_ = windows.CloseHandle(pi.Process)
		return nil, err
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		_ = windows.CloseHandle(pi.Process)
		return nil, err
	}
	s.process = pi.Process
	owned = false
	go s.supervise()
	return s, nil
}

func (s *WindowsPTY) drain() {
	defer close(s.drained)
	defer close(s.chunks)
	var buffer [4096]byte
	for {
		var n uint32
		err := windows.ReadFile(s.output, buffer[:], &n, nil)
		if n > 0 && s.ctx.Err() == nil {
			chunk := append([]byte(nil), buffer[:n]...)
			timer := time.NewTimer(5 * time.Second)
			select {
			case s.chunks <- chunk:
			case <-s.ctx.Done():
			case <-timer.C:
				s.outputErr = errors.New("terminal output backpressure")
				s.cancel()
			}
			timer.Stop()
		}
		if err != nil || n == 0 {
			if err != nil && !errors.Is(err, windows.ERROR_BROKEN_PIPE) && !errors.Is(err, windows.ERROR_NO_DATA) {
				s.outputErr = errors.Join(s.outputErr, err)
				s.cancel()
			}
			return
		}
	}
}

func (s *WindowsPTY) supervise() {
	defer close(s.done)
	defer s.cancel()
	naturalExit := false
	for s.ctx.Err() == nil {
		event, err := windows.WaitForSingleObject(s.process, 100)
		if err != nil {
			s.waitErr = err
			break
		}
		if event == windows.WAIT_OBJECT_0 {
			naturalExit = true
			break
		}
	}
	// Preserve natural exit status; terminate remaining job members even
	// when the shell itself exited first. No breakaway flag is enabled.
	var code uint32
	if err := windows.GetExitCodeProcess(s.process, &code); err != nil {
		s.waitErr = errors.Join(s.waitErr, err)
	} else if naturalExit || code != 259 {
		s.exitCode = int(code)
	}
	if err := windows.TerminateJobObject(s.job, 1); err != nil {
		s.waitErr = errors.Join(s.waitErr, err)
	}
	_ = windows.CloseHandle(s.job)
	_, err := windows.WaitForSingleObject(s.process, windows.INFINITE)
	s.waitErr = errors.Join(s.waitErr, err)
	_ = windows.CloseHandle(s.process)
	s.consoleMu.Lock()
	s.closing = true
	windows.ClosePseudoConsole(s.console)
	s.consoleMu.Unlock()
	<-s.drained
	s.waitErr = errors.Join(s.waitErr, s.outputErr)
	_ = windows.CloseHandle(s.output)
	s.writeMu.Lock()
	_ = windows.CloseHandle(s.input)
	s.input = 0
	s.writeMu.Unlock()
}

func (s *WindowsPTY) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if len(s.remainder) == 0 {
		chunk, ok := <-s.chunks
		if !ok {
			return 0, io.EOF
		}
		s.remainder = chunk
	}
	n := copy(p, s.remainder)
	s.remainder = s.remainder[n:]
	return n, nil
}

func (s *WindowsPTY) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(p) > MaxData {
		return 0, ErrProtocol
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.ctx.Err() != nil || s.input == 0 {
		return 0, os.ErrClosed
	}
	var n uint32
	err := windows.WriteFile(s.input, p, &n, nil)
	return int(n), err
}

func (s *WindowsPTY) Resize(columns, rows uint16) error {
	if _, err := EncodeResize(columns, rows); err != nil {
		return err
	}
	s.consoleMu.Lock()
	defer s.consoleMu.Unlock()
	if s.closing || s.ctx.Err() != nil {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(s.console, windows.Coord{X: int16(columns), Y: int16(rows)})
}

func (s *WindowsPTY) Wait() (int, error) {
	<-s.done
	return s.exitCode, s.waitErr
}

func (s *WindowsPTY) Close() error {
	s.cancel()
	_, err := s.Wait()
	return err
}
