//go:build linux || windows

package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestHelperAuthorizationGateLatchesDenial(t *testing.T) {
	now := time.Now()
	gate := &helperAuthorizationGate{maxAge: 4 * time.Second}
	gate.observe(now, true)
	if !gate.allowed(now.Add(time.Second)) {
		t.Fatal("fresh consent rejected")
	}
	gate.observe(now.Add(2*time.Second), true)
	if !gate.allowed(now.Add(5 * time.Second)) {
		t.Fatal("renewed consent rejected")
	}
	if gate.allowed(now.Add(6 * time.Second)) {
		t.Fatal("stale consent accepted")
	}
	gate.observe(now.Add(7*time.Second), true)
	if gate.allowed(now.Add(7 * time.Second)) {
		t.Fatal("expired consent revived")
	}
	gate = &helperAuthorizationGate{maxAge: 4 * time.Second}
	gate.observe(now, true)
	gate.observe(now.Add(time.Second), false)
	gate.observe(now.Add(2*time.Second), true)
	if gate.allowed(now.Add(2 * time.Second)) {
		t.Fatal("withdrawn consent revived")
	}
	gate = &helperAuthorizationGate{maxAge: 4 * time.Second}
	gate.observe(now, true)
	gate.observe(now.Add(5*time.Second), true)
	if gate.allowed(now.Add(5 * time.Second)) {
		t.Fatal("overdue sample revived consent")
	}
}

type helperLifecycleFixture struct {
	closed int
	err    error
}

func (p *helperLifecycleFixture) Read([]byte) (int, error) { return 0, io.EOF }
func (p *helperLifecycleFixture) Write(b []byte) (int, error) {
	return len(b), nil
}
func (p *helperLifecycleFixture) Resize(uint16, uint16) error { return nil }
func (p *helperLifecycleFixture) Wait() (int, error)          { return 0, nil }
func (p *helperLifecycleFixture) Close() error {
	p.closed++
	return p.err
}

func TestNativeHelperIndicatorAndCleanupBoundary(t *testing.T) {
	available := true
	indicated := false
	finished := 0
	var reported error
	proc := &helperLifecycleFixture{}
	ui := NativeHelperLocalUI{
		Available: func() bool { return available },
		Begin: func(context.Context) (func(error), error) {
			indicated = true
			return func(err error) {
				finished++
				reported = err
			}, nil
		},
	}
	start := func(context.Context, uint16, uint16) (TerminalProcess, error) {
		if !indicated {
			t.Fatal("process started before local indicator")
		}
		return proc, nil
	}
	wrapped := helperLocalStarter(ui, ui.Available, start)
	p, err := wrapped(context.Background(), 80, 24)
	if err != nil || p == nil || finished != 0 {
		t.Fatal("valid local start failed")
	}
	if err := p.Close(); err != nil || proc.closed != 1 || finished != 1 || reported != nil {
		t.Fatal("cleanup result not reported")
	}
	_ = p.Close()
	if proc.closed != 1 || finished != 1 {
		t.Fatal("cleanup reported twice")
	}
	proc = &helperLifecycleFixture{err: errors.New("cleanup failed")}
	p, err = wrapped(context.Background(), 80, 24)
	if err != nil || p == nil {
		t.Fatal("second fixture start failed")
	}
	if err := p.Close(); err == nil || reported == nil || proc.closed != 1 || finished != 2 {
		t.Fatal("cleanup failure hidden")
	}
	available = false
	if _, err := wrapped(context.Background(), 80, 24); err == nil || finished != 2 {
		t.Fatal("local permission denial ignored")
	}
	available = true
	ui.Begin = func(context.Context) (func(error), error) {
		available = false
		return func(err error) {
			finished++
			reported = err
		}, nil
	}
	wrapped = helperLocalStarter(ui, ui.Available, func(context.Context, uint16, uint16) (TerminalProcess, error) {
		t.Fatal("permission withdrawal launched process")
		return nil, nil
	})
	if _, err := wrapped(context.Background(), 80, 24); err == nil || reported == nil || finished != 3 {
		t.Fatal("permission withdrawal not reported")
	}
}

func TestNativeHelperLifecycleFailsClosed(t *testing.T) {
	state := TerminalHelperState{Origin: "https://example.invalid", Device: testToken(16), Credential: "th1." + testToken(32)}
	ui := NativeHelperLocalUI{
		Available: func() bool { return true },
		Begin: func(context.Context) (func(error), error) {
			t.Fatal("denied runtime activated local session")
			return nil, nil
		},
	}
	start := func(context.Context, uint16, uint16) (TerminalProcess, error) {
		t.Fatal("denied runtime launched native process")
		return nil, nil
	}
	if err := runNativeHelperLifecycle(context.Background(), state, http.DefaultClient, ui, func() bool { return true }, start); err == nil {
		t.Fatal("public origin accepted")
	}
	state.Origin = "https://127.0.0.1:12345"
	if err := runNativeHelperLifecycle(context.Background(), state, http.DefaultClient, ui, func() bool { return false }, start); err == nil {
		t.Fatal("native authorization denial ignored")
	}
	ui.Begin = nil
	if err := runNativeHelperLifecycle(context.Background(), state, http.DefaultClient, ui, func() bool { return true }, start); err == nil {
		t.Fatal("missing local indicator hook accepted")
	}
}
