package main

import (
	"context"
	"testing"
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
