package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/capture"
	"golang.org/x/sys/windows"
)

const (
	previewTimer = 1
	previewStop  = 201
)

var wtsAPI = windows.NewLazySystemDLL("wtsapi32.dll")

var consoleDisplayGUID = windows.GUID{Data1: 0x6fe69556, Data2: 0x704a, Data3: 0x47a0, Data4: [8]byte{0x8f, 0x24, 0xc2, 0x8d, 0x93, 0x6f, 0xda, 0x47}}

type previewStats struct {
	count, bytes  int
	width, height int
	encode        time.Duration
}

type localPreview struct {
	owner           *nativeUI
	remote          func(context.Context, func() bool) error
	hwnd, button    uintptr
	registered      bool
	powerRegistered bool
	power           uintptr
	displayPower    uintptr
	stopping        bool
	cancel          context.CancelFunc
	done            chan struct{}
	mu              sync.Mutex
	frame           raster
	stats           previewStats
	err             error
	lastAt          time.Time
	lastCount       int
	fps             float64
	lastCPU         uint64
	cpuValid        bool
	cpu             string
	ws              string
}

// The terminal may use the logged-in active physical console even while
// its input desktop is locked. Desktop capture keeps its stricter gate.
func localConsoleSession() bool {
	var session uint32
	ok, _, _ := kernel32.NewProc("ProcessIdToSessionId").Call(uintptr(windows.GetCurrentProcessId()), uintptr(unsafe.Pointer(&session)))
	active, _, _ := kernel32.NewProc("WTSGetActiveConsoleSessionId").Call()
	return ok != 0 && session != 0 && active == uintptr(session)
}

// Only the active physical console and its ordinary input desktop are allowed.
// Never switch desktops or request access beyond the read-only name query.
func localDesktop() bool {
	if !localConsoleSession() {
		return false
	}
	desktop, _, _ := user32.NewProc("OpenInputDesktop").Call(0, 0, 0x0001)
	if desktop == 0 {
		return false
	}
	defer user32.NewProc("CloseDesktop").Call(desktop)
	var name [64]uint16
	var needed uint32
	ok, _, _ := user32.NewProc("GetUserObjectInformationW").Call(desktop, 2, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), uintptr(unsafe.Pointer(&needed)))
	return ok != 0 && needed > 0 && needed <= uint32(unsafe.Sizeof(name)) && strings.EqualFold(windows.UTF16ToString(name[:]), "Default")
}

func previewDecode(out capture.EncodedFrame) (image.Image, error) {
	if out.Width < 1 || out.Width > 1280 || out.Height < 1 || out.Height > 720 || len(out.JPEG) == 0 || len(out.JPEG) > 1<<20 {
		return nil, errors.New("invalid preview frame")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out.JPEG))
	if err != nil || cfg.Width != out.Width || cfg.Height != out.Height {
		return nil, errors.New("invalid preview JPEG dimensions")
	}
	img, err := jpeg.Decode(bytes.NewReader(out.JPEG))
	if err != nil {
		return nil, err
	}
	if img.Bounds() != image.Rect(0, 0, out.Width, out.Height) {
		clearDecoded(img)
		return nil, errors.New("decoded preview geometry mismatch")
	}
	return img, nil
}

// Clear the accessible decoder planes; internal library/OS copies are not
// guaranteed to be zeroized.
func clearDecoded(img image.Image) {
	switch m := img.(type) {
	case *image.YCbCr:
		clear(m.Y)
		clear(m.Cb)
		clear(m.Cr)
	case *image.Gray:
		clear(m.Pix)
	case *image.RGBA:
		clear(m.Pix)
	}
}

func (p *localPreview) accept(ctx context.Context, out capture.EncodedFrame, elapsed time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	img, err := previewDecode(out)
	if err != nil {
		return err
	}
	defer clearDecoded(img)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	n := out.Width * out.Height
	if cap(p.frame.pixels) < n {
		clear(p.frame.pixels)
		p.frame.pixels = make([]uint32, n)
	}
	p.frame.pixels = p.frame.pixels[:n]
	p.frame.width, p.frame.height = out.Width, out.Height
	for y := 0; y < out.Height; y++ {
		if err := ctx.Err(); err != nil {
			clear(p.frame.pixels)
			return err
		}
		for x := 0; x < out.Width; x++ {
			if yuv, ok := img.(*image.YCbCr); ok {
				c := yuv.YCbCrAt(x, y)
				r, g, b := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
				p.frame.pixels[y*out.Width+x] = uint32(r)<<16 | uint32(g)<<8 | uint32(b)
			} else {
				r, g, b, _ := img.At(x, y).RGBA()
				p.frame.pixels[y*out.Width+x] = (r>>8)<<16 | (g>>8)<<8 | b>>8
			}
		}
	}
	if err := ctx.Err(); err != nil {
		clear(p.frame.pixels)
		return err
	}
	p.stats.count++
	p.stats.bytes, p.stats.width, p.stats.height, p.stats.encode = len(out.JPEG), out.Width, out.Height, elapsed
	return nil
}

