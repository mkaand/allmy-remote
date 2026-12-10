//go:build windows && amd64

package capture

import (
	"context"
	"errors"
)

type primaryRunner func(context.Context, func() bool, func() uint64, func(Frame) error, func(string)) error

// The fallback is restricted to a display-off DXGI initialization failure,
// before any frame is delivered. A consumer error, protected content signal,
// topology change or invalid session must never trigger another backend.
func eligibleGDI(err error) bool {
	var native *dxgiError
	return errors.As(err, &native) && native.op == "DuplicateOutput" && native.code == 0x80070005
}

func runResilientPrimary(ctx context.Context, allowed func() bool, epoch func() uint64, displayOff func() bool, consume func(Frame) error, report func(string), primary, fallback primaryRunner) error {
	if ctx == nil || allowed == nil || epoch == nil || displayOff == nil || consume == nil || report == nil {
		return ErrUnsupported
	}
	if ctx.Err() != nil || !allowed() {
		return context.Canceled
	}
	before := epoch()
	delivered := false
	err := primary(ctx, allowed, epoch, func(frame Frame) error {
		delivered = true
		return consume(frame)
	}, report)
	if delivered || !eligibleGDI(err) {
		return err
	}
	if ctx.Err() != nil || !allowed() {
		return context.Canceled
	}
	if epoch() != before || !displayOff() {
		return err
	}
	report("capture_backend=gdi_fallback")
	return fallback(ctx, allowed, epoch, consume, report)
}

// RunResilientPrimary is remote-only. DXGI remains the default; use ordinary
// GDI screen capture only in the documented display-off initialization case.
func RunResilientPrimary(ctx context.Context, allowed func() bool, epoch func() uint64, displayOff func() bool, consume func(Frame) error, report func(string)) error {
	return runResilientPrimary(ctx, allowed, epoch, displayOff, consume, report, RunRecoveringPrimary, runGDIPrimary)
}
