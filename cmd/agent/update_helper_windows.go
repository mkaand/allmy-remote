package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mkaand/allmy-remote/internal/agentupdate"
	"golang.org/x/sys/windows"
)

const (
	windowsUpdatePlatform = "windows/amd64"
	windowsHelperName     = "allmy-update-helper.exe"
	windowsHelperArg      = "--update-helper"
	windowsRestartArg     = "--update-restart"
)

// Reject reparse points at every path component, including non-symlink
// junctions. The updater operates only with the current user's privileges.
func windowsOrdinaryPath(path string, directory bool) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("invalid update path")
	}
	for p := path; ; p = filepath.Dir(p) {
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		attr, err := windows.GetFileAttributes(name)
		if err != nil || attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("unsafe update path")
		}
		wantDir := directory || p != path
		if (attr&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != wantDir {
			return errors.New("unexpected update path type")
		}
		if filepath.Dir(p) == p {
			return nil
		}
	}
}

func windowsUpdateRoot(enrollment string, create bool) (string, error) {
	dir := filepath.Dir(enrollment)
	if err := windowsOrdinaryPath(dir, true); err != nil {
		return "", err
	}
	root := filepath.Join(dir, "agent-update")
	if create {
		if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	if _, err := os.Lstat(root); err != nil {
		return "", err
	}
	if err := windowsOrdinaryPath(root, true); err != nil {
		return "", err
	}
	return root, nil
}

func windowsUpdateTargets(gui string) (map[string]string, error) {
	if filepath.Base(gui) != "allmy-remote.exe" {
		return nil, errors.New("unrecognized GUI executable location")
	}
	targets := map[string]string{
		"allmy-remote.exe": gui,
		"allmy-agent.exe":  filepath.Join(filepath.Dir(gui), "allmy-agent.exe"),
	}
	for _, path := range targets {
		if err := windowsOrdinaryPath(path, false); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

type windowsRestartMode struct {
	hidden  bool
	connect bool
}

func (m windowsRestartMode) args() []string {
	return []string{strconv.FormatBool(m.hidden), strconv.FormatBool(m.connect)}
}

func parseWindowsRestartMode(args []string) (windowsRestartMode, error) {
	var m windowsRestartMode
	if len(args) != 2 || (args[0] != "true" && args[0] != "false") ||
		(args[1] != "true" && args[1] != "false") {
		return m, errors.New("invalid update restart mode")
	}
	m.hidden = args[0] == "true"
	m.connect = args[1] == "true"
	return m, nil
}

// Give the child an actual inherited process handle, not a reusable PID.
// It must wait for this process to exit before taking the normal agent lock.
func launchWindowsUpdateChild(path, operation string, mode windowsRestartMode) error {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, true, windows.GetCurrentProcessId())
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	args := append([]string{operation, strconv.FormatUint(uint64(h), 10)}, mode.args()...)
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:                 true,
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(h)},
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func inheritedWindowsParent(value string) (windows.Handle, string, error) {
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil || n == 0 || uint64(uintptr(n)) != n {
		return 0, "", errors.New("invalid inherited process handle")
	}
	h := windows.Handle(n)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		windows.CloseHandle(h)
		return 0, "", errors.New("cannot identify update parent process")
	}
	return h, filepath.Clean(windows.UTF16ToString(buf[:size])), nil
}

func waitWindowsParent(h windows.Handle) error {
	result, err := windows.WaitForSingleObject(h, 120000)
	if err != nil || result != windows.WAIT_OBJECT_0 {
		return errors.New("update parent did not exit")
	}
	return nil
}

func lockWindowsUpdateAgent() (string, windows.Handle, error) {
	// The parent handle has already signaled. Permit a brief race with normal
	// lock release but never terminate or bypass another running agent.
	for i := 0; i < 20; i++ {
		path, lock, err := localPaths()
		if err == nil {
			return path, lock, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", 0, errors.New("agent update lock unavailable")
}

func removeWindowsUpdateHelper(root string) error {
	path := filepath.Join(root, windowsHelperName)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := windowsOrdinaryPath(path, false); err != nil {
		return err
	}
	return os.Remove(path)
}

// startWindowsPending must run under the existing agent lock, on the GUI
// thread with no active or stopping remote view. It never kills processes.
func startWindowsPending(root string, mode windowsRestartMode) (bool, error) {
	if err := agentupdate.CleanCompleted(root); err != nil {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(root, "pending")); errors.Is(err, os.ErrNotExist) {
		return false, removeWindowsUpdateHelper(root)
	} else if err != nil {
		return false, err
	}
	gui, err := os.Executable()
	if err != nil {
		return false, err
	}
	if _, err := windowsUpdateTargets(gui); err != nil {
		return false, err
	}
	key, err := agentupdate.TrustedKey()
	if err != nil {
		return false, err
	}
	pending, err := agentupdate.OpenPending(root, agentVersion, windowsUpdatePlatform, key)
	if err != nil {
		return false, err
	}
	if err := removeWindowsUpdateHelper(root); err != nil {
		return false, err
	}
	helper, err := pending.PrepareWindowsHelper()
	if err != nil {
		return false, err
	}
	if err := pending.VerifyWindowsHelper(helper); err != nil {
		return false, err
	}
	if err := launchWindowsUpdateChild(helper, windowsHelperArg, mode); err != nil {
		_ = removeWindowsUpdateHelper(root)
		return false, err
	}
	return true, nil
}

func runWindowsUpdateHelper(args []string) error {
	if len(args) != 3 {
		return errors.New("invalid update helper arguments")
	}
	mode, err := parseWindowsRestartMode(args[1:])
	if err != nil {
		return err
	}
	parent, gui, err := inheritedWindowsParent(args[0])
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	targets, err := windowsUpdateTargets(gui)
	if err != nil {
		return err
	}
	if err := waitWindowsParent(parent); err != nil {
		return err
	}
	enrollment, lock, err := lockWindowsUpdateAgent()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	root, err := windowsUpdateRoot(enrollment, false)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil || !strings.EqualFold(executable, filepath.Join(root, windowsHelperName)) {
		return errors.New("unexpected helper executable")
	}
	if err := windowsOrdinaryPath(executable, false); err != nil {
		return err
	}
	key, err := agentupdate.TrustedKey()
	if err != nil {
		return err
	}
	pending, err := agentupdate.OpenPending(root, agentVersion, windowsUpdatePlatform, key)
	if err != nil || pending.Version() != versionLabel() {
		return errors.New("helper version does not match pending release")
	}
	if err := pending.VerifyWindowsHelper(executable); err != nil {
		return err
	}
	if err := pending.Install(targets); err != nil {
		// The original GUI or the authenticated new GUI remains at its fixed
		// path. Restart once; the next poll can resume the pending transaction.
		_ = launchWindowsUpdateChild(gui, windowsRestartArg, mode)
		return err
	}
	if err := pending.Finish(targets); err != nil {
		_ = launchWindowsUpdateChild(gui, windowsRestartArg, mode)
		return err
	}
	return launchWindowsUpdateChild(gui, windowsRestartArg, mode)
}

func waitWindowsUpdateRestart(args []string) (windowsRestartMode, error) {
	var mode windowsRestartMode
	if len(args) != 3 {
		return mode, errors.New("invalid update restart arguments")
	}
	mode, err := parseWindowsRestartMode(args[1:])
	if err != nil {
		return mode, err
	}
	parent, path, err := inheritedWindowsParent(args[0])
	if err != nil {
		return mode, err
	}
	defer windows.CloseHandle(parent)
	root := filepath.Join(os.Getenv("LOCALAPPDATA"), "AllMyRemote", "agent-update")
	if !filepath.IsAbs(root) || !strings.EqualFold(path, filepath.Join(root, windowsHelperName)) {
		return mode, errors.New("unexpected update restart parent")
	}
	return mode, waitWindowsParent(parent)
}