func (p *localPreview) clearFrame() {
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(p.frame.pixels[:cap(p.frame.pixels)])
	p.frame = raster{}
}

func (p *localPreview) run(ctx context.Context) {
	defer close(p.done)
	defer p.clearFrame()
	if !localDesktop() {
		p.mu.Lock()
		p.err = errors.New("local interactive desktop unavailable")
		p.mu.Unlock()
		return
	}
	if p.remote != nil {
		err := p.remote(ctx, func() bool {
			return ctx.Err() == nil && localDesktop()
		})
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		return
	}
	var encoder capture.Encoder
	err := capture.RunPrimary(ctx, func(frame capture.Frame) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !localDesktop() {
			return errors.New("local interactive desktop unavailable")
		}
		start := time.Now()
		return encoder.Encode(frame, func(out capture.EncodedFrame) error {
			return p.accept(ctx, out, time.Since(start))
		})
	})
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
}

func previewFit(w, h, maxW, maxH int) (int, int) {
	if w <= 0 || h <= 0 || maxW <= 0 || maxH <= 0 {
		return 0, 0
	}
	if w*maxH >= h*maxW {
		return maxW, max(1, h*maxW/w)
	}
	return max(1, w*maxH/h), maxH
}

type previewMemory struct {
	Size, Faults                                                     uint32
	PeakWS, WS                                                       uintptr
	PeakPaged, Paged, PeakNonpaged, Nonpaged, Pagefile, PeakPagefile uintptr
}

