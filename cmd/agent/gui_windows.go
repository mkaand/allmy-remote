package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/agent"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var shell32 = windows.NewLazySystemDLL("shell32.dll")
var kernel32 = windows.NewLazySystemDLL("kernel32.dll")
var gdi32 = windows.NewLazySystemDLL("gdi32.dll")

const (
	wmCommand = 0x0111
	wmClose   = 0x0010
	wmDestroy = 0x0002
	wmSystem  = 0x0112
	wmTray    = 0x8001
	wmUpdate  = 0x8002
	wmRemote  = 0x8003
	idPair    = 101
	idConnect = 102
	idStop    = 103
	idUnpair  = 104
	idStartup = 105
	idExit    = 106
	idOpen    = 107
	idTray    = 108
	idLight   = 109
	idAuto    = 110
	idDark    = 111
)

const idStopView = 113
const idAutoUpdate = 114
const idRemoteTerminal = 115
const idStopTerminal = 116
const idWithdrawHelper = 117
const wmTerminal = 0x8005
const wmTerminalDone = 0x8006

type windowClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	SmallIcon                          uintptr
}

type point struct{ X, Y int32 }

type winMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          point
	Private        uint32
}

type trayData struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}

type uiEvent struct {
	message string
	done    bool
}

type nativeUI struct {
	hwnd, instance, icon, font uintptr
	server, grant, status      uintptr
	pair, connect, stop        uintptr
	unpair, startup, exit      uintptr
	path                       string
	state                      agent.State
	hasState, busy, exiting    bool
	tray, startEnabled         bool
	startReadable              bool
	dpi                        int
	taskbar                    uint32
	cancel                     context.CancelFunc
	mu                         sync.Mutex
	event                      uiEvent
	appearance                 appearanceUI
	preview                    *localPreview
	remoteOffer                *remoteUIOffer
	remotePrompt               bool
	remoteIcon                 uintptr
	displayEpoch               atomic.Uint64
	displayState               atomic.Uint32

	autoUpdateButton   uintptr
	autoUpdateEnabled  bool
	updateCheckContext context.Context
	updateCheckCancel  context.CancelFunc
	updateCheckDone    chan windowsUpdateResult
	updateImmediate    bool

	elevatedStatus    uintptr
	elevatedStop      uintptr
	terminalButton    uintptr
	terminalEnabled   bool
	terminalReconnect bool
	terminalOffer     *windowsTerminalOffer // protected by mu
	terminalActive    *windowsTerminalOffer // UI thread only

	helper helperUIBridge
}

var currentUI *nativeUI

