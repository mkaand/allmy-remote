package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/mkaand/allmy-remote/internal/agentupdate"
)

const (
	wmWindowsUpdateResult = 0x8004
	windowsUpdateTimer    = 0x414d
)

type windowsUpdateResult struct {
	root     string
	origin   string
	prepared *agentupdate.Prepared
}

func windowsUpdateStartupDelay() time.Duration {
	return agentupdate.StartupDelay()
}

func windowsUpdateRetryDelay() time.Duration {
	return agentupdate.CheckInterval
}

func (u *nativeUI) windowsPendingExists() bool {
	root, err := windowsUpdateRoot(u.path, false)
	if err != nil {
		return false
	}
	_, err = os.Lstat(filepath.Join(root, "pending"))
	return err == nil
}

func (u *nativeUI) scheduleWindowsUpdate(delay time.Duration) {
	user32.NewProc("KillTimer").Call(u.hwnd, windowsUpdateTimer)
	if u.exiting || (!u.autoUpdateEnabled && !u.windowsPendingExists()) {
		return
	}
	ms := delay.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	user32.NewProc("SetTimer").Call(u.hwnd, windowsUpdateTimer, uintptr(ms), 0)
}

func (u *nativeUI) stopWindowsUpdatePolling() {
	user32.NewProc("KillTimer").Call(u.hwnd, windowsUpdateTimer)
	u.updateImmediate = false
	if u.updateCheckCancel != nil {
		u.updateCheckCancel()
	}
}

func (u *nativeUI) shutdownWindowsUpdatePolling() {
	u.stopWindowsUpdatePolling()
	if u.updateCheckDone != nil {
		result := <-u.updateCheckDone
		if result.prepared != nil {
			_ = result.prepared.Stage.Discard(result.root)
		}
		u.updateCheckDone = nil
	}
}

func (u *nativeUI) windowsUpdatePreferenceChanged() {
	u.stopWindowsUpdatePolling()
	if u.autoUpdateEnabled {
		if u.updateCheckDone != nil {
			u.updateImmediate = true
		} else {
			u.scheduleWindowsUpdate(0)
		}
	} else if u.windowsPendingExists() {
		// A committed transaction must be completed forward. OFF prevents
		// any new discovery, downloads and transaction commits.
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
	}
}

func (u *nativeUI) idleForWindowsUpdate() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return interactiveUpdateIdle(u.exiting, u.terminalReconnect, u.busy && u.cancel == nil,
		u.preview != nil || u.remotePrompt || u.remoteOffer != nil,
		u.terminalOffer != nil || u.terminalActive != nil || u.helper.busy() || u.helper.attached())
}

func (u *nativeUI) windowsUpdateRestartMode() windowsRestartMode {
	visible, _, _ := user32.NewProc("IsWindowVisible").Call(u.hwnd)
	return windowsRestartMode{
		hidden:  visible == 0 && u.tray,
		connect: u.state.Valid() && u.busy && u.cancel != nil,
	}
}

func (u *nativeUI) windowsUpdateTick() {
	user32.NewProc("KillTimer").Call(u.hwnd, windowsUpdateTimer)
	if u.exiting || u.updateCheckDone != nil {
		return
	}
	if u.windowsPendingExists() {
		if u.idleForWindowsUpdate() {
			if root, err := windowsUpdateRoot(u.path, false); err == nil {
				if started, _ := startWindowsPending(root, u.windowsUpdateRestartMode()); started {
					u.quit()
					return
				}
			}
		}
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
		return
	}
	if !u.autoUpdateEnabled || !loadWindowsAutoUpdate() {
		return
	}
	if !u.state.Valid() {
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
		return
	}
	if _, err := agentupdate.TrustedKey(); err != nil {
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
		return
	}
	if _, err := windowsUpdateTargets(exe); err != nil {
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
		return
	}
	root, err := windowsUpdateRoot(u.path, true)
	if err != nil {
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
		return
	}
	if err := agentupdate.CleanAbandoned(root); err != nil {
		u.scheduleWindowsUpdate(agentupdate.CheckInterval)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan windowsUpdateResult, 1)
	u.updateCheckContext, u.updateCheckCancel, u.updateCheckDone = ctx, cancel, done
	origin, hwnd := u.state.Origin, u.hwnd
	go func() {
		prepared, _ := agentupdate.CheckAndPrepare(ctx, origin, agentVersion, windowsUpdatePlatform, root)
		done <- windowsUpdateResult{root: root, origin: origin, prepared: prepared}
		user32.NewProc("PostMessageW").Call(hwnd, wmWindowsUpdateResult, 0, 0)
	}()
}

func (u *nativeUI) receiveWindowsUpdateResult() {
	if u.updateCheckDone == nil {
		return
	}
	var result windowsUpdateResult
	select {
	case result = <-u.updateCheckDone:
	default:
		return
	}
	cancelled := u.updateCheckContext.Err() != nil
	u.updateCheckCancel()
	u.updateCheckDone, u.updateCheckContext, u.updateCheckCancel = nil, nil, nil
	if result.prepared != nil {
		defer result.prepared.Stage.Discard(result.root)
	}
	if result.prepared != nil && !cancelled && u.autoUpdateEnabled &&
		loadWindowsAutoUpdate() && u.state.Valid() && u.state.Origin == result.origin && u.idleForWindowsUpdate() {
		key, err := agentupdate.TrustedKey()
		if err == nil {
			p := result.prepared
			if err := agentupdate.BeginPending(result.root, p.Stage, p.Candidate, agentVersion, p.ServerSequence, key); err == nil {
				if started, _ := startWindowsPending(result.root, u.windowsUpdateRestartMode()); started {
					u.quit()
					return
				}
			}
		}
	}
	delay := agentupdate.CheckInterval
	if u.updateImmediate {
		u.updateImmediate = false
		delay = 0
	}
	u.scheduleWindowsUpdate(delay)
}
