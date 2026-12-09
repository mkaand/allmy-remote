//go:build linux && cgo && linuxdesktop

package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/capture"
)

type linuxRemoteOffer struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan struct{}
}

// A control worker owns the secret, proof and capture lifetime; GTK owns
// the tray and existing status. System portal permission remains independent.
func runLinuxRemoteOffer(control context.Context, state agent.State, request agent.ViewRequest, publish func(desktopEvent)) {
	if !request.Secure() || control.Err() != nil {
		return
	}
	secret, err := request.AutomaticSecret()
	if err != nil {
		return
	}
	defer clear(secret)
	ctx, cancel := context.WithCancel(control)
	defer cancel()
	offer := &linuxRemoteOffer{
		ctx: ctx, cancel: cancel, ready: make(chan struct{}, 1),
	}
	var status string
	publish(desktopEvent{kind: "remote-offer", remote: offer})
	defer func() {
		cancel()
		publish(desktopEvent{kind: "remote-ended", remote: offer, text: status})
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
	if ctx.Err() != nil {
		return
	}
	grant, err := request.Approve(ctx)
	if err != nil {
		status = "Connected; media grant failed."
		return
	}
	err = agent.RunSecureMediaSender(ctx, state, grant, http.DefaultClient, func() bool {
		return ctx.Err() == nil
	}, capture.RunPortal, secret)
	if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
		status = "Connected; remote view failed."
		// Capture/transport error text is fixed by the native source and sender.
		// Do not log arbitrary errors, identifiers, or credentials.
		log.Print("remote view failed; check local session and portal")
	}
}