func wide(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

func alert(hwnd uintptr, message string, confirm bool) bool {
	flags := uintptr(0x40)
	if confirm {
		flags = 0x24 | 0x100 // Yes/No, question, default No.
	}
	r, _, _ := user32.NewProc("MessageBoxW").Call(hwnd, uintptr(unsafe.Pointer(wide(message))), uintptr(unsafe.Pointer(wide("AllMy Remote"))), flags)
	return r == 6
}

func setText(hwnd uintptr, value string) {
	user32.NewProc("SetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(wide(value))))
}

func readText(hwnd uintptr) string {
	var buf [513]uint16
	n, _, _ := user32.NewProc("GetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	value := windows.UTF16ToString(buf[:n])
	clear(buf[:])
	return value
}

func show(hwnd uintptr, visible bool) {
	mode := uintptr(0)
	if visible {
		mode = 9 // SW_RESTORE
	}
	user32.NewProc("ShowWindow").Call(hwnd, mode)
	if visible {
		user32.NewProc("SetForegroundWindow").Call(hwnd)
	}
}

func enable(hwnd uintptr, yes bool) {
	value := uintptr(0)
	if yes {
		value = 1
	}
	user32.NewProc("EnableWindow").Call(hwnd, value)
}

func (u *nativeUI) control(class, title string, style uint32, x, y, w, h, id int) uintptr {
	px := func(n int) uintptr { return uintptr(n * u.dpi / 96) }
	hwnd, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(wide(class))), uintptr(unsafe.Pointer(wide(title))), uintptr(style|0x50000000), px(x), px(y), px(w), px(h), u.hwnd, uintptr(id), u.instance, 0)
	if hwnd != 0 {
		user32.NewProc("SendMessageW").Call(hwnd, 0x0030, u.font, 1)
	}
	return hwnd
}

func (u *nativeUI) build() error {
	const button = 0x0001000b // native keyboard-accessible owner-draw button
	const edit = 0x00810080
	p := &u.appearance
	p.title = u.control("STATIC", "AllMy Remote", 1, 22, 20, 452, 38, 0)
	p.subtitle = u.control("STATIC", "Windows Agent", 1, 22, 71, 452, 20, 0)
	p.device = u.control("STATIC", "This Windows device", 0, 36, 112, 424, 30, 0)
	u.status = u.control("STATIC", "Not connected", 0, 52, 147, 408, 42, 0)
	p.serverLabel = u.control("STATIC", "HTTPS server", 0, 36, 194, 424, 22, 0)
	u.server = u.control("EDIT", "", edit, 36, 218, 424, 30, 0)
	p.origin = u.control("STATIC", "", 0, 36, 218, 424, 30, 0)
	p.grantLabel = u.control("STATIC", "One-time enrollment grant", 0, 36, 256, 424, 20, 0)
	u.grant = u.control("EDIT", "", edit|0x20, 36, 278, 424, 30, 0)
	u.pair = u.control("BUTTON", "Pair device", button, 36, 320, 424, 42, idPair)
	u.connect = u.control("BUTTON", "Connect", button, 36, 264, 424, 42, idConnect)
	u.stop = u.control("BUTTON", "Disconnect", button, 36, 264, 424, 42, idStop)
	p.preferences = u.control("STATIC", "Preferences", 0, 22, 370, 452, 25, 0)
	u.startup = u.control("BUTTON", "Start with Windows", button, 22, 397, 452, 48, idStartup)
	p.trayToggle = u.control("BUTTON", "Minimize to tray", button, 22, 450, 452, 48, idTray)
	u.autoUpdateButton = u.control("BUTTON", "Auto Update", button, 22, 503, 452, 48, idAutoUpdate)
	u.terminalButton = u.control("BUTTON", "Remote Terminal", button, 22, 556, 452, 48, idRemoteTerminal)
	u.elevatedStatus = u.control("STATIC", "Elevated Terminal: Unavailable", 0, 22, 615, 290, 38, 0)
	u.elevatedStop = u.control("BUTTON", "Stop helper", button, 320, 612, 154, 36, idWithdrawHelper)
	p.themeLabel = u.control("STATIC", "Appearance", 0, 22, 664, 132, 28, 0)
	p.light = u.control("BUTTON", "Light", button, 156, 659, 100, 36, idLight)
	p.auto = u.control("BUTTON", "Auto", button, 262, 659, 100, 36, idAuto)
	p.dark = u.control("BUTTON", "Dark", button, 368, 659, 106, 36, idDark)
	u.unpair = u.control("BUTTON", "Unpair device", button, 22, 709, 220, 36, idUnpair)
	u.exit = u.control("BUTTON", "Exit", button, 254, 709, 220, 36, idExit)
	p.footer = u.control("STATIC", versionLabel()+" | Development preview", 1, 22, 757, 452, 24, 0)
	for _, h := range []uintptr{u.server, u.grant, u.pair, u.connect, u.stop, u.status, u.startup, u.unpair, u.exit, p.title, p.subtitle, p.device, p.serverLabel, p.origin, p.grantLabel, p.preferences, p.trayToggle, u.autoUpdateButton, u.terminalButton, u.elevatedStatus, u.elevatedStop, p.themeLabel, p.light, p.auto, p.dark, p.footer} {
		if h == 0 {
			return errors.New("cannot create agent controls")
		}
	}
	user32.NewProc("SendMessageW").Call(u.server, 0x00c5, 512, 0)
	user32.NewProc("SendMessageW").Call(u.grant, 0x00c5, 128, 0)
	u.initAppearance()
	return nil
}

func (u *nativeUI) remoteViewing() bool {
	return u.preview != nil && u.preview.remote != nil && !u.preview.stopping
}

// Create a small red status disk for the notification area. No balloon or
// foreground window is needed while an authorized view is active.
func createRemoteIcon(instance uintptr) uintptr {
	var mask [32 * 4]byte
	for i := range mask {
		mask[i] = 0xff
	}
	var pixels [32 * 32 * 4]byte
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			dx, dy := 2*x-31, 2*y-31
			if dx*dx+dy*dy <= 27*27 {
				mask[y*4+x/8] &^= byte(0x80 >> (x % 8))
				i := (y*32 + x) * 4
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = 52, 54, 224, 255
			}
		}
	}
	h, _, _ := user32.NewProc("CreateIcon").Call(instance, 32, 32, 1, 32,
		uintptr(unsafe.Pointer(&mask[0])), uintptr(unsafe.Pointer(&pixels[0])))
	return h
}

