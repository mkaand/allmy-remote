package main

import (
	"context"
	"testing"

	"github.com/mkaand/allmy-remote/internal/agent"
)

func TestWindowsTerminalDefersUpdateUntilCleanup(t *testing.T) {
	u := &nativeUI{}
	if !u.idleForWindowsUpdate() {
		t.Fatal("idle GUI denied")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	offer := &windowsTerminalOffer{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	u.terminalOffer = offer
	if u.idleForWindowsUpdate() {
		t.Fatal("pending offer allowed update")
	}
	u.terminalActive = offer
	cancel()
	if u.idleForWindowsUpdate() {
		t.Fatal("cancelled but draining terminal allowed update")
	}
	close(offer.done)
	u.terminalOffer = nil
	if u.idleForWindowsUpdate() {
		t.Fatal("active indicator allowed update")
	}
	u.terminalActive = nil
	u.terminalReconnect = true
	if u.idleForWindowsUpdate() {
		t.Fatal("capability reconnect allowed update")
	}
	u.terminalReconnect = false
	if !u.idleForWindowsUpdate() {
		t.Fatal("cleaned terminal prevented update")
	}
}

func TestWindowsHelperDefersUpdateUntilConfirmedCleanup(t *testing.T) {
	u := &nativeUI{}
	u.helper.status = agent.HelperLocalStatus{Generation: 1, Pending: true}
	if u.idleForWindowsUpdate() {
		t.Fatal("pending helper allowed update")
	}
	u.helper.status = agent.HelperLocalStatus{Generation: 1, Stopping: true}
	u.helper.failed = true
	if u.idleForWindowsUpdate() {
		t.Fatal("lost helper cleanup allowed update")
	}
	u.helper.status = agent.HelperLocalStatus{}
	u.helper.failed = false
	u.helper.events = make(chan helperUIEvent, 1)
	if u.idleForWindowsUpdate() {
		t.Fatal("armed helper allowed update handoff")
	}
	u.helper.events = nil
	if !u.idleForWindowsUpdate() {
		t.Fatal("cleaned helper prevented update")
	}
}
