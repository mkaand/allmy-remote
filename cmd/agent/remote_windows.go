package main

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"time"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/media"
)

type remoteUIOffer struct {
	ctx     context.Context
	request agent.ViewRequest
	done    chan struct{}
}

// The control reader stays responsive while the UI thread starts capture.
// A single mailbox is sufficient; late/canceled offers are never approved.
func (u *nativeUI) handleRemoteOffer(ctx context.Context, request agent.ViewRequest) {
	offer := &remoteUIOffer{ctx: ctx, request: request, done: make(chan struct{})}
	u.mu.Lock()
	if u.remoteOffer != nil {
		u.mu.Unlock()
		return
	}
	u.remoteOffer = offer
	u.mu.Unlock()
	ok, _, _ := user32.NewProc("PostMessageW").Call(u.hwnd, wmRemote, 0, 0)
	if ok == 0 {
		u.mu.Lock()
		if u.remoteOffer == offer {
			u.remoteOffer = nil
		}
		u.mu.Unlock()
		return
	}
	select {
	case <-ctx.Done():
	case <-offer.done:
	}
	u.mu.Lock()
	if u.remoteOffer == offer {
		u.remoteOffer = nil
	}
	u.mu.Unlock()
}

func (u *nativeUI) dispatchRemoteOffer() {
	u.mu.Lock()
	offer := u.remoteOffer
	u.remoteOffer = nil
	u.mu.Unlock()
	if offer == nil {
		return
	}
	if !offer.request.Secure() || u.remotePrompt || u.preview != nil || u.terminalActive != nil || u.helper.busy() || u.exiting || offer.ctx.Err() != nil || !u.busy || u.cancel == nil || !u.state.Valid() {
		close(offer.done)
		return
	}
	u.remotePrompt = true
	u.requestRemoteView(offer.ctx, offer.request)
	u.remotePrompt = false
	p := u.preview
	if p == nil || p.remote == nil {
		close(offer.done)
		return
	}
	go func() {
		<-p.done
		close(offer.done)
	}()
}

// requestRemoteView runs only on the UI thread. The callback obtains the
// ticket after automatic indicator setup. Control loss cancels the parent.
func (u *nativeUI) requestRemoteView(parent context.Context, request agent.ViewRequest) {
	if !u.busy || u.cancel == nil || !u.state.Valid() {
		return
	}
	secret, err := request.AutomaticSecret()
	if err != nil {
		return
	}
	state := u.state
	u.openRemotePreview(parent, func(ctx context.Context, allowed func() bool) error {
		defer clear(secret)
		if ctx.Err() != nil || !allowed() {
			return context.Canceled
		}
		log := func(message string) { writeRemoteDiagnostic(u.path, message) }
		log("remote_offer_accepted")
		grant, err := request.Approve(ctx)
		if err != nil {
			log("media_grant_failed")
			return err
		}
		log("media_grant_ready ref=" + media.DiagnosticRef(grant.Session))
		err = agent.RunSecureMediaSender(ctx, state, grant, http.DefaultClient, allowed, func(captureCtx context.Context, consume func(capture.Frame) error) error {
			return runRemotePrimary(captureCtx, allowed, u.displayEpoch.Load, u.displayState.Load, consume, log)
		}, secret)
		if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			log("remote_session_failed")
		} else {
			log("remote_session_ended")
		}
		return err
	})
	if u.preview == nil || u.preview.remote == nil {
		clear(secret)
	}
}

// The execution-state request is thread-scoped. Keep it on the capture
// worker only, release it on every exit, and do not change the power plan.
func runRemotePrimary(ctx context.Context, allowed func() bool, epoch func() uint64, displayState func() uint32, consume func(capture.Frame) error, report func(string)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const continuous = 0x80000000
	const displayRequired = 0x00000002
	state := kernel32.NewProc("SetThreadExecutionState")
	if previous, _, _ := state.Call(continuous | displayRequired); previous != 0 {
		defer state.Call(continuous)
		report("display_request_ok")
	} else {
		report("display_request_failed")
	}
	states := [...]string{"unknown", "off", "on", "dimmed"}
	report("display_state=" + states[displayState()%4])
	// A sleeping display can need time to settle. Do not require a physical
	// monitor to turn on: the existing headless path may work with it off.
	deadline := time.Now().Add(2 * time.Second)
	for displayState() == 1 && time.Now().Before(deadline) {
		if ctx.Err() != nil || !allowed() {
			return context.Canceled
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	report("display_ready_state=" + states[displayState()%4])
	return capture.RunResilientPrimary(ctx, allowed, epoch, func() bool { return displayState() == 1 }, consume, report)
}