func (u *nativeUI) notify(action uintptr, text string) bool {
	icon := u.icon
	if u.preview != nil && u.preview.remote != nil {
		icon = u.remoteIcon
		text = "Remote view active - right-click to stop"
	}
	if u.terminalActive != nil {
		icon = u.remoteIcon
		text = "Remote terminal active - right-click to stop"
	}
	if u.helper.indicator {
		icon = u.remoteIcon
		text = "Elevated terminal active - right-click to stop"
	}
	d := trayData{Window: u.hwnd, ID: 1, Flags: 7, Callback: wmTray, Icon: icon}
	d.Size = uint32(unsafe.Sizeof(d))
	v, _ := windows.UTF16FromString("AllMy Remote " + versionLabel() + " - " + text)
	copy(d.Tip[:127], v)
	r, _, _ := shell32.NewProc("Shell_NotifyIconW").Call(action, uintptr(unsafe.Pointer(&d)))
	return r != 0
}

func (u *nativeUI) report(text string) {
	if text == "Connected; heartbeat only." {
		text = "Connected; presence active."
	}
	u.appearance.statusText = text
	setText(u.status, text)
	u.repaint()
	if u.tray {
		if !u.notify(1, text) && (u.terminalActive != nil || u.helper.indicator) {
			// If the local Stop affordance disappears, cancel immediately
			// and show the window. Keep the lifecycle busy until cleanup.
			u.tray = false
			u.stopTerminal()
			show(u.hwnd, true)
		}
	}
}

func (u *nativeUI) refresh() {
	paired := u.state.Valid()
	p := &u.appearance
	for _, h := range []uintptr{u.server, u.grant, p.grantLabel, u.pair} {
		showControl(h, !u.hasState)
	}
	showControl(p.origin, u.hasState)
	setText(p.origin, u.state.Origin)
	u.layoutAppearance()
	showControl(u.connect, u.hasState && !u.busy)
	showControl(u.stop, u.hasState && u.busy)
	showControl(u.unpair, u.hasState)
	enable(u.server, !u.busy && !u.hasState)
	enable(u.grant, !u.busy && !u.hasState)
	enable(u.pair, !u.busy && !u.hasState)
	enable(u.connect, !u.busy && paired)
	enable(u.stop, u.busy && u.cancel != nil && !u.exiting)
	enable(u.unpair, !u.busy && u.hasState && u.preview == nil && !u.helper.busy() && !u.helper.attached())
	enable(u.startup, u.startReadable && !u.exiting && (paired || u.startEnabled))
	enable(p.trayToggle, u.tray)
	enable(u.autoUpdateButton, !u.exiting)
	enable(u.terminalButton, paired && !u.exiting && !u.terminalReconnect && (u.terminalEnabled || u.preview == nil))
	setText(u.elevatedStatus, "Elevated Terminal: "+u.helper.lifecycleLabel())
	enable(u.elevatedStop, !u.exiting && u.helper.canWithdraw())
	u.repaint()
}

func (u *nativeUI) reload() {
	u.state = agent.State{}
	_, err := os.Lstat(u.path)
	u.hasState = !errors.Is(err, os.ErrNotExist)
	if u.hasState {
		s, err := load(u.path)
		if err != nil {
			u.report(err.Error())
		} else {
			u.state = s
			setText(u.server, s.Origin)
			u.report("Paired; disconnected.")
		}
	} else {
		setText(u.server, "")
		u.report("Not paired. Generate a grant in the dashboard.")
	}
	u.terminalEnabled = loadWindowsTerminal(u.state)
	u.startEnabled, err = startupEnabled()
	u.startReadable = err == nil
	u.refresh()
}

func (u *nativeUI) publish(e uiEvent) {
	u.mu.Lock()
	u.event = e
	u.mu.Unlock()
	user32.NewProc("PostMessageW").Call(u.hwnd, wmUpdate, 0, 0)
}

func (u *nativeUI) begin(task func(context.Context) error, initial string) {
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.busy = true
	u.report(initial)
	u.refresh()
	go func() {
		err := task(ctx)
		message := "Disconnected."
		if err != nil {
			message = err.Error()
		}
		cancel()
		u.publish(uiEvent{message: message, done: true})
	}()
}

