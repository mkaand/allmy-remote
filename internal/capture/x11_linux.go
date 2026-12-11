//go:build linux && cgo && linuxdesktop

package capture

/*
#cgo pkg-config: gio-unix-2.0 libpipewire-0.3 xcb xcb-randr
#include "x11_linux.h"
*/
import "C"

import (
	"context"
	"runtime"
	"time"
	"unsafe"
)

// The caller must hold explicit local enrollment-bound X11 consent and
// an active visible Stop control. This never captures Xwayland or substitutes
// for denied Wayland portal permission.
func RunX11Primary(ctx context.Context, consume func(Frame) error) error {
	if ctx == nil || consume == nil || ctx.Err() != nil {
		return ErrUnsupported
	}
	return withX11(ctx, func(x *C.am_x11) error {
		w, h := int(x.w), int(x.h)
		n, err := frameSize(w, h)
		if err != nil {
			return err
		}
		pixels := make([]byte, n)
		defer clear(pixels)
		for {
			start := time.Now()
			if err := ctx.Err(); err != nil {
				return err
			}
			if C.am_x11_next(x, (*C.uint8_t)(unsafe.Pointer(&pixels[0])), C.size_t(n)) == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
				return x11StageError(x.login, "native X11 capture or session ended")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			err = consume(Frame{Width: w, Height: h, Pixels: pixels})
			clear(pixels)
			if err != nil {
				return err
			}
			if remaining := framePeriod - time.Since(start); remaining > 0 {
				timer := time.NewTimer(remaining)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
	})
}

// X11Available probes only the local session, display format and geometry,
// never reads screen contents or asks permission.
func X11Available(ctx context.Context) bool {
	return withX11(ctx, func(*C.am_x11) error { return nil }) == nil
}

func withX11(ctx context.Context, work func(*C.am_x11) error) error {
	if ctx == nil || ctx.Err() != nil {
		return ErrUnsupported
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := C.am_portal_new()
	if p == nil {
		return ErrUnsupported
	}
	done, cancelled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(cancelled)
		select {
		case <-ctx.Done():
			C.am_portal_cancel(p)
		case <-done:
		}
	}()
	var x *C.am_x11
	defer func() {
		close(done)
		<-cancelled
		if x != nil {
			C.am_x11_free(x)
		} else {
			C.am_portal_free(p)
		}
	}()
	x = C.am_x11_new(p)
	if x == nil || ctx.Err() != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return x11StageError(p, "eligible native X11 display unavailable")
	}
	return work(x)
}

func nativeX11DisplayValid(display string) bool {
	raw := C.CString(display)
	defer C.free(unsafe.Pointer(raw))
	return C.am_x11_display_valid(raw) != 0
}

func nativeX11Bounds(x, y, w, h, rootw, rooth int) bool {
	return C.am_x11_bounds(C.int(x), C.int(y), C.uint(w), C.uint(h), C.uint(rootw), C.uint(rooth)) != 0
}

func nativeX11DisplayMatches(env, reported string, probing, verified bool) bool {
	e, r := C.CString(env), C.CString(reported)
	defer C.free(unsafe.Pointer(e))
	defer C.free(unsafe.Pointer(r))
	var p, v C.gboolean
	if probing {
		p = 1
	}
	if verified {
		v = 1
	}
	return C.am_x11_display_matches(e, r, p, v) != 0
}

func nativeX11PeerMatches(exe, expected, actual string) bool {
	e, p, a := C.CString(exe), C.CString(expected), C.CString(actual)
	defer C.free(unsafe.Pointer(e))
	defer C.free(unsafe.Pointer(p))
	defer C.free(unsafe.Pointer(a))
	return C.am_x11_peer_matches(e, p, a) != 0
}

func x11StageError(p *C.am_portal, fallback string) error {
	if p.diagnostic != nil {
		return &PortalStageError{Stage: C.GoString(p.diagnostic)}
	}
	return &PortalStageError{Stage: fallback}
}

func nativeX11ReplyReason(canceled, connectionError int) string {
	return C.GoString(C.am_x11_reply_reason(C.int(canceled), C.int(connectionError)))
}

func nativeX11FrameReason(depthOK, visualOK, sizeOK int) string {
	return C.GoString(C.am_x11_frame_reason(C.int(depthOK), C.int(visualOK), C.int(sizeOK)))
}
