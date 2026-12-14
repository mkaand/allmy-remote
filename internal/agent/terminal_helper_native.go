//go:build linux || windows

package agent

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/mkaand/allmy-remote/internal/media"
)

const (
	helperAuthorizationInterval = 500 * time.Millisecond
	helperAuthorizationMaxAge   = 4 * time.Second
)

// NativeHelperLocalUI is supplied by a trusted local launcher. Available
// must include standard-terminal opt-in, the matching live local agent,
// and the ability to show the Stop affordance. Begin establishes that
// affordance synchronously, before process creation. The returned callback
// reports the outcome of native Close, not just relay disconnection.
// Available must be concurrency-safe, cheap, and false on local Stop,
// disconnect or withdrawal. Callbacks may not grant OS privilege.
type NativeHelperLocalUI struct {
	Available func() bool
	Begin     func(context.Context) (func(error), error)
}

// A single sampler performs slow native checks. Every data-path check
// consumes only a fresh snapshot; a negative or stale observation latches
// denial permanently for this runtime. No automatic restart on recovery.
type helperAuthorizationGate struct {
	mu     sync.Mutex
	last   time.Time
	denied bool
	maxAge time.Duration
}

func (g *helperAuthorizationGate) observe(now time.Time, allowed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.denied {
		return
	}
	if !allowed || (!g.last.IsZero() && now.Sub(g.last) >= g.maxAge) {
		g.denied = true
		return
	}
	g.last = now
}

func (g *helperAuthorizationGate) allowed(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last.IsZero() || now.Sub(g.last) >= g.maxAge {
		g.denied = true
	}
	return !g.denied
}

func (g *helperAuthorizationGate) deny() {
	g.mu.Lock()
	g.denied = true
	g.mu.Unlock()
}

type helperReportedProcess struct {
	TerminalProcess
	once   sync.Once
	result error
	finish func(error)
}

func (p *helperReportedProcess) Close() error {
	p.once.Do(func() {
		p.result = p.TerminalProcess.Close()
		p.finish(p.result)
	})
	return p.result
}

// Require the local active indicator and Stop path before starting the
// process. A failed start is reported as failure, never successful cleanup.
func helperLocalStarter(ui NativeHelperLocalUI, allowed func() bool, start TerminalStarter) TerminalStarter {
	return func(ctx context.Context, cols, rows uint16) (TerminalProcess, error) {
		if ctx.Err() != nil || !allowed() {
			return nil, ErrDenied
		}
		finish, err := ui.Begin(ctx)
		if err != nil {
			return nil, err
		}
		if finish == nil {
			return nil, ErrDenied
		}
		if ctx.Err() != nil || !allowed() {
			finish(ErrDenied)
			return nil, ErrDenied
		}
		p, err := start(ctx, cols, rows)
		if err != nil || p == nil {
			if err == nil {
				err = errors.New("native helper process unavailable")
			}
			if p != nil {
				err = errors.Join(err, p.Close())
			}
			finish(err)
			return nil, err
		}
		wrapped := &helperReportedProcess{TerminalProcess: p, finish: finish}
		if ctx.Err() != nil || !allowed() {
			return nil, errors.Join(ErrDenied, wrapped.Close())
		}
		return wrapped, nil
	}
}

// RunNativeIsolatedHelper connects the actual OS-specific elevated PTY
// adapter to protected native consent and the isolated TLS runtime.
// It has no public-origin path or executable/service entry point. A
// production launcher must establish the signed installation identity,
// protected UI channel, OS containment and lifecycle before calling it.
func RunNativeIsolatedHelper(parent context.Context, base *http.Client, ui NativeHelperLocalUI) error {
	if parent.Err() != nil || base == nil || ui.Available == nil || ui.Begin == nil || !ui.Available() {
		return ErrDenied
	}
	a, err := openHelperLocalAuthorization()
	if err != nil || !media.IsolatedOrigin(a.state.Origin) {
		return ErrDenied
	}
	return runNativeHelperLifecycle(parent, a.state, base, ui, a.allowed, startNativeHelperPTY)
}

func runNativeHelperLifecycle(parent context.Context, state TerminalHelperState, base *http.Client, ui NativeHelperLocalUI, nativeAllowed func() bool, start TerminalStarter) error {
	if parent.Err() != nil || !state.Valid() || !media.IsolatedOrigin(state.Origin) ||
		base == nil || ui.Available == nil || ui.Begin == nil || nativeAllowed == nil || start == nil ||
		!ui.Available() || !nativeAllowed() {
		return ErrDenied
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	gate := &helperAuthorizationGate{maxAge: helperAuthorizationMaxAge}
	gate.observe(time.Now(), true)
	allowed := func() bool {
		if ctx.Err() != nil || !ui.Available() || !gate.allowed(time.Now()) {
			gate.deny()
			cancel()
			return false
		}
		return true
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(helperAuthorizationInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !allowed() {
					return
				}
				ok := nativeAllowed()
				gate.observe(time.Now(), ok)
				if !allowed() {
					return
				}
			}
		}
	}()
	err := RunIsolatedTerminalHelper(ctx, state, base, allowed, helperLocalStarter(ui, allowed, start), nil)
	cancel()
	// Native shell cleanup has already completed before the transport
	// returns. Joining the sampler may wait for an in-flight OS query.
	<-done
	return err
}
