//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"time"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

type linuxTerminalOffer struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan struct{}
}

// The control worker owns the native PTY until cleanup finishes. GTK owns
// the local indicator and Stop actions. Login monitoring uses logind only.
func runLinuxTerminalOffer(control context.Context, state agent.State, request agent.TerminalRequest, publish func(desktopEvent)) {
	if control.Err() != nil || !linuxTerminalEnabled(state) {
		return
	}
	ctx, cancel := context.WithCancel(control)
	defer cancel()
	initial := make(chan bool, 1)
	loginDone := make(chan struct{})
	go func() {
		defer close(loginDone)
		defer cancel()
		capture.WatchLocalLogin(ctx, initial)
	}()
	defer func() {
		cancel()
		<-loginDone
	}()
	select {
	case <-ctx.Done():
		return
	case ok := <-initial:
		if !ok {
			return
		}
	}
	offer := &linuxTerminalOffer{ctx: ctx, cancel: cancel, ready: make(chan struct{}, 1)}
	publish(desktopEvent{kind: "terminal-offer", terminal: offer})
	var status string
	defer func() {
		cancel()
		publish(desktopEvent{kind: "terminal-ended", terminal: offer, text: status})
	}()
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		return
	case <-offer.ready:
	}
	err := request.Run(ctx, func() bool {
		return ctx.Err() == nil && linuxTerminalEnabled(state)
	}, func(ctx context.Context, columns, rows uint16) (agent.TerminalProcess, error) {
		return terminal.StartLinuxPTY(ctx, columns, rows)
	})
	if err != nil && ctx.Err() == nil {
		status = "Connected; terminal session failed."
	}
}
