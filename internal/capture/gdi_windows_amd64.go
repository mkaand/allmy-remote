//go:build windows && amd64

package capture

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdiCaptureUser = windows.NewLazySystemDLL("user32.dll")
	gdiCaptureDLL  = windows.NewLazySystemDLL("gdi32.dll")
)

type gdiMonitorInfo struct {
	Size uint32

	Left, Top, Right, Bottom int32

	WorkL, WorkT, WorkR, WorkB int32

	Flags uint32
}

type gdiBitmapHeader struct {
	Size uint32

	Width, Height int32

	Planes, BitCount uint16

	Compression, SizeImage uint32

	XPixels, YPixels int32

	ColorsUsed, Important uint32
}

type gdiPrimary struct {
	monitor                uintptr
	width, height          int
	screen, memory, bitmap uintptr
	previous               uintptr
	pixels                 []byte
}

func gdiPrimaryGeometry() (uintptr, int, int, error) {
	// POINT{0,0} is passed by value on amd64. The primary monitor owns
	// desktop origin (0,0); do not capture the virtual multi-monitor desktop.
	monitor, _, _ := gdiCaptureUser.NewProc("MonitorFromPoint").Call(0, 0)
	if monitor == 0 {
		return 0, 0, 0, ErrUnsupported
	}
	info := gdiMonitorInfo{Size: uint32(unsafe.Sizeof(gdiMonitorInfo{}))}
	ok, _, _ := gdiCaptureUser.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info)))
	if ok == 0 || info.Flags&1 == 0 || info.Left != 0 || info.Top != 0 {
		return 0, 0, 0, ErrUnsupported
	}
	w, h := int(info.Right), int(info.Bottom)
	if _, err := frameSize(w, h); err != nil {
		return 0, 0, 0, err
	}
	return monitor, w, h, nil
}

func (g *gdiPrimary) close() {
	if g.memory != 0 && g.previous != 0 && g.previous != ^uintptr(0) {
		gdiCaptureDLL.NewProc("SelectObject").Call(g.memory, g.previous)
	}
	if len(g.pixels) != 0 {
		gdiCaptureDLL.NewProc("GdiFlush").Call()
		clear(g.pixels)
		g.pixels = nil
	}
	if g.bitmap != 0 {
		gdiCaptureDLL.NewProc("DeleteObject").Call(g.bitmap)
	}
	if g.memory != 0 {
		gdiCaptureDLL.NewProc("DeleteDC").Call(g.memory)
	}
	if g.screen != 0 {
		gdiCaptureUser.NewProc("ReleaseDC").Call(0, g.screen)
	}
}

func openGDIPrimary() (*gdiPrimary, error) {
	monitor, w, h, err := gdiPrimaryGeometry()
	if err != nil {
		return nil, err
	}
	n, err := frameSize(w, h)
	if err != nil {
		return nil, err
	}
	g := &gdiPrimary{monitor: monitor, width: w, height: h}
	ready := false
	defer func() {
		if !ready {
			g.close()
		}
	}()
	g.screen, _, _ = gdiCaptureUser.NewProc("GetDC").Call(0)
	if g.screen == 0 {
		return nil, errors.New("GDI screen DC unavailable")
	}
	g.memory, _, _ = gdiCaptureDLL.NewProc("CreateCompatibleDC").Call(g.screen)
	if g.memory == 0 {
		return nil, errors.New("GDI memory DC unavailable")
	}
	header := gdiBitmapHeader{
		Size: uint32(unsafe.Sizeof(gdiBitmapHeader{})), Width: int32(w), Height: -int32(h),
		Planes: 1, BitCount: 32,
	}
	var bits *byte
	g.bitmap, _, _ = gdiCaptureDLL.NewProc("CreateDIBSection").Call(g.screen, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if g.bitmap == 0 || bits == nil {
		return nil, errors.New("GDI DIB allocation failed")
	}
	g.pixels = unsafe.Slice(bits, n)
	g.previous, _, _ = gdiCaptureDLL.NewProc("SelectObject").Call(g.memory, g.bitmap)
	if g.previous == 0 || g.previous == ^uintptr(0) {
		return nil, errors.New("GDI DIB selection failed")
	}
	ready = true
	return g, nil
}

// RGB only: DIB alpha is unspecified. An entirely black first capture
// is not accepted as proof of a useful image. This is not a protected-content
// detector or a test for freshness; ordinary OS capture masking remains intact.
func nonBlackGDI(pixels []byte) bool {
	for i := 0; i+3 < len(pixels); i += 4 {
		if pixels[i]|pixels[i+1]|pixels[i+2] != 0 {
			return true
		}
	}
	return false
}

func runGDIPrimary(ctx context.Context, allowed func() bool, epoch func() uint64, consume func(Frame) error, report func(string)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ctx.Err() != nil || !allowed() {
		return context.Canceled
	}
	// Query physical primary geometry with a thread-local per-monitor DPI
	// context; never change global resolution, display or power configuration.
	dpi := gdiCaptureUser.NewProc("SetThreadDpiAwarenessContext")
	if dpi.Find() != nil {
		return ErrUnsupported
	}
	previous, _, _ := dpi.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2 (-4)
	if previous == 0 {
		return ErrUnsupported
	}
	defer dpi.Call(previous)
	before := epoch()
	g, err := openGDIPrimary()
	if err != nil {
		return err
	}
	defer g.close()
	report(fmt.Sprintf("gdi_output=%dx%d", g.width, g.height))
	first := true
	deadline := time.Now().Add(5 * time.Second)
	blt := gdiCaptureDLL.NewProc("BitBlt")
	flush := gdiCaptureDLL.NewProc("GdiFlush")
	for {
		if ctx.Err() != nil || !allowed() {
			return context.Canceled
		}
		monitor, w, h, err := gdiPrimaryGeometry()
		if err != nil || epoch() != before || monitor != g.monitor || w != g.width || h != g.height {
			return errTopologyChanged
		}
		start := time.Now()
		// Ordinary screen DC capture only; no desktop switching, privileged
		// process, driver injection or protected-window capture tricks.
		ok, _, _ := blt.Call(g.memory, 0, 0, uintptr(g.width), uintptr(g.height), g.screen, 0, 0, 0x40cc0020) // SRCCOPY | CAPTUREBLT
		flushed, _, _ := flush.Call()
		if ok == 0 || flushed == 0 {
			return errors.New("GDI BitBlt or flush failed")
		}
		if ctx.Err() != nil || !allowed() {
			return context.Canceled
		}
		monitor, w, h, err = gdiPrimaryGeometry()
		if err != nil || epoch() != before || monitor != g.monitor || w != g.width || h != g.height {
			return errTopologyChanged
		}
		if !first || nonBlackGDI(g.pixels) {
			err = consume(Frame{Width: g.width, Height: g.height, Pixels: g.pixels})
			clear(g.pixels)
			if err != nil {
				return err
			}
			if first {
				report("gdi_first_frame")
				first = false
			}
		} else {
			clear(g.pixels)
			if !time.Now().Before(deadline) {
				return errors.New("GDI non-black first frame timeout")
			}
		}
		if delay := framePeriod - time.Since(start); delay > 0 {
			if err := pause(ctx, delay); err != nil {
				return err
			}
		}
	}
}
