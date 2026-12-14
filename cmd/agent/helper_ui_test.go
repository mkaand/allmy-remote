//go:build linux || windows

package main

import (
	"context"
	"testing"

	"github.com/mkaand/allmy-remote/internal/agent"
)

func TestHelperUIBridgeReservation(t *testing.T) {
	b := &helperUIBridge{}
	opened, closed := 0, 0
	available := func() bool { return true }
	open := func() bool {
		opened++
		return b.busy() && b.indicator
	}
	closeIndicator := func() { closed++ }
	pending := agent.HelperLocalStatus{Generation: 1, Pending: true}
	if b.apply(pending, available, open, closeIndicator) != agent.HelperLocalAcknowledge || !b.busy() || opened != 1 {
		t.Fatal("pending helper not reserved before ACK")
	}
	active := agent.HelperLocalStatus{Generation: 1, Active: true}
	if b.apply(active, available, open, closeIndicator) != agent.HelperLocalContinue || !b.busy() {
		t.Fatal("active helper lost reservation")
	}
	b.stopping = true
	if b.apply(agent.HelperLocalStatus{Generation: 1, Stopping: true}, available, open, closeIndicator) != agent.HelperLocalStop || !b.busy() || closed != 0 {
		t.Fatal("Stop released draining helper")
	}
	b.apply(agent.HelperLocalStatus{}, available, open, closeIndicator)
	if b.busy() || closed != 1 {
		t.Fatal("confirmed cleanup did not clear indicator")
	}
}

func TestHelperUIBridgeLossAndUnavailableIndicator(t *testing.T) {
	b := &helperUIBridge{}
	available := func() bool { return true }
	closeIndicator := func() { t.Fatal("unconfirmed cleanup cleared indicator") }
	if b.apply(agent.HelperLocalStatus{Generation: 2, Pending: true}, available, func() bool { return false }, closeIndicator) != agent.HelperLocalStop || !b.busy() {
		t.Fatal("missing indicator allowed ACK")
	}
	b.events = make(chan helperUIEvent, 1)
	b.done = make(chan error, 1)
	b.cancel = func() {}
	b.done <- context.Canceled
	b.dispatch(available, func() bool { return true }, closeIndicator)
	if b.attached() || !b.busy() || !b.failed {
		t.Fatal("lost helper transport advertised idle")
	}
}

func TestHelperLifecyclePresentation(t *testing.T) {
	b := &helperUIBridge{}
	if b.lifecycleLabel() != "Unavailable" || b.canWithdraw() {
		t.Fatal("unattached helper advertised availability")
	}
	b.events = make(chan helperUIEvent, 1)
	if b.lifecycleLabel() != "Local link attached" || !b.canWithdraw() {
		t.Fatal("attached link not represented")
	}
	b.status = agent.HelperLocalStatus{Generation: 1, Pending: true}
	if b.lifecycleLabel() != "Pending" || !b.canWithdraw() {
		t.Fatal("pending helper not represented")
	}
	b.status = agent.HelperLocalStatus{Generation: 1, Active: true}
	if b.lifecycleLabel() != "Active" || !b.canWithdraw() {
		t.Fatal("active helper not represented")
	}
	b.stop()
	if b.lifecycleLabel() != "Stopping" || b.canWithdraw() {
		t.Fatal("withdrawal not represented")
	}
	b.events = nil
	b.failed = true
	if b.lifecycleLabel() != "Cleanup unconfirmed" || b.canWithdraw() {
		t.Fatal("unconfirmed cleanup hidden")
	}
}