func (u *nativeUI) start() {
	if u.busy || !u.state.Valid() {
		return
	}
	s := u.state
	var handleTerminal agent.TerminalHandler
	if u.terminalEnabled {
		handleTerminal = u.handleTerminalOffer
	}
	u.begin(func(ctx context.Context) error {
		return agent.RunWithInteractive(ctx, s, http.DefaultClient, func(message string) {
			u.publish(uiEvent{message: message})
		}, windowsCollector(), u.handleRemoteOffer, handleTerminal)
	}, "Connecting...")
}

func (u *nativeUI) pairDevice() {
	if u.busy || u.hasState {
		return
	}
	origin, err := agent.Origin(strings.TrimSpace(readText(u.server)))
	if err != nil {
		u.report(err.Error())
		return
	}
	grant := strings.TrimSpace(readText(u.grant))
	setText(u.grant, "")
	u.begin(func(ctx context.Context) error {
		s, err := agent.Enroll(ctx, origin, grant, http.DefaultClient)
		if err != nil {
			return err
		}
		if err := save(u.path, s); err != nil {
			return errors.New("Enrollment issued; local save failed. Revoke the new dashboard device.")
		}
		return nil
	}, "Pairing...")
}

func (u *nativeUI) stopWork() {
	u.stopPreview()
	u.stopTerminal()
	if u.cancel != nil {
		u.cancel()
		u.cancel = nil
		u.report("Stopping...")
		u.refresh()
	}
}

func (u *nativeUI) quit() {
	u.exiting = true
	u.terminalReconnect = false
	u.stopWindowsUpdatePolling()
	u.stopPreview()
	u.helper.stop()
	if u.helper.attached() {
		u.stopWork()
		return
	}
	if u.preview != nil {
		return
	}
	if u.busy {
		u.stopWork()
		return
	}
	user32.NewProc("DestroyWindow").Call(u.hwnd)
}

func (u *nativeUI) command(id int) {
	switch id {
	case idOpen:
		show(u.hwnd, true)
	case idStopView:
		if u.remoteViewing() {
			u.stopPreview()
		}
	case idPair:
		u.pairDevice()
	case idConnect:
		u.start()
	case idStop:
		u.terminalReconnect = false
		u.stopWork()
	case idStopTerminal:
		u.stopTerminal()
	case idRemoteTerminal:
		u.changeTerminalPreference()
	case idWithdrawHelper:
		if u.helper.canWithdraw() {
			u.helper.stop()
			u.refresh()
		}
	case idExit:
		u.quit()
	case idUnpair:
		if u.busy || u.preview != nil || u.helper.busy() || u.helper.attached() || !u.hasState || !alert(u.hwnd, "Remove local enrollment and disable Auto-Start? Revoke the device in the dashboard too.", true) {
			return
		}
		if err := setStartup(false); err != nil {
			u.report(err.Error())
			return
		}
		if err := saveWindowsTerminal(u.state, false); err != nil {
			u.report("Cannot clear terminal permission.")
			return
		}
		if err := os.Remove(u.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			u.reload()
			u.report("Cannot remove local enrollment.")
			return
		}
		u.reload()
	case idAutoUpdate:
		if u.exiting {
			return
		}
		want := !u.autoUpdateEnabled
		if err := saveWindowsAutoUpdate(want); err != nil {
			alert(u.hwnd, "Could not save Auto Update preference.", false)
		} else {
			u.autoUpdateEnabled = want
			u.windowsUpdatePreferenceChanged()
		}
		u.refresh()
	case idTray:
		if u.tray {
			u.changePreference(u.appearance.mode, !u.appearance.minimize)
		}
	case idLight:
		u.changePreference("light", u.appearance.minimize)
	case idAuto:
		u.changePreference("auto", u.appearance.minimize)
	case idDark:
		u.changePreference("dark", u.appearance.minimize)
	case idStartup:
		if u.exiting || !u.startReadable {
			return
		}
		want := !u.startEnabled
		if want && !u.state.Valid() {
			u.refresh()
			return
		}
		if want && !alert(u.hwnd, "Start at Windows sign-in and connect using this enrollment? Keep this EXE in a permanent location. You can disable this at any time.", true) {
			u.refresh()
			return
		}
		if err := setStartup(want); err != nil {
			alert(u.hwnd, err.Error(), false)
		} else {
			u.startEnabled = want
		}
		u.refresh()
	}
}

