//go:build linux && cgo && linuxdesktop

package capture

/*
#cgo pkg-config: gio-unix-2.0 libpipewire-0.3
#include "portal_linux.h"
*/
import "C"

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"
)

// PortalAvailable checks the native portal and active local graphical login
// without creating a capture session or requesting permission.
func PortalAvailable(ctx context.Context) bool {
	return PortalProbe(ctx) == nil
}

// PortalProbe exposes only fixed local readiness failures.
func PortalProbe(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := C.am_portal_new()
	if p == nil {
		return errors.New("portal capture unavailable")
	}
	defer C.am_portal_free(p)
	done := make(chan struct{})
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		select {
		case <-ctx.Done():
			C.am_portal_cancel(p)
		case <-done:
		}
	}()
	defer func() {
		close(done)
		<-cancelled
	}()
	if C.am_portal_probe(p) == 0 {
		if p.diagnostic != nil {
			return errors.New(C.GoString(p.diagnostic))
		}
		return errors.New("portal capture unavailable")
	}
	return ctx.Err()
}

// RunPortal consumes one monitor explicitly selected through the desktop
// portal. Call only after local consent and authenticated viewer proof.
// The caller must additionally cancel on loss of its visible Stop control.
// It never falls back to an unrestricted PipeWire connection or X11 capture.
func RunPortal(ctx context.Context, consume func(Frame) error) error {
	return runPortal(ctx, "", nil, consume)
}

// PortalStageError contains a fixed native failure stage, never backend text.
type PortalStageError struct{ Stage string }

func (e *PortalStageError) Error() string { return "screen sharing failed: " + e.Stage }

// RunPortalPersistent requests OS-authorized persistent monitor selection.
// The caller consumes the old token and saves only the replacement.
func RunPortalPersistent(ctx context.Context, restore string, save func(string), consume func(Frame) error) error {
	if save == nil || len(restore) > 4096 || !utf8.ValidString(restore) || strings.ContainsRune(restore, 0) {
		return errors.New("invalid portal restore state")
	}
	return runPortal(ctx, restore, save, consume)
}

func runPortal(ctx context.Context, restore string, save func(string), consume func(Frame) error) error {
	if consume == nil || ctx.Err() != nil {
		return errors.New("portal capture unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := C.am_portal_new()
	if p == nil {
		return errors.New("portal capture unavailable")
	}
	defer C.am_portal_free(p)
	done := make(chan struct{})
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		select {
		case <-ctx.Done():
			C.am_portal_cancel(p)
		case <-done:
		}
	}()
	defer func() {
		close(done)
		<-cancelled
	}()
	raw := C.CString(restore)
	defer C.free(unsafe.Pointer(raw))
	var persist C.int
	if save != nil {
		persist = 1
	}
	opened := C.am_portal_open(p, raw, persist)
	// A valid Start can rotate the one-use token even if opening PipeWire
	// subsequently fails. Persist the replacement, never the old token.
	if save != nil && p.restore_token != nil && ctx.Err() == nil {
		save(C.GoString(p.restore_token))
	}
	if opened == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.diagnostic != nil {
			return &PortalStageError{Stage: C.GoString(p.diagnostic)}
		}
		return &PortalStageError{Stage: "portal unavailable"}
	}
	var pixels []byte
	defer func() { clear(pixels) }()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	firstFrame := time.Now().Add(15 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var width, height C.uint32_t
		var data *C.uint8_t
		n := C.am_portal_next(p, &data, &width, &height)
		if n < 0 {
			return &PortalStageError{Stage: "PipeWire or local session ended"}
		}
		if n > 0 {
			size, err := frameSize(int(width), int(height))
			if err != nil || int(n) != size || data == nil {
				return ErrUnsupported
			}
			if len(pixels) != size {
				clear(pixels)
				pixels = make([]byte, size)
			}
			copy(pixels, unsafe.Slice((*byte)(unsafe.Pointer(data)), size))
			if err := ctx.Err(); err != nil {
				return err
			}
			err = consume(Frame{Width: int(width), Height: int(height), Pixels: pixels})
			clear(pixels)
			if err != nil {
				return err
			}
			firstFrame = time.Time{}
		} else if !firstFrame.IsZero() && time.Now().After(firstFrame) {
			return &PortalStageError{Stage: "first frame timeout"}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// nativePortalFrameValid exercises the same native boundary validation used
// before reading any mapped PipeWire buffer.
func nativePortalFrameValid(w, h, stride, offset, size, maxSize int) bool {
	if w < 0 || h < 0 || stride < 0 || offset < 0 || size < 0 || maxSize < 0 ||
		uint64(w) > 0xffffffff || uint64(h) > 0xffffffff ||
		uint64(stride) > 0x7fffffff || uint64(offset) > 0xffffffff ||
		uint64(size) > 0xffffffff || uint64(maxSize) > 0xffffffff {
		return false
	}
	return C.am_frame_valid(C.uint32_t(w), C.uint32_t(h), C.int32_t(stride), C.uint32_t(offset), C.uint32_t(size), C.uint32_t(maxSize)) != 0
}

func nativeLoginClassify(expected, uid uint32, active, locked, remote int, kind string) int {
	raw := C.CString(kind)
	defer C.free(unsafe.Pointer(raw))
	return int(C.am_test_login(C.guint32(expected), C.guint32(uid), C.int(active), C.int(locked), C.int(remote), raw))
}

func nativePortalBackendLost(name, oldOwner, newOwner string) bool {
	n, o, v := C.CString(name), C.CString(oldOwner), C.CString(newOwner)
	defer C.free(unsafe.Pointer(n))
	defer C.free(unsafe.Pointer(o))
	defer C.free(unsafe.Pointer(v))
	return C.am_backend_lost(n, o, v) != 0
}
