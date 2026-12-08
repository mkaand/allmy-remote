//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"net/http"
	"time"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/media"
)

type linuxRemoteOffer struct {
	ctx     context.Context
	cancel  context.CancelFunc
	approve chan struct{}
	code    string
}

// A control worker owns the secret, proof and capture lifetime; GTK owns
// only the visible consent/Stop window. No GTK call is made off the UI thread.
func runLinuxRemoteOffer(control context.Context, state agent.State, request agent.ViewRequest, publish func(desktopEvent)) {
	if !request.Secure() || control.Err() != nil {
		return
	}
	secret, err := media.NewMediaSecret()
	if err != nil {
		return
	}
	defer clear(secret[:])
	ctx, cancel := context.WithCancel(control)
	defer cancel()
	offer := &linuxRemoteOffer{
		ctx: ctx, cancel: cancel, approve: make(chan struct{}, 1),
		code: media.MediaCode(secret),
	}
	publish(desktopEvent{kind: "remote-offer", remote: offer})
	defer func() {
		cancel()
		publish(desktopEvent{kind: "remote-ended", remote: offer})
	}()
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		return
	case <-offer.approve:
	}
	if ctx.Err() != nil {
		return
	}
	grant, err := request.Approve(ctx)
	if err != nil {
		return
	}
	_ = agent.RunSecureMediaSender(ctx, state, grant, http.DefaultClient, func() bool {
		return ctx.Err() == nil
	}, capture.RunPortal, secret[:])
}
