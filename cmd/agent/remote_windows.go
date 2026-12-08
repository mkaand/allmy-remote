package main

import (
	"context"
	"net/http"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/media"
)

type remoteUIOffer struct {
	ctx     context.Context
	request agent.ViewRequest
	done    chan struct{}
}

// The control reader stays responsive while the UI thread handles consent.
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
	if !offer.request.Secure() || u.remotePrompt || u.preview != nil || u.exiting || offer.ctx.Err() != nil || !u.busy || u.cancel == nil || !u.state.Valid() {
		close(offer.done)
		return
	}
	u.remotePrompt = true
	u.requestRemoteView(offer.ctx, offer.request.Approve)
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
// ticket after consent and indicator setup. Control loss cancels the parent.
func (u *nativeUI) requestRemoteView(parent context.Context, approve func(context.Context) (agent.MediaGrant, error)) {
	if approve == nil || !u.busy || u.cancel == nil || !u.state.Valid() {
		return
	}
	secret, err := media.NewMediaSecret()
	if err != nil {
		return
	}
	state := u.state
	u.openRemotePreview(parent, media.MediaCode(secret), func(ctx context.Context, allowed func() bool) error {
		defer clear(secret[:])
		if ctx.Err() != nil || !allowed() {
			return context.Canceled
		}
		grant, err := approve(ctx)
		if err != nil {
			return err
		}
		return agent.RunSecureMediaSender(ctx, state, grant, http.DefaultClient, allowed, capture.RunPrimary, secret[:])
	})
	if u.preview == nil || u.preview.remote == nil {
		clear(secret[:])
	}
}
