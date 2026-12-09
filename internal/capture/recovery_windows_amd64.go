//go:build windows && amd64

package capture

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"
)

var (
	errNoPrimaryOutput = errors.New("no attached primary DXGI output")
	errTopologyChanged = errors.New("display topology changed")
	errFirstFrame      = errors.New("DXGI first frame timeout")
)

func recoverableDXGI(err error) bool {
	if errors.Is(err, ErrProtected) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, errNoPrimaryOutput) || errors.Is(err, errTopologyChanged) || errors.Is(err, errFirstFrame) {
		return true
	}
	var native *dxgiError
	if !errors.As(err, &native) {
		return false
	}
	if native.code == 0x80070005 {
		return native.op == "DuplicateOutput" // only retry native initialization; desktop gate still applies
	}
	switch native.code {
	case 0x887a0026, 0x887a0005, 0x887a0007, 0x887a0022:
		return true // access lost, device removed/reset, temporarily unavailable
	}
	return false
}

func dxgiDiagnostic(err error) string {
	var native *dxgiError
	switch {
	case errors.Is(err, errNoPrimaryOutput):
		return "no_primary_output"
	case errors.Is(err, errTopologyChanged):
		return "topology_changed"
	case errors.Is(err, errFirstFrame):
		return "first_frame_timeout"
	case errors.Is(err, ErrProtected):
		return "protected_content"
	case errors.As(err, &native):
		return native.Error()
	case errors.Is(err, ErrUnsupported):
		return "unsupported_output"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "capture_failed"
	}
}

type recoveryAttempt func(context.Context) (bool, error)

// Only native capture failures may be retried. Consumer errors (including
// transport, authorization and encode errors) must never reopen capture.
func recoverCapture(ctx context.Context, allowed func() bool, attempt recoveryAttempt, report func(string), delay time.Duration) error {
	for n := 1; n <= 4; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !allowed() {
			return context.Canceled
		}
		report(fmt.Sprintf("dxgi_attempt=%d", n))
		native, err := attempt(ctx)
		if err == nil || !native {
			return err
		}
		report(dxgiDiagnostic(err))
		if n == 4 || !recoverableDXGI(err) {
			return err
		}
		if !allowed() {
			return context.Canceled
		}
		if err := pause(ctx, delay); err != nil {
			return err
		}
	}
	return errFirstFrame
}

// RunRecoveringPrimary is the authorized remote-only DXGI path. All COM
// objects are closed before rediscovering the current primary output. No
// recovery crosses lock, suspend, revocation or a consumer failure.
func RunRecoveringPrimary(ctx context.Context, allowed func() bool, epoch func() uint64, consume func(Frame) error, report func(string)) error {
	if ctx == nil || allowed == nil || epoch == nil || consume == nil || report == nil {
		return ErrUnsupported
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	return recoverCapture(ctx, allowed, func(ctx context.Context) (bool, error) {
		before := epoch()
		e, err := openEngine(ctx)
		if err != nil {
			return true, err
		}
		defer e.close()
		report(fmt.Sprintf("dxgi_output=%dx%d", e.width, e.height))
		deadline := time.Now().Add(5 * time.Second)
		first := true
		for {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if !allowed() {
				return false, context.Canceled
			}
			if epoch() != before {
				return true, errTopologyChanged
			}
			start := time.Now()
			frame, available, err := e.next(ctx)
			if err != nil {
				return true, err
			}
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if !allowed() {
				return false, context.Canceled
			}
			if epoch() != before {
				return true, errTopologyChanged
			}
			if available {
				err = consume(frame)
				clear(e.pixels)
				if err != nil {
					return false, err
				}
				if first {
					report("dxgi_first_frame")
					first = false
				}
			} else if first && !time.Now().Before(deadline) {
				return true, errFirstFrame
			}
			if remaining := framePeriod - time.Since(start); remaining > 0 {
				if err := pause(ctx, remaining); err != nil {
					return false, err
				}
			}
		}
	}, report, 1500*time.Millisecond)
}
