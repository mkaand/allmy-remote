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
	"time"
	"unsafe"
)

// PortalAvailable checks the native portal and active local graphical login
// without creating a capture session or requesting permission.
func PortalAvailable(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := C.am_portal_new()
	if p == nil {
		return false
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
	return C.am_portal_probe(p) != 0 && ctx.Err() == nil
}

// RunPortal consumes one monitor explicitly selected through the desktop
// portal. Call only after local consent and authenticated viewer proof.
// The caller must additionally cancel on loss of its visible Stop control.
// It never falls back to an unrestricted PipeWire connection or X11 capture.
func RunPortal(ctx context.Context, consume func(Frame) error) error {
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
	if C.am_portal_open(p) == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New("screen sharing denied or unavailable")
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
			return errors.New("screen sharing ended or desktop unavailable")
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
			return errors.New("screen sharing produced no frames")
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