func processSample() (uint64, uintptr, bool, bool) {
	var creation, exit, kernel, user windows.Filetime
	ok, _, _ := kernel32.NewProc("GetProcessTimes").Call(^uintptr(0), uintptr(unsafe.Pointer(&creation)), uintptr(unsafe.Pointer(&exit)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	m := previewMemory{Size: uint32(unsafe.Sizeof(previewMemory{}))}
	proc := kernel32.NewProc("K32GetProcessMemoryInfo")
	var memOK uintptr
	if proc.Find() == nil {
		memOK, _, _ = proc.Call(^uintptr(0), uintptr(unsafe.Pointer(&m)), uintptr(m.Size))
	}
	return ticks(kernel) + ticks(user), m.WS, ok != 0, memOK != 0
}

func processCPU(previous, current uint64, elapsed time.Duration, cpus int) (float64, bool) {
	if current < previous || elapsed <= 0 || cpus < 1 {
		return 0, false
	}
	return float64(current-previous) * 10000 / float64(elapsed) / float64(cpus), true
}

func (p *localPreview) sample() {
	now := time.Now()
	elapsed := now.Sub(p.lastAt)
	if elapsed < time.Second {
		return
	}
	p.mu.Lock()
	count := p.stats.count
	p.mu.Unlock()
	p.fps = float64(count-p.lastCount) / elapsed.Seconds()
	cpu, ws, ok, memOK := processSample()
	p.cpu = "N/A"
	if ok && p.cpuValid {
		if value, valid := processCPU(p.lastCPU, cpu, elapsed, runtime.NumCPU()); valid {
			p.cpu = fmt.Sprintf("%.1f%%", value)
		}
	}
	p.lastCPU, p.cpuValid = cpu, ok
	if memOK {
		p.ws = fmt.Sprintf("%.1f MiB", float64(ws)/(1<<20))
	} else {
		p.ws = "N/A"
	}
	p.lastAt, p.lastCount = now, count
}

func (p *localPreview) paint() {
	var ps paintStruct
	dc, _, _ := user32.NewProc("BeginPaint").Call(p.hwnd, uintptr(unsafe.Pointer(&ps)))
	if dc == 0 {
		return
	}
	defer user32.NewProc("EndPaint").Call(p.hwnd, uintptr(unsafe.Pointer(&ps)))
	var r uiRect
	user32.NewProc("GetClientRect").Call(p.hwnd, uintptr(unsafe.Pointer(&r)))
	u := p.owner
	user32.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&r)), u.appearance.bgBrush)
	s := func(n int) int32 { return int32(n * u.dpi / 96) }
	if p.remote != nil {
		drawLabel(dc, u.appearance.headingFont, "REMOTE VIEW SESSION - STOP TO END", uiRect{s(12), s(8), r.Right - s(12), s(38)}, u.appearance.colors.danger, 0x25)
		drawLabel(dc, u.appearance.bodyFont, "Primary display may be shared with the authorized operator. View only. Close, minimize or Stop ends the session.", uiRect{s(12), s(48), r.Right - s(12), r.Bottom - s(76)}, u.appearance.colors.text, 0x15)
		return
	}
	drawLabel(dc, u.appearance.headingFont, "CAPTURE ACTIVE - LOCAL ONLY", uiRect{s(12), s(8), r.Right - s(12), s(38)}, u.appearance.colors.danger, 0x25)
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.frame
	if !p.stopping && len(f.pixels) > 0 {
		w, h := previewFit(f.width, f.height, int(r.Right-s(24)), int(r.Bottom-s(118)))
		if w > 0 && h > 0 {
			x := (int(r.Right) - w) / 2
			y := int(s(42)) + (int(r.Bottom-s(118))-h)/2
			info := bitmapHeader{Size: 40, Width: int32(f.width), Height: -int32(f.height), Planes: 1, Bits: 32}
			gdi32.NewProc("StretchDIBits").Call(dc, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, uintptr(f.width), uintptr(f.height), uintptr(unsafe.Pointer(&f.pixels[0])), uintptr(unsafe.Pointer(&info)), 0, 0x00cc0020)
			runtime.KeepAlive(f.pixels)
		}
	} else {
		drawLabel(dc, u.appearance.bodyFont, "Waiting for a desktop frame...", uiRect{s(12), s(42), r.Right - s(12), r.Bottom - s(76)}, u.appearance.colors.text, 0x25)
	}
	st := p.stats
	label := fmt.Sprintf("%dx%d | %.1f FPS | %.1f KiB JPEG | %.1f ms encode", st.width, st.height, p.fps, float64(st.bytes)/1024, float64(st.encode)/float64(time.Millisecond))
	drawLabel(dc, u.appearance.smallFont, label, uiRect{s(12), r.Bottom - s(69), r.Right - s(12), r.Bottom - s(44)}, u.appearance.colors.text, 0x24)
	drawLabel(dc, u.appearance.smallFont, "Agent CPU: "+p.cpu+" | Working set: "+p.ws, uiRect{s(12), r.Bottom - s(40), r.Right - s(112), r.Bottom - s(12)}, u.appearance.colors.muted, 0x24)
}

func (p *localPreview) destroy() {
	if p.hwnd == 0 {
		return
	}
	user32.NewProc("KillTimer").Call(p.hwnd, previewTimer)
	if p.displayPower != 0 {
		user32.NewProc("UnregisterPowerSettingNotification").Call(p.displayPower)
	}
	if p.powerRegistered {
		user32.NewProc("UnregisterSuspendResumeNotification").Call(p.power)
	}
	if p.registered {
		wtsAPI.NewProc("WTSUnRegisterSessionNotification").Call(p.hwnd)
	}
	user32.NewProc("DestroyWindow").Call(p.hwnd)
	p.hwnd = 0
	user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(wide("AllMyRemoteLocalPreview"))), p.owner.instance)
}

func (u *nativeUI) stopPreview() {
	p := u.preview
	if p == nil || p.stopping {
		return
	}
	p.stopping = true
	p.cancel()
	user32.NewProc("ShowWindow").Call(p.hwnd, 0)
	p.clearFrame()
}

func (u *nativeUI) finishPreview(p *localPreview) {
	p.cancel()
	p.stopping = true
	p.destroy()
	u.preview = nil
	u.refresh()
	if p.remote != nil && u.tray {
		u.notify(1, u.appearance.statusText)
	}
	if u.exiting {
		u.quit()
		return
	}
	p.mu.Lock()
	err := p.err
	p.mu.Unlock()
	if p.remote != nil && u.busy && u.cancel != nil {
		if err != nil && !errors.Is(err, context.Canceled) {
			u.report("Connected; remote view ended.")
		} else {
			u.report("Connected; presence active.")
		}
	} else if p.remote == nil && err != nil && !errors.Is(err, context.Canceled) {
		alert(u.hwnd, "Local preview ended: "+err.Error(), false)
	}
}

