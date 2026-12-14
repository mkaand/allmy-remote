//go:build linux || windows

package main

import (
	"context"
	"net"

	"github.com/mkaand/allmy-remote/internal/agent"
)

// Owned exclusively by the native UI thread. The worker exchanges IPC
// frames; only the UI thread may reserve the slot and acknowledge its
// indicator. Transport loss is not native cleanup.
type helperUIBridge struct {
	events    chan helperUIEvent
	done      chan error
	cancel    context.CancelFunc
	status    agent.HelperLocalStatus
	indicator bool
	stopping  bool
	failed    bool
}

type helperUIEvent struct {
	status agent.HelperLocalStatus
	reply  chan agent.HelperLocalAction
	ctx    context.Context
}

func (b *helperUIBridge) busy() bool {
	return b.status.Generation != 0 || b.failed || b.indicator
}

func (b *helperUIBridge) attached() bool {
	return b.events != nil
}

// Report only observed local IPC lifecycle, never infer durable elevated
// authorization from ordinary GUI settings or from an attached stream.
func (b *helperUIBridge) lifecycleLabel() string {
	switch {
	case b.failed || b.status.Failed:
		return "Cleanup unconfirmed"
	case b.stopping && b.attached(), b.status.Stopping:
		return "Stopping"
	case b.status.Active:
		return "Active"
	case b.status.Pending:
		return "Pending"
	case b.attached():
		return "Local link attached"
	default:
		return "Unavailable"
	}
}

func (b *helperUIBridge) canWithdraw() bool {
	return b.attached() && !b.stopping && !b.failed && !b.status.Retired && !b.status.Failed
}

// Only an independently authenticated local stream may be supplied by
// the trusted launcher. No listener, dialer, or elevation command here.
func (b *helperUIBridge) attach(parent context.Context, conn net.Conn, wake func()) bool {
	if conn == nil {
		return false
	}
	if b.attached() || b.busy() || parent.Err() != nil || wake == nil {
		_ = conn.Close()
		return false
	}
	ctx, cancel := context.WithCancel(parent)
	events := make(chan helperUIEvent, 1)
	done := make(chan error, 1)
	b.events, b.done, b.cancel, b.stopping = events, done, cancel, false
	go func() {
		err := agent.RunHelperLocalIPCClient(ctx, conn, func(wait context.Context, s agent.HelperLocalStatus) agent.HelperLocalAction {
			reply := make(chan agent.HelperLocalAction, 1)
			select {
			case events <- helperUIEvent{status: s, reply: reply, ctx: wait}:
				wake()
			case <-wait.Done():
				return agent.HelperLocalStop
			}
			select {
			case action := <-reply:
				return action
			case <-wait.Done():
				return agent.HelperLocalStop
			}
		})
		done <- err
		wake()
	}()
	return true
}

func (b *helperUIBridge) stop() {
	if b.attached() {
		b.stopping = true
	}
}

// For process teardown only, never a successful cleanup indication.
func (b *helperUIBridge) forceClose() {
	if b.cancel != nil {
		b.cancel()
	}
}

func (b *helperUIBridge) apply(s agent.HelperLocalStatus, available func() bool, open func() bool, closeIndicator func()) agent.HelperLocalAction {
	previous := b.status.Generation
	b.status = s
	if s.Failed {
		b.failed = true
		b.stopping = true
	}
	if s.Generation == 0 || (previous != 0 && previous != s.Generation) {
		if b.indicator && !b.failed {
			b.indicator = false
			closeIndicator()
		}
	}
	if b.stopping || b.failed || s.Retired || !available() {
		b.stopping = true
		return agent.HelperLocalStop
	}
	if s.Pending {
		if !b.indicator {
			// Native rendering may consult this marker.
			b.indicator = true
			if !open() {
				b.indicator = false
				b.stopping = true
				return agent.HelperLocalStop
			}
		}
		if b.stopping {
			return agent.HelperLocalStop
		}
		return agent.HelperLocalAcknowledge
	}
	if s.Active && !b.indicator {
		b.stopping = true
		return agent.HelperLocalStop
	}
	return agent.HelperLocalContinue
}

// Drain queued statuses before the completion event, including the last
// confirmed idle status. An expired UI event cannot issue a late ACK.
func (b *helperUIBridge) dispatch(available func() bool, open func() bool, closeIndicator func()) {
	if !b.attached() {
		return
	}
	consume := func(event helperUIEvent) {
		if event.ctx.Err() != nil {
			b.stopping = true
		}
		event.reply <- b.apply(event.status, available, open, closeIndicator)
	}
	for {
		select {
		case event := <-b.events:
			consume(event)
		default:
			select {
			case err := <-b.done:
				select {
				case event := <-b.events:
					consume(event)
				default:
				}
				b.cancel()
				b.events, b.done, b.cancel = nil, nil, nil
				if b.busy() {
					// Even a nil error cannot replace a missing idle
					// observation at the UI boundary.
					b.failed = true
					b.stopping = true
				} else if err != nil {
					b.stopping = true
				}
				return
			default:
				return
			}
		}
	}
}