func (u *nativeUI) menu() {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	appendItem := func(id int, title string, disabled bool) {
		flags := uintptr(0)
		if disabled {
			flags = 1
		}
		user32.NewProc("AppendMenuW").Call(menu, flags, uintptr(id), uintptr(unsafe.Pointer(wide(title))))
	}
	appendItem(idOpen, "Open AllMy Remote", false)
	appendItem(idConnect, "Connect", u.busy || !u.state.Valid())
	appendItem(idStop, "Disconnect", !u.busy || u.cancel == nil)
	appendItem(idStopView, "Stop remote view", !u.remoteViewing())
	appendItem(idStopTerminal, "Stop remote terminal", u.terminalActive == nil && !u.helper.busy())
	appendItem(idExit, "Exit", false)
	var p point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	user32.NewProc("SetForegroundWindow").Call(u.hwnd)
	id, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(p.X), uintptr(p.Y), 0, u.hwnd, 0)
	user32.NewProc("PostMessageW").Call(u.hwnd, 0, 0, 0)
	if id != 0 {
		u.command(int(id))
	}
}

func windowProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	u := currentUI
	if u != nil && hwnd == u.hwnd {
		switch msg {
		case 0x000f: // WM_PAINT
			u.paint()
			return 0
		case 0x0014: // WM_ERASEBKGND
			return 1
		case 0x002b: // WM_DRAWITEM
			if u.drawControl(lparam) {
				return 1
			}
		case 0x0133, 0x0138: // WM_CTLCOLOREDIT / WM_CTLCOLORSTATIC
			return u.controlColor(msg, wparam, lparam)
		case 0x001a, 0x031a: // setting or theme change
			u.applyAppearance()
		case wmCommand:
			if wparam>>16 == 0 {
				u.command(int(wparam & 0xffff))
			}
			return 0
		case wmClose:
			if !u.remoteViewing() {
				u.stopPreview()
			}
			if u.tray && u.appearance.minimize {
				show(hwnd, false)
			} else {
				u.quit()
			}
			return 0
		case wmSystem:
			if wparam&0xfff0 == 0xf020 && !u.remoteViewing() {
				u.stopPreview()
			}
			if wparam&0xfff0 == 0xf020 && u.tray && u.appearance.minimize {
				show(hwnd, false)
				return 0
			}
		case wmTray:
			switch lparam {
			case 0x0202, 0x0203:
				show(hwnd, true)
			case 0x0205:
				u.menu()
			}
			return 0
		case wmWindowsUpdateResult:
			u.receiveWindowsUpdateResult()
			return 0
		case 0x0113: // WM_TIMER
			if wparam == windowsUpdateTimer {
				u.windowsUpdateTick()
				return 0
			}
		case wmHelperIPC:
			u.dispatchElevatedIPC()
			return 0
		case wmTerminal:
			u.dispatchTerminalOffer()
			return 0
		case wmTerminalDone:
			u.finishTerminalOffer()
			return 0
		case wmRemote:
			u.dispatchRemoteOffer()
			return 0
		case wmUpdate:
			u.mu.Lock()
			e := u.event
			u.event = uiEvent{}
			u.mu.Unlock()
			if e.done {
				u.helper.stop()
				u.stopPreview()
				u.finishTerminalOffer()
				u.busy, u.cancel = false, nil
				if u.exiting {
					u.quit()
					return 0
				}
				wasPaired := u.state.Valid()
				reconnect := u.terminalReconnect
				u.terminalReconnect = false
				u.reload()
				if reconnect && u.state.Valid() {
					u.start()
				} else if wasPaired || !u.state.Valid() || e.message != "Disconnected." {
					u.report(e.message)
				}
			} else if e.message != "" && u.cancel != nil && u.terminalActive == nil && !u.helper.busy() {
				u.report(e.message)
			}
			return 0
		case 0x0018: // WM_SHOWWINDOW
			if wparam == 0 && !u.remoteViewing() {
				u.stopPreview()
			}
		case wmDestroy:
			u.helper.forceClose()
			u.stopPreview()
			u.stopTerminal()
			if u.tray {
				u.notify(2, "")
			}
			user32.NewProc("PostQuitMessage").Call(0)
			return 0
		default:
			if msg == u.taskbar && msg != 0 {
				u.tray = u.notify(0, "Open agent")
				if !u.tray {
					u.stopPreview()
					u.stopTerminal()
					show(hwnd, true)
				}
				u.refresh()
				return 0
			}
		}
	}
	r, _, _ := user32.NewProc("DefWindowProcW").Call(hwnd, uintptr(msg), wparam, lparam)
	return r
}