func (u *nativeUI) openPreview() {
	if u.preview != nil || u.exiting || u.remotePrompt || u.terminalActive != nil || u.helper.busy() {
		return
	}
	if !alert(u.hwnd, "Capture the primary display for a local preview? The image stays in this process and is never sent or saved. Close, minimize or Stop ends capture.", true) {
		return
	}
	u.openCapture(context.Background(), nil)
}

// openRemotePreview starts an authorized paired-device view without a prompt.
// A red tray status and Stop menu replace the old foreground window.
// Desktop/session safety gates remain.
func (u *nativeUI) openRemotePreview(parent context.Context, run func(context.Context, func() bool) error) {
	if run == nil || parent.Err() != nil || u.preview != nil || u.terminalActive != nil || u.helper.busy() || u.exiting || !localDesktop() || !u.tray || u.remoteIcon == 0 {
		writeRemoteDiagnostic(u.path, "remote_preview_gate_unavailable")
		return
	}
	u.openCapture(parent, run)
}

func (u *nativeUI) openCapture(parent context.Context, remote func(context.Context, func() bool) error) {
	warn := func(message string) {
		if remote != nil {
			u.report(message)
		} else {
			alert(u.hwnd, message, false)
		}
	}
	if parent.Err() != nil || u.preview != nil || u.terminalActive != nil || u.helper.busy() || u.exiting || !localDesktop() {
		warn("Active unlocked local console required.")
		return
	}
	ctx, cancel := context.WithCancel(parent)
	p := &localPreview{owner: u, remote: remote, cancel: cancel, done: make(chan struct{}), cpu: "N/A", ws: "N/A"}
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	wc := windowClass{Proc: previewCallback, Instance: u.instance, Icon: u.icon, Cursor: cursor, Background: 6, ClassName: wide("AllMyRemoteLocalPreview")}
	wc.Size = uint32(unsafe.Sizeof(wc))
	atom, _, _ := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		cancel()
		warn("Cannot create local preview class.")
		return
	}
	var work uiRect
	workOK, _, _ := user32.NewProc("SystemParametersInfoW").Call(0x30, 0, uintptr(unsafe.Pointer(&work)), 0)
	if remote == nil && (workOK == 0 || work.Right-work.Left < int32(360*u.dpi/96) || work.Bottom-work.Top < int32(240*u.dpi/96)) {
		cancel()
		user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(wc.ClassName)), u.instance)
		warn("Local preview needs a visible desktop work area.")
		return
	}
	w, h := min(780*u.dpi/96, int(work.Right-work.Left)), min(530*u.dpi/96, int(work.Bottom-work.Top))
	x, y := int(work.Left)+(int(work.Right-work.Left)-w)/2, int(work.Top)+(int(work.Bottom-work.Top)-h)/2
	if remote != nil {
		// Hidden ordinary window receives session/display/power events.
		w, h, x, y = 1, 1, 0, 0
	}
	title := "AllMy Remote | Local Preview"
	if remote != nil {
		title = "AllMy Remote | Remote View Session"
	}
	p.hwnd, _, _ = user32.NewProc("CreateWindowExW").Call(8, uintptr(unsafe.Pointer(wc.ClassName)), uintptr(unsafe.Pointer(wide(title))), 0x00ca0000, uintptr(x), uintptr(y), uintptr(w), uintptr(h), u.hwnd, 0, u.instance, 0)
	if p.hwnd == 0 {
		cancel()
		user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(wc.ClassName)), u.instance)
		warn("Cannot create local preview window.")
		return
	}
	fail := func() {
		cancel()
		p.destroy()
		warn("Local preview could not establish required window and safety notifications.")
	}
	if remote == nil {
		p.button, _, _ = user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(wide("BUTTON"))), uintptr(unsafe.Pointer(wide("Stop"))), 0x50010000, 0, 0, 0, 0, p.hwnd, previewStop, u.instance, 0)
		if p.button == 0 {
			fail()
			return
		}
	}
	ok, _, _ := wtsAPI.NewProc("WTSRegisterSessionNotification").Call(p.hwnd, 0)
	p.registered = ok != 0
	reg := user32.NewProc("RegisterSuspendResumeNotification")
	if reg.Find() == nil {
		p.power, _, _ = reg.Call(p.hwnd, 0)
	}
	p.powerRegistered = p.power != 0
	if remote != nil {
		u.displayState.Store(0) // unknown until the OS reports a value
		p.displayPower, _, _ = user32.NewProc("RegisterPowerSettingNotification").Call(p.hwnd, uintptr(unsafe.Pointer(&consoleDisplayGUID)), 0)
	}
	if !p.registered || !p.powerRegistered || !localDesktop() {
		fail()
		return
	}
	timer, _, _ := user32.NewProc("SetTimer").Call(p.hwnd, previewTimer, 100, 0)
	if timer == 0 {
		fail()
		return
	}
	u.preview = p
	visible := uintptr(0)
	if remote != nil {
		if u.notify(1, "Remote view active") {
			visible = 1
		}
	} else {
		p.layout()
		show(p.hwnd, true)
		user32.NewProc("UpdateWindow").Call(p.hwnd)
		visible, _, _ = user32.NewProc("IsWindowVisible").Call(p.hwnd)
	}
	if visible == 0 || p.stopping || ctx.Err() != nil || !localDesktop() {
		close(p.done)
		u.finishPreview(p)
		return
	}
	if remote == nil {
		p.lastAt = time.Now()
		p.lastCPU, _, p.cpuValid, _ = processSample()
	} else {
		u.report("Connected; remote view active.")
	}
	u.refresh()
	go p.run(ctx)
}

