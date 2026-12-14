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
	return portalProbe(ctx, false)
}

// PortalCapability reports protocol support independently of temporary lock
// state. It is not permission to capture or to wake a display.
func PortalCapability(ctx context.Context) error {
	return portalProbe(ctx, true)
}

func portalProbe(ctx context.Context, capabilityOnly bool) error {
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
	var supported C.int
	if capabilityOnly {
		supported = C.am_portal_capability(p)
	} else {
		supported = C.am_portal_probe(p)
	}
	if supported == 0 {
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
	return runPortal(ctx, nil, nil, consume)
}

// PortalStageError contains a fixed native failure stage, never backend text.
type PortalStageError struct{ Stage string }

func (e *PortalStageError) Error() string { return "screen sharing failed: " + e.Stage }

// RunPortalPersistent requests OS-authorized persistent monitor selection.
// Take is called only after native preparation and only on supporting portals.
// A false persistence flag allows the caller's existing nonpersistent path.
// Save receives only a portal-issued replacement or a token proven not sent.
func RunPortalPersistent(ctx context.Context, take func(context.Context) (string, bool, error), save func(context.Context, string) error, consume func(Frame) error) error {
	if take == nil || save == nil {
		return errors.New("invalid portal restore state")
	}
	return runPortal(ctx, take, save, consume)
}

type portalStartResult struct {
	replacement string
	dispatched  bool
}

func validPortalRestore(token string) bool {
	return len(token) <= 4096 && utf8.ValidString(token) && !strings.ContainsRune(token, 0)
}

// Credential operations have a short independent deadline so a viewer
// disconnect does not lose an acknowledged take or a received replacement.
// This never extends the lifetime of screen capture itself.
func portalStorageContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
}

func portalSetup(ctx context.Context, take func(context.Context) (string, bool, error), save func(context.Context, string) error,
	prepare func() (bool, error), start func(string, bool) (portalStartResult, error), connect func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	supported, err := prepare()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var restore string
	var persist bool
	if supported && take != nil {
		storageCtx, cancel := portalStorageContext(ctx)
		restore, persist, err = take(storageCtx)
		cancel()
		if err != nil {
			return err
		}
		if !validPortalRestore(restore) || (!persist && restore != "") {
			return errors.New("invalid portal restore state")
		}
	}

	var result portalStartResult
	if err = ctx.Err(); err == nil {
		result, err = start(restore, persist)
	}
	// Never return a token to storage after a D-Bus dispatch attempt:
	// the portal may already have consumed it, even if no reply arrived.
	next := result.replacement
	if next == "" && !result.dispatched {
		next = restore
	}
	if next != "" {
		if !persist || !validPortalRestore(next) {
			return errors.New("invalid portal restore state")
		}
		storageCtx, cancel := portalStorageContext(ctx)
		saveErr := save(storageCtx, next)
		cancel()
		if saveErr != nil {
			return &PortalStageError{Stage: "protected screen permission save failed"}
		}
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return connect()
}

func runPortal(ctx context.Context, take func(context.Context) (string, bool, error), save func(context.Context, string) error, consume func(Frame) error) error {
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
	stageError := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.diagnostic != nil {
			return &PortalStageError{Stage: C.GoString(p.diagnostic)}
		}
		return &PortalStageError{Stage: "portal unavailable"}
	}
	err := portalSetup(ctx, take, save, func() (bool, error) {
		if C.am_portal_prepare(p) == 0 {
			return false, stageError()
		}
		return p.portal_version >= 4, nil
	}, func(restore string, persist bool) (portalStartResult, error) {
		raw := C.CString(restore)
		defer C.free(unsafe.Pointer(raw))
		var mode C.int
		if persist {
			mode = 1
		}
		started := C.am_portal_start(p, raw, mode)
		result := portalStartResult{dispatched: p.select_dispatched != 0}
		if p.restore_token != nil {
			result.replacement = C.GoString(p.restore_token)
		}
		if started == 0 {
			return result, stageError()
		}
		return result, nil
	}, func() error {
		if C.am_portal_connect(p) == 0 {
			return stageError()
		}
		return nil
	})
	if err != nil {
		return err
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

func nativeLoginPermitted(classification int, allowLocked bool) bool {
	var allow C.gboolean
	if allowLocked {
		allow = 1
	}
	return C.am_login_permitted(C.int(classification), allow) != 0
}

func nativeGNOMEGate(shell, active int) int {
	return int(C.am_gnome_gate(C.int(shell), C.int(active)))
}

func nativePortalBackendLost(name, oldOwner, newOwner string) bool {
	n, o, v := C.CString(name), C.CString(oldOwner), C.CString(newOwner)
	defer C.free(unsafe.Pointer(n))
	defer C.free(unsafe.Pointer(o))
	defer C.free(unsafe.Pointer(v))
	return C.am_backend_lost(n, o, v) != 0
}

// WatchLocalLogin pins the eligible active local graphical login using logind
// only. The approved terminal policy permits lock, but not login loss or
// an inactive/remote login. It never opens ScreenCast or requests permission.
func WatchLocalLogin(ctx context.Context, initial chan<- bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := C.am_portal_new()
	if p == nil {
		initial <- false
		return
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
	ok := ctx.Err() == nil && C.am_open_terminal_login(p) != 0
	initial <- ok
	if !ok {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if C.am_terminal_login_ok(p) == 0 {
				return
			}
		}
	}
}
