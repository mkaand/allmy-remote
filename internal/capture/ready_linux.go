//go:build linux && cgo && linuxdesktop

package capture

/*
#cgo pkg-config: gio-unix-2.0 libpipewire-0.3
#include "ready_linux.h"
*/
import "C"

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"time"
)

type readyRequest struct {
	ctx   context.Context
	reply chan error
}

// ReadyMode owns one opt-in, user-session-only GNOME inhibitor and display
// power controller. The worker is the sole owner of all native state.
type ReadyMode struct {
	enabled atomic.Bool
	viewing atomic.Bool
	change  chan struct{}
	wake    chan readyRequest
	done    chan struct{}
}

func NewReadyMode() *ReadyMode {
	return &ReadyMode{change: make(chan struct{}, 1), wake: make(chan readyRequest), done: make(chan struct{})}
}

func (r *ReadyMode) signal() {
	select {
	case r.change <- struct{}{}:
	default:
	}
}

func (r *ReadyMode) Enable(enabled bool) {
	r.enabled.Store(enabled)
	r.signal()
}

// BeginView runs only after authenticated viewer proof, before portal capture.
// The caller must defer EndView, including when wake fails.
func (r *ReadyMode) BeginView(ctx context.Context) error {
	r.viewing.Store(true)
	r.signal()
	if !r.enabled.Load() {
		return ctx.Err()
	}
	req := readyRequest{ctx: ctx, reply: make(chan error, 1)}
	select {
	case r.wake <- req:
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		return errors.New("remote ready controller stopped")
	}
	select {
	case err := <-req.reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		return errors.New("remote ready controller stopped")
	}
}

func (r *ReadyMode) EndView() {
	r.viewing.Store(false)
	r.signal()
}

func (r *ReadyMode) Wait() { <-r.done }

// -1: no action, 0: wake owned sleep, 3: sleep. Never override a foreign
// power state. Idle delay zero preserves the system's Never setting.
func readyPowerAction(power int, viewing, canSleep bool, idleMS uint64, delay uint32, hold bool) int {
	if power == 3 && (viewing || !canSleep || delay == 0 || idleMS < uint64(delay)*1000 || hold) {
		return 0
	}
	if power == 0 && !viewing && canSleep && delay > 0 && idleMS >= uint64(delay)*1000 && !hold {
		return 3
	}
	return -1
}

// No timer or native bus connection is retained while disabled. The bounded
// one-second observation interval is used only during explicit opt-in.
func (r *ReadyMode) Run(ctx context.Context, report func(string)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(r.done)
	var native *C.am_ready
	var lastReport string
	notify := func(s string) {
		if s != lastReport {
			lastReport = s
			report(s)
		}
	}
	release := func() {
		if native != nil {
			C.am_ready_free(native)
			native = nil
		}
	}
	defer release()
	var retryAt, endedAt time.Time
	var wasViewing bool
	step := func(force bool, request context.Context) error {
		if !r.enabled.Load() {
			release()
			notify("Off")
			return nil
		}
		if request.Err() != nil || ctx.Err() != nil {
			return context.Canceled
		}
		if native == nil {
			if !force && time.Now().Before(retryAt) {
				return nil
			}
			native = C.am_ready_new()
			if native == nil {
				retryAt = time.Now().Add(5 * time.Second)
				notify("Paused: unlocked supported GNOME Wayland session required")
				return errors.New("remote ready mode unavailable")
			}
		}
		var power, canSleep C.int
		var idle C.guint64
		var delay C.guint32
		if C.am_ready_sample(native, &power, &idle, &delay, &canSleep) == 0 {
			release()
			retryAt = time.Now().Add(5 * time.Second)
			notify("Paused: display or local session unavailable")
			return errors.New("remote ready session unavailable")
		}
		viewing := r.viewing.Load()
		if wasViewing && !viewing {
			endedAt = time.Now()
		}
		wasViewing = viewing
		hold := !endedAt.IsZero() && time.Since(endedAt) < time.Duration(delay)*time.Second
		action := readyPowerAction(int(power), viewing, canSleep != 0, uint64(idle), uint32(delay), hold)
		if !r.enabled.Load() || request.Err() != nil || ctx.Err() != nil {
			return context.Canceled
		}
		if action >= 0 {
			// Recheck view state to avoid initiating sleep during a new view.
			if action == 3 && r.viewing.Load() {
				return nil
			}
			if C.am_ready_set_power(native, C.int(action)) == 0 {
				release()
				retryAt = time.Now().Add(5 * time.Second)
				notify("Paused: display power change unverified")
				return errors.New("remote ready display power unavailable")
			}
			power = C.int(action)
		}
		if power == 3 {
			notify("Ready: display sleeping; automatic idle lock inhibited")
		} else {
			notify("Ready: automatic idle lock inhibited")
		}
		if force && power != 0 {
			return errors.New("remote ready display not awake")
		}
		return nil
	}
	notify("Off")
	for {
		var timer *time.Timer
		var tick <-chan time.Time
		if r.enabled.Load() {
			timer = time.NewTimer(time.Second)
			tick = timer.C
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-r.change:
			_ = step(false, ctx)
		case req := <-r.wake:
			req.reply <- step(true, req.ctx)
		case <-tick:
			_ = step(false, ctx)
		}
		if timer != nil {
			timer.Stop()
		}
	}
}
