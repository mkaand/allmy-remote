package main

import (
	"context"
	"time"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

type windowsTerminalOffer struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan agent.State
	done   chan struct{}
}

func (u *nativeUI) changeTerminalPreference() {
	if u.exiting || u.terminalReconnect || !u.state.Valid() {
		return
	}
	want := !u.terminalEnabled
	if want && (u.preview != nil || !alert(u.hwnd, "Allow the authenticated dashboard operator to open a PowerShell terminal as this user without a separate local prompt each time?", true)) {
		return
	}
	if err := saveWindowsTerminal(u.state, want); err != nil {
		alert(u.hwnd, "Could not save Remote Terminal preference.", false)
		return
	}
	u.terminalEnabled = want
	if !want {
		u.stopTerminal()
	}
	if u.busy && u.cancel != nil {
		// A new control connection must negotiate the updated capability.
		// Do not reuse the old connection generation or authorization.
		u.terminalReconnect = true
		u.stopWork()
	} else {
		u.refresh()
	}
}

func (u *nativeUI) handleTerminalOffer(control context.Context, request agent.TerminalRequest) {
	ctx, cancel := context.WithCancel(control)
	defer cancel()
	offer := &windowsTerminalOffer{ctx: ctx, cancel: cancel, ready: make(chan agent.State, 1), done: make(chan struct{})}
	u.mu.Lock()
	if u.terminalOffer != nil {
		u.mu.Unlock()
		return
	}
	u.terminalOffer = offer
	u.mu.Unlock()
	defer func() {
		cancel()
		close(offer.done)
		user32.NewProc("PostMessageW").Call(u.hwnd, wmTerminalDone, 0, 0)
	}()
	ok, _, _ := user32.NewProc("PostMessageW").Call(u.hwnd, wmTerminal, 0, 0)
	if ok == 0 {
		return
	}
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		return
	case state := <-offer.ready:
		_ = request.Run(ctx, func() bool {
			return ctx.Err() == nil && loadWindowsTerminal(state) && localConsoleSession()
		}, func(ctx context.Context, columns, rows uint16) (agent.TerminalProcess, error) {
			return terminal.StartWindowsPTY(ctx, columns, rows)
		})
	}
}

func (u *nativeUI) dispatchTerminalOffer() {
	u.mu.Lock()
	offer := u.terminalOffer
	u.mu.Unlock()
	if offer == nil || offer == u.terminalActive {
		return
	}
	if offer.ctx.Err() != nil || u.exiting || u.terminalReconnect || !u.busy || u.cancel == nil ||
		!u.state.Valid() || !u.terminalEnabled || !loadWindowsTerminal(u.state) || u.preview != nil || u.helper.busy() ||
		!localConsoleSession() || !u.tray || u.remoteIcon == 0 {
		offer.cancel()
		return
	}
	u.terminalActive = offer
	// Do not approve the shell unless the visible local Stop affordance
	// has been established. Keep the red indicator until process cleanup.
	if !u.notify(1, "Remote terminal active") {
		offer.cancel()
		return
	}
	u.report("Connected; terminal active. Disconnect or tray Stop.")
	u.refresh()
	offer.ready <- u.state
}

func (u *nativeUI) stopTerminal() {
	u.helper.stop()
	u.mu.Lock()
	offer := u.terminalOffer
	u.mu.Unlock()
	if offer != nil {
		offer.cancel()
	}
}

func (u *nativeUI) finishTerminalOffer() {
	u.mu.Lock()
	offer := u.terminalOffer
	if offer == nil {
		u.mu.Unlock()
		return
	}
	select {
	case <-offer.done:
		u.terminalOffer = nil
	default:
		u.mu.Unlock()
		return
	}
	u.mu.Unlock()
	if u.terminalActive == offer {
		u.terminalActive = nil
		if !u.exiting && u.cancel != nil {
			u.report("Connected; terminal ended.")
		} else if u.tray {
			u.notify(1, "Open agent")
		}
	}
	u.refresh()
}