func runGUI(auto bool) error {
	return runGUIWithRestart(auto, nil)
}

func runGUIWithRestart(auto bool, restart *windowsRestartMode) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	path, lock, err := localPaths()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	if auto {
		on, err := startupEnabled()
		if err != nil || !on {
			return errors.New("Windows startup is not enabled")
		}
	}
	if root, err := windowsUpdateRoot(path, false); err == nil {
		if restart == nil {
			_, minimize := readPreferences()
			s, _ := load(path)
			mode := windowsRestartMode{hidden: auto && minimize && s.Valid(), connect: s.Valid()}
			if started, _ := startWindowsPending(root, mode); started {
				return nil
			}
		} else {
			// Restart has already waited for the helper to exit.
			_ = removeWindowsUpdateHelper(root)
		}
	}
	user32.NewProc("SetProcessDPIAware").Call()
	dpi, _, _ := user32.NewProc("GetDpiForSystem").Call()
	if dpi < 96 || dpi > 384 {
		dpi = 96
	}
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	icon, _, _ := user32.NewProc("LoadImageW").Call(instance, 101, 1, 32, 32, 0)
	if icon == 0 {
		return errors.New("application icon unavailable")
	}
	defer user32.NewProc("DestroyIcon").Call(icon)
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	font, _, _ := gdi32.NewProc("GetStockObject").Call(17)
	remoteIcon := createRemoteIcon(instance)
	if remoteIcon != 0 {
		defer user32.NewProc("DestroyIcon").Call(remoteIcon)
	}
	u := &nativeUI{path: path, instance: instance, icon: icon, font: font, dpi: int(dpi), remoteIcon: remoteIcon}
	currentUI = u
	defer func() {
		u.helper.forceClose()
		if u.preview != nil {
			u.preview.cancel()
			<-u.preview.done
			u.preview.destroy()
			u.preview = nil
		}
		currentUI = nil
		u.releaseAppearance()
	}()
	name := wide("AllMyRemoteAgentWindow")
	wc := windowClass{Proc: windows.NewCallback(windowProc), Instance: instance, Icon: icon, Cursor: cursor, Background: 6, ClassName: name, SmallIcon: icon}
	wc.Size = uint32(unsafe.Sizeof(wc))
	atom, _, _ := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return errors.New("cannot register agent window")
	}
	defer user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), instance)
	taskbar, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	u.taskbar = uint32(taskbar)
	// Fixed client layout; system DPI scaling keeps the controls readable.
	hwnd, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(wide("AllMy Remote"))), 0x00ca0000, 0x80000000, 0x80000000, 520*dpi/96, 818*dpi/96, 0, 0, instance, 0)
	if hwnd == 0 {
		return errors.New("cannot create agent window")
	}
	u.hwnd = hwnd
	if err := u.build(); err != nil {
		user32.NewProc("DestroyWindow").Call(hwnd)
		return err
	}
	u.autoUpdateEnabled = loadWindowsAutoUpdate()
	u.tray = u.notify(0, "Open agent")
	u.reload()
	hidden := auto && u.tray && u.appearance.minimize && u.state.Valid()
	connect := u.state.Valid()
	if restart != nil {
		hidden = restart.hidden && u.tray
		connect = restart.connect && u.state.Valid()
	}
	if !hidden {
		show(hwnd, true)
	}
	if connect {
		u.start()
	}
	defer u.shutdownWindowsUpdatePolling()
	if u.autoUpdateEnabled || u.windowsPendingExists() {
		delay := windowsUpdateStartupDelay()
		if restart != nil {
			// A failed helper restart must not become an immediate retry loop.
			delay = windowsUpdateRetryDelay()
		}
		u.scheduleWindowsUpdate(delay)
	}
	var msg winMessage
	for {
		r, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) < 0 {
			u.stopWork()
			return errors.New("Windows message loop failed")
		}
		if r == 0 {
			return nil
		}
		handled, _, _ := user32.NewProc("IsDialogMessageW").Call(hwnd, uintptr(unsafe.Pointer(&msg)))
		if u.preview != nil && handled == 0 && u.preview.hwnd != 0 {
			handled, _, _ = user32.NewProc("IsDialogMessageW").Call(u.preview.hwnd, uintptr(unsafe.Pointer(&msg)))
		}
		if handled == 0 {
			user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
			user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}