func (p *localPreview) layout() {
	var r uiRect
	user32.NewProc("GetClientRect").Call(p.hwnd, uintptr(unsafe.Pointer(&r)))
	s := func(n int) int32 { return int32(n * p.owner.dpi / 96) }
	user32.NewProc("MoveWindow").Call(p.button, uintptr(max(0, r.Right-s(100))), uintptr(max(0, r.Bottom-s(42))), uintptr(s(88)), uintptr(s(30)), 1)
	user32.NewProc("SendMessageW").Call(p.button, 0x0030, p.owner.appearance.buttonFont, 1)
}

var previewCallback = windows.NewCallback(previewProc)

func previewProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	u := currentUI
	if u != nil && u.preview != nil && u.preview.hwnd == hwnd {
		p := u.preview
		switch msg {
		case 0x000f:
			p.paint()
			return 0
		case 0x0014:
			return 1
		case 0x0111:
			if wparam&0xffff == previewStop {
				u.stopPreview()
			}
			return 0
		case 0x0010:
			u.stopPreview()
			return 0
		case 0x0112:
			if wparam&0xfff0 == 0xf020 {
				u.stopPreview()
				return 0
			}
		case 0x0005:
			if p.remote == nil {
				if wparam == 1 {
					u.stopPreview()
				} else {
					p.layout()
				}
			}
			return 0
		case 0x0018:
			if wparam == 0 && p.remote == nil {
				u.stopPreview()
			}
		case 0x0011, 0x0016: // query/end session
			u.stopPreview()
			return 1
		case 0x02b1: // session change
			u.stopPreview()
			return 0
		case 0x007e: // display change
			if p.remote == nil {
				u.stopPreview()
			} else {
				u.displayEpoch.Add(1)
			}
			return 0
		case 0x0218: // WM_POWERBROADCAST
			if p.remote != nil && wparam == 0x8013 && lparam != 0 {
				// POWERBROADCAST_SETTING: GUID, DWORD length, DWORD state.
				setting := (*struct {
					GUID   windows.GUID
					Length uint32
					State  uint32
				})(unsafe.Pointer(lparam))
				if setting.GUID == consoleDisplayGUID && setting.Length == 4 && setting.State <= 2 {
					u.displayState.Store(setting.State + 1)
				}
			}
			if wparam == 0 || wparam == 4 || wparam == 7 || wparam == 18 {
				u.stopPreview()
			}
			return 1
		case 0x0113:
			if wparam == previewTimer {
				select {
				case <-p.done:
					u.finishPreview(p)
				default:
					if !p.stopping {
						visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd)
						iconic, _, _ := user32.NewProc("IsIconic").Call(hwnd)
						if !localDesktop() || (p.remote == nil && (visible == 0 || iconic != 0)) || (p.remote != nil && !u.tray) {
							u.stopPreview()
						} else if p.remote == nil {
							p.sample()
							user32.NewProc("InvalidateRect").Call(hwnd, 0, 0)
						}
					}
				}
			}
			return 0
		}
	}
	r, _, _ := user32.NewProc("DefWindowProcW").Call(hwnd, uintptr(msg), wparam, lparam)
	return r
}
