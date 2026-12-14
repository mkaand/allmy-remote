package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/agentupdate"
	"golang.org/x/sys/windows"
)

// Explicit maintenance only, from the independently verified staged CLI.
// Never run this operation as Administrator or from a remote agent session.
func runWindowsStableTransition(args []string) error {
	if versionLabel() != "v0.2.1" || !localConsoleSession() {
		return errors.New("first stable transition requires the local desktop")
	}
	var elevation, size uint32
	if err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevation)), 4, &size); err != nil || size != 4 || elevation != 0 {
		return errors.New("ordinary desktop user required")
	}
	fs := flag.NewFlagSet("stable-transition", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	target := fs.String("install-dir", "", "existing installation directory")
	oldCLI := fs.String("old-cli-sha256", "", "reviewed installed CLI hash")
	oldGUI := fs.String("old-gui-sha256", "", "reviewed installed GUI hash")
	newCLI := fs.String("new-cli-sha256", "", "reviewed staged CLI hash")
	newGUI := fs.String("new-gui-sha256", "", "reviewed staged GUI hash")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return errors.New("invalid stable transition arguments")
	}
	exe, err := os.Executable()
	if err != nil || filepath.Base(exe) != "allmy-agent.exe" || windowsOrdinaryPath(exe, false) != nil ||
		windowsOrdinaryPath(*target, true) != nil {
		return errors.New("verified separate staging and existing installation required")
	}
	source := filepath.Dir(exe)
	if strings.EqualFold(source, *target) || windowsOrdinaryPath(filepath.Join(source, "allmy-remote.exe"), false) != nil {
		return errors.New("invalid transition staging pair")
	}
	targets, err := windowsUpdateTargets(filepath.Join(*target, "allmy-remote.exe"))
	if err != nil {
		return err
	}
	enrollment, lock, err := localPaths()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	if windowsOrdinaryPath(enrollment, false) != nil {
		return errors.New("existing enrollment required")
	}
	// The existing account must still be able to read its own enrollment.
	// No identity or credential is printed or modified.
	if state, err := load(enrollment); err != nil || !state.Valid() {
		return errors.New("existing enrollment unavailable")
	}
	root := filepath.Join(filepath.Dir(enrollment), "agent-update")
	if _, err := os.Lstat(root); err == nil {
		if windowsOrdinaryPath(root, true) != nil {
			return errors.New("unsafe update root")
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 0 {
			return errors.New("existing update work requires normal recovery")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, path := range targets {
		sibling := path + ".allmy-update-new"
		if _, err := os.Lstat(sibling); err == nil && windowsOrdinaryPath(sibling, false) != nil {
			return errors.New("unsafe existing replacement")
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	old := map[string]string{"allmy-agent.exe": *oldCLI, "allmy-remote.exe": *oldGUI}
	next := map[string]string{"allmy-agent.exe": *newCLI, "allmy-remote.exe": *newGUI}
	if err := agentupdate.ReviewedWindowsTransition(source, *target, old, next); err != nil {
		return err
	}
	fmt.Println("STABLE TRANSITION PASS. Enrollment and preferences retained. Launch the installed GUI explicitly.")
	return nil
}
