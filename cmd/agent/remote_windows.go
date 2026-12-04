package main

import (
	"context"
	"net/http"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/capture"
)

// requestRemoteView must be called on the UI thread by a future authenticated
// control coordinator. approve must send explicit local approval for the
// current request and return only its newly issued, role-bound attachment.
// The existing local preview and remote view cannot run simultaneously.
// No caller is registered in this increment.
func (u *nativeUI) requestRemoteView(parent context.Context, approve func(context.Context) (agent.MediaGrant, error)) {
	if approve == nil || !u.busy || u.cancel == nil || !u.state.Valid() {
		return
	}
	state := u.state
	u.openRemotePreview(parent, func(ctx context.Context, allowed func() bool) error {
		if ctx.Err() != nil || !allowed() {
			return context.Canceled
		}
		grant, err := approve(ctx)
		if err != nil {
			return err
		}
		return agent.RunMediaSender(ctx, state, grant, http.DefaultClient, allowed, capture.RunPrimary)
	})
}
