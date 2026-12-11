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
	"github.com/mkaand/allmy-remote/internal/media"
)

type linuxRemoteOffer struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan struct{}
}

// A control worker owns the secret, proof and capture lifetime; GTK owns
// the tray and existing status. System portal permission remains independent.
func runLinuxRemoteOffer(control context.Context, state agent.State, request agent.ViewRequest, publish func(desktopEvent), readyMode *capture.ReadyMode) {
	if !request.Secure() || control.Err() != nil {
		return
	}
	// Capability negotiation must not pin a transient locked-session failure
	// for the whole control connection. Recheck actual eligibility per offer.
	if !(linuxX11Consent(state) && capture.X11Available(control)) {
		if err := capture.PortalProbe(control); err != nil {
			log.Print("remote view denied: local graphical session unavailable")
			return
		}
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
	ref := media.DiagnosticRef(grant.Session)
	log.Printf("media ref=%s stage=linux_grant_ready", ref)
	err = agent.RunSecureMediaSender(ctx, state, grant, http.DefaultClient, func() bool {
		return ctx.Err() == nil
	}, func(captureCtx context.Context, consume func(capture.Frame) error) error {
		defer readyMode.EndView()
		if err := readyMode.BeginView(captureCtx); err != nil {
			return &capture.PortalStageError{Stage: "remote ready display unavailable"}
		}
		first := true
		consumeFrame := func(frame capture.Frame) error {
			if first {
				log.Printf("media ref=%s stage=linux_first_frame", ref)
				first = false
			}
			return consume(frame)
		}
		// Native X11 is a separately approved route, never a fallback
		// from a failed or denied Wayland portal. Select before touching
		// any one-use portal restore token.
		if linuxX11Consent(state) && capture.X11Available(captureCtx) {
			log.Printf("media ref=%s stage=linux_x11_begin", ref)
			return capture.RunX11Primary(captureCtx, consumeFrame)
		}
		log.Printf("media ref=%s stage=linux_portal_begin", ref)
		err := capture.RunPortalPersistent(captureCtx, func(storageCtx context.Context) (string, bool, error) {
			restore, storageErr := takeLinuxRestore(storageCtx, state)
			if storageErr != nil {
				log.Printf("media ref=%s stage=linux_restore_unavailable", ref)
				if credentialMode == modeBroker {
					return "", false, &capture.PortalStageError{Stage: "protected screen permission unavailable"}
				}
				return "", false, nil
			}
			return restore, true, nil
		}, func(storageCtx context.Context, next string) error {
			err := saveLinuxRestore(storageCtx, state, next)
			if err != nil {
				log.Printf("media ref=%s stage=linux_restore_save_failed", ref)
			} else {
				log.Printf("media ref=%s stage=linux_restore_saved", ref)
			}
			return err
		}, consumeFrame)
		// Native failures are fixed stage names; do not print arbitrary consumer errors.
		log.Printf("media ref=%s stage=linux_portal_end", ref)
		return err
	}, secret)
	if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
		status = "Connected; remote view failed."
		var stage *capture.PortalStageError
		if errors.As(err, &stage) {
			status = "Connected; " + stage.Error() + "."
			log.Printf("media ref=%s stage=linux_capture_failed reason=%s", ref, stage.Stage)
		}
		// Capture/transport error text is fixed by the native source and sender.
		// Do not log arbitrary errors, identifiers, or credentials.
		log.Print("remote view failed; check local session and portal")
	}
}
