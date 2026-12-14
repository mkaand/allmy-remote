//go:build linux && cgo && linuxdesktop

package main

/*
#cgo pkg-config: gtk+-3.0 ayatana-appindicator3-0.1
#include "desktop_linux.h"
*/
import "C"

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/agentupdate"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/telemetry"
	"golang.org/x/sys/unix"
)

//go:embed branding/logo.png
var linuxLightLogo []byte

//go:embed branding/logo-dark.png
var linuxDarkLogo []byte

var guiBuild = "0"

type desktopEvent struct {
	kind     string
	state    agent.State
	exists   bool
	text     string
	err      error
	remote   *linuxRemoteOffer
	terminal *linuxTerminalOffer
	helper   net.Conn // independently authenticated launcher stream
}

func cbool(value bool) C.int {
	if value {
		return 1
	}
	return 0
}

func desktopInit(auto bool) bool {
	version := C.CString("v" + agentVersion + " | Development preview")
	defer C.free(unsafe.Pointer(version))
	return C.desktop_init((*C.uchar)(unsafe.Pointer(&linuxLightLogo[0])), C.size_t(len(linuxLightLogo)), (*C.uchar)(unsafe.Pointer(&linuxDarkLogo[0])), C.size_t(len(linuxDarkLogo)), cbool(auto), version) != 0
}

func desktopText(value string, apply func(*C.char)) {
	raw := C.CString(value)
	defer C.free(unsafe.Pointer(raw))
	apply(raw)
}

func desktopStatus(message string) {
	desktopText(message, func(raw *C.char) { C.desktop_set_status(raw) })
}

func desktopApplyTheme(mode string) {
	desktopText(mode, func(raw *C.char) { C.desktop_apply_theme(raw) })
}

func runLinuxDesktop(auto bool, restart *linuxRestartMode) error {
	if os.Geteuid() == 0 {
		return errors.New("run the desktop agent as the logged-in user, not root")
	}
	lock, err := lockLinuxAgent()
	if err != nil {
		return err
	}
	defer unix.Close(lock)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hidden := auto
	if restart != nil {
		hidden = restart.hidden
	}
	if !desktopInit(hidden) {
		return errors.New("GTK desktop session unavailable")
	}
	defer C.desktop_destroy()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	events := make(chan desktopEvent, 32)
	publish := func(event desktopEvent) {
		events <- event
		C.desktop_wake()
	}
	go func() {
		<-ctx.Done()
		select {
		case events <- desktopEvent{kind: "exit"}:
			C.desktop_wake()
		default:
		}
	}()
	mode := loadLinuxTheme()
	desktopApplyTheme(mode)
	startupEnabled, startupErr := linuxStartupEnabled()
	if restart == nil && (!startupEnabled || startupErr != nil) {
		C.desktop_show()
	}
	C.desktop_set_startup(cbool(startupEnabled))
	autoUpdateEnabled := loadLinuxAutoUpdate()
	C.desktop_set_auto_update(cbool(autoUpdateEnabled))
	var state agent.State
	var ready, busy, running, quitting bool
	var cancel, cancelKeyring context.CancelFunc
	var keyringErr error
	var remote *linuxRemoteOffer
	var terminalSession *linuxTerminalOffer
	var helper helperUIBridge
	defer helper.forceClose()
	terminalPreference, terminalReconnect := false, false
	var installResult *linuxUpdateResult
	var restartMode linuxRestartMode
	var updateTimer *time.Timer
	var updateCancel context.CancelFunc
	var updateDone chan linuxUpdateResult
	var updateCtx context.Context
	updateImmediate := false
	pendingRecovery := false
	initialRecovery := true
	readyMode := capture.NewReadyMode()
	readyCtx, stopReady := context.WithCancel(ctx)
	go readyMode.Run(readyCtx, func(message string) {
		select {
		case events <- desktopEvent{kind: "ready-status", text: message}:
			C.desktop_wake()
		case <-readyCtx.Done():
		}
	})
	defer func() {
		stopReady()
		readyMode.Wait()
	}()
	readyPreference := false
	stopRemote := func() {
		if remote != nil {
			remote.cancel()
			C.desktop_remote_close()
		}
	}
	stopTerminal := func() {
		helper.stop()
		if terminalSession != nil {
			terminalSession.cancel()
		}
	}
	var retryTimer *time.Timer
	retries := 0
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	refresh := func() {
		C.desktop_set_state(cbool(ready), cbool(state.Valid()), cbool(busy), cbool(running))
		C.desktop_terminal_sensitive(cbool(ready && state.Valid() && !quitting && !terminalReconnect && (!busy || running) && remote == nil))
		desktopText(keyringActionLabel(keyringErr), func(raw *C.char) { C.desktop_set_keyring_action(raw) })
	}
	load := func(interactive bool) {
		if retryTimer != nil {
			retryTimer.Stop()
			retryTimer = nil
		}
		work, workCancel := context.WithCancel(ctx)
		cancelKeyring = workCancel
		previousErr := keyringErr
		busy = true
		ready = false
		desktopStatus("Loading protected enrollment…")
		refresh()
		go func() {
			defer workCancel()
			if action, ok := keyringPromptAction(previousErr); interactive && ok {
				if err := prepareLinuxKeyring(work, action); err != nil {
					publish(desktopEvent{kind: "loaded", err: err})
					return
				}
			}
			s, exists, err := loadLinuxEnrollmentContext(work)
			publish(desktopEvent{kind: "loaded", state: s, exists: exists, err: err})
		}()
	}
	connect := func() {
		if !ready || busy || !state.Valid() || quitting {
			return
		}
		work, workCancel := context.WithCancel(ctx)
		cancel = workCancel
		busy, running = true, true
		readyMode.Enable(readyPreference && os.Getenv("XDG_SESSION_TYPE") == "wayland")
		desktopStatus("Connecting…")
		refresh()
		s := state
		x11Consent := linuxX11Consent(s)
		terminalEnabled := terminalPreference && linuxTerminalEnabled(s)
		go func() {
			probeErr := capture.PortalCapability(work)
			if x11Consent && capture.X11Available(work) {
				probeErr = nil
			}
			report := func(message string) {
				if message == "Connected; heartbeat only." {
					if probeErr != nil {
						message = "Connected; " + probeErr.Error()
					} else {
						message = "Connected; screen sharing supported (local session checked on request)."
					}
				}
				publish(desktopEvent{kind: "status", text: message})
			}
			var handle agent.ViewHandler
			if probeErr == nil {
				handle = func(control context.Context, request agent.ViewRequest) {
					runLinuxRemoteOffer(control, s, request, publish, readyMode)
				}
			}
			var handleTerminal agent.TerminalHandler
			if terminalEnabled {
				handleTerminal = func(control context.Context, request agent.TerminalRequest) {
					runLinuxTerminalOffer(control, s, request, publish)
				}
			}
			err := agent.RunWithInteractive(work, s, http.DefaultClient, report, telemetry.LinuxCollector(), handle, handleTerminal)
			publish(desktopEvent{kind: "stopped", err: err})
		}()
	}
	stopUpdate := func() {
		if updateTimer != nil {
			updateTimer.Stop()
			updateTimer = nil
		}
		if updateCancel != nil {
			updateCancel()
		}
	}
	defer func() {
		stopUpdate()
		if updateDone != nil {
			result := <-updateDone
			result.discard()
		}
	}()
	scheduleUpdate := func(delay time.Duration) {
		if updateTimer != nil {
			updateTimer.Stop()
			updateTimer = nil
		}
		if quitting || (!autoUpdateEnabled && !pendingRecovery && !initialRecovery) {
			return
		}
		updateTimer = time.AfterFunc(delay, func() {
			select {
			case events <- desktopEvent{kind: "update-check"}:
				C.desktop_wake()
			case <-ctx.Done():
			}
		})
	}
	quit := func() {
		stopUpdate()
		quitting = true
		terminalReconnect = false
		readyMode.Enable(false)
		stopRemote()
		stopTerminal()
		if retryTimer != nil {
			retryTimer.Stop()
		}
		if cancelKeyring != nil {
			cancelKeyring()
		}
		if cancel != nil {
			cancel()
		}
		if busy {
			desktopStatus("Stopping…")
		}
	}
	helperAvailable := func() bool {
		return ready && running && cancel != nil && !quitting && !terminalReconnect && state.Valid() &&
			terminalPreference && linuxTerminalEnabled(state) && remote == nil && terminalSession == nil
	}
	load(false)
	delay := agentupdate.StartupDelay()
	if restart != nil {
		delay = agentupdate.CheckInterval
	}
	scheduleUpdate(delay)
	finish := func() error {
		if installResult == nil {
			return nil
		}
		stopReady()
		readyMode.Wait()
		_ = installLinuxUpdate(*installResult)
		return &linuxUpdateRestart{mode: restartMode}
	}
	for {
		for draining := true; draining; {
			select {
			case event := <-events:
				switch event.kind {
				case "update-check":
					if quitting || updateDone != nil || (!autoUpdateEnabled && !pendingRecovery && !initialRecovery) {
						break
					}
					initialRecovery = false
					origin := ""
					if state.Valid() {
						origin = state.Origin
					}
					updateCtx, updateCancel, updateDone = startLinuxUpdateCheck(ctx, autoUpdateEnabled && loadLinuxAutoUpdate(), origin, func() { C.desktop_wake() })
				case "exit":
					quit()
				case "retry-keyring":
					if auto && !ready && !busy && !quitting {
						load(false)
					}
				case "loaded":
					cancelKeyring = nil
					busy = false
					keyringErr = event.err
					ready = event.err == nil
					state = event.state
					terminalPreference = linuxTerminalEnabled(state)
					C.desktop_set_terminal(cbool(terminalPreference))
					C.desktop_set_x11_consent(cbool(linuxX11Consent(state)))
					readyPreference = linuxReadyMode(state)
					C.desktop_set_ready_mode(cbool(readyPreference))
					if event.err != nil {
						desktopStatus(event.err.Error())
						C.desktop_show()
						if auto && startupEnabled && startupErr == nil && !quitting && keyringRetryAllowed(event.err, retries) {
							retries++
							retryTimer = time.AfterFunc(10*time.Second, func() {
								select {
								case events <- desktopEvent{kind: "retry-keyring"}:
									C.desktop_wake()
								case <-ctx.Done():
								}
							})
						}
					} else if event.exists {
						desktopText(state.Origin, func(raw *C.char) { C.desktop_set_server(raw) })
						desktopStatus("Paired; disconnected.")
						if !quitting && ((restart != nil && restart.connect) || (restart == nil && auto && startupEnabled && startupErr == nil)) {
							connect()
						}
						restart = nil
					} else {
						desktopStatus("Not paired. Use a one-time enrollment grant.")
						C.desktop_show()
					}
					if event.err == nil {
						auto = false
					}
					if startupErr != nil && event.err == nil {
						desktopStatus("Autostart entry unavailable; verify configuration.")
					}
				case "paired":
					busy = false
					if event.err != nil {
						ready = false
						keyringErr = event.err
						desktopStatus(event.err.Error())
					} else {
						state = event.state
						terminalPreference = linuxTerminalEnabled(state)
						C.desktop_set_terminal(cbool(terminalPreference))
						C.desktop_set_x11_consent(cbool(linuxX11Consent(state)))
						readyPreference = linuxReadyMode(state)
						C.desktop_set_ready_mode(cbool(readyPreference))
						desktopText(state.Origin, func(raw *C.char) { C.desktop_set_server(raw) })
						desktopStatus("Paired; disconnected.")
					}
				case "unpaired":
					busy = false
					if event.err != nil {
						ready = false
						keyringErr = event.err
						desktopStatus(event.err.Error())
					} else {
						state = agent.State{}
						terminalPreference = false
						C.desktop_set_terminal(0)
						C.desktop_set_x11_consent(0)
						readyPreference = false
						readyMode.Enable(false)
						C.desktop_set_ready_mode(0)
						startupEnabled = false
						startupErr = nil
						C.desktop_set_startup(0)
						desktopStatus("Local enrollment removed. Revoke the device in the dashboard.")
					}
				case "helper-attach":
					// Only a trusted launcher may publish an authenticated stream.
					if helperAvailable() {
						helper.attach(ctx, event.helper, func() { C.desktop_wake() })
					} else if event.helper != nil {
						_ = event.helper.Close()
					}
				case "ready-status":
					desktopText(event.text, func(raw *C.char) { C.desktop_set_ready_status(raw) })
				case "status":
					if !quitting && terminalSession == nil && !helper.busy() {
						desktopStatus(event.text)
					}
				case "remote-offer":
					offer := event.remote
					if offer == nil || offer.ctx.Err() != nil || quitting || !running || remote != nil || terminalSession != nil || helper.busy() || terminalReconnect {
						if offer != nil {
							offer.cancel()
						}
						break
					}
					remote = offer
					if C.desktop_remote_open() == 0 {
						stopRemote()
					} else {
						offer.ready <- struct{}{}
					}
				case "remote-ended":
					if remote == event.remote {
						C.desktop_remote_close()
						remote = nil
						if event.text != "" {
							desktopStatus(event.text)
						}
					}
				case "terminal-offer":
					offer := event.terminal
					if offer == nil || offer.ctx.Err() != nil || quitting || !running || terminalReconnect ||
						!terminalPreference || !linuxTerminalEnabled(state) || remote != nil || terminalSession != nil || helper.busy() {
						if offer != nil {
							offer.cancel()
						}
						break
					}
					terminalSession = offer
					if C.desktop_terminal_open() == 0 {
						stopTerminal()
					} else {
						offer.ready <- struct{}{}
					}
				case "terminal-ended":
					if terminalSession == event.terminal {
						C.desktop_terminal_close()
						terminalSession = nil
						if event.text != "" && !quitting {
							desktopStatus(event.text)
						}
					}
				case "stopped":
					stopRemote()
					stopTerminal()
					busy, running = false, false
					readyMode.Enable(false)
					if cancel != nil {
						cancel()
						cancel = nil
					}
					if terminalReconnect && !quitting {
						terminalReconnect = false
						connect()
					} else if event.err != nil {
						desktopStatus(event.err.Error())
					} else {
						desktopStatus("Disconnected.")
					}
				}
				refresh()
			default:
				draining = false
			}
		}
		helper.dispatch(helperAvailable, func() bool {
			return C.desktop_terminal_open_mode(1) != 0
		}, func() { C.desktop_terminal_close() })
		desktopText("Elevated Terminal: "+helper.lifecycleLabel(), func(raw *C.char) {
			C.desktop_set_elevated(raw, cbool(!quitting && helper.canWithdraw()))
		})
		if ctx.Err() != nil && !quitting {
			quit()
		}
		if quitting && !busy && remote == nil && terminalSession == nil && !helper.attached() {
			return finish()
		}
		for action := C.desktop_next_action(); action != 0; action = C.desktop_next_action() {
			if quitting {
				continue
			}
			switch action {
			case C.ACTION_PAIR:
				if !ready || busy || state.Valid() {
					continue
				}
				origin, err := agent.Origin(C.GoString(C.desktop_server()))
				grant := C.GoString(C.desktop_grant())
				C.desktop_clear_grant()
				if err != nil || grant == "" {
					desktopStatus("Enter a valid HTTPS origin and enrollment grant.")
					continue
				}
				busy = true
				desktopStatus("Pairing…")
				refresh()
				go func() {
					_, exists, err := loadLinuxEnrollmentContext(ctx)
					if err == nil && exists {
						err = errors.New("Existing protected enrollment; retry secure storage.")
					}
					if err != nil {
						publish(desktopEvent{kind: "paired", err: err})
						return
					}
					s, err := agent.EnrollPlatform(ctx, origin, grant, "linux", http.DefaultClient)
					if err == nil {
						err = saveLinuxEnrollment(s)
						if err != nil {
							err = errors.New("Enrollment issued but secure storage failed; revoke the new device in the dashboard.")
						}
					}
					publish(desktopEvent{kind: "paired", state: s, err: err})
				}()
			case C.ACTION_CONNECT:
				connect()
			case C.ACTION_DISCONNECT:
				terminalReconnect = false
				readyMode.Enable(false)
				stopRemote()
				stopTerminal()
				if cancel != nil {
					cancel()
					desktopStatus("Disconnecting…")
				}
			case C.ACTION_RELOAD:
				if !busy && !ready {
					load(true)
				}
			case C.ACTION_UNPAIR:
				if ready && !busy && !helper.busy() && !helper.attached() && state.Valid() && C.desktop_confirm_unpair() != 0 {
					busy = true
					refresh()
					go func() {
						current, exists, err := loadLinuxEnrollmentContext(ctx)
						if err == nil && exists {
							_, err = takeLinuxRestore(ctx, current)
						}
						if err == nil {
							err = setLinuxStartup(false)
						}
						if err == nil {
							err = setLinuxX11Consent(current, false)
						}
						if err == nil {
							err = setLinuxReadyMode(current, false)
						}
						if err == nil {
							err = setLinuxTerminal(current, false)
						}
						if err == nil {
							err = clearLinuxEnrollment()
						}
						publish(desktopEvent{kind: "unpaired", err: err})
					}()
				}
			case C.ACTION_STARTUP:
				if !ready || busy || !state.Valid() {
					C.desktop_set_startup(cbool(startupEnabled))
					continue
				}
				enabled := C.desktop_startup() != 0
				if err := setLinuxStartup(enabled); err != nil {
					C.desktop_set_startup(cbool(startupEnabled))
					desktopStatus("Could not change autostart: " + err.Error())
				} else {
					startupEnabled = enabled
					startupErr = nil
				}
			case C.ACTION_AUTO_UPDATE:
				enabled := C.desktop_auto_update() != 0
				if err := saveLinuxAutoUpdate(enabled); err != nil {
					C.desktop_set_auto_update(cbool(autoUpdateEnabled))
					desktopStatus("Could not save Auto Update preference.")
				} else {
					autoUpdateEnabled = enabled
					stopUpdate()
					updateImmediate = enabled
					if updateDone == nil {
						updateImmediate = false
						scheduleUpdate(0)
					}
				}
			case C.ACTION_TERMINAL_PREF:
				enabled := C.desktop_terminal() != 0
				if !ready || !state.Valid() || terminalReconnect || remote != nil || (busy && !running) ||
					(enabled && !terminalPreference && C.desktop_confirm_terminal() == 0) {
					C.desktop_set_terminal(cbool(terminalPreference))
					continue
				}
				if err := setLinuxTerminal(state, enabled); err != nil {
					C.desktop_set_terminal(cbool(terminalPreference))
					desktopStatus("Could not save Remote Terminal preference.")
					continue
				}
				terminalPreference = enabled
				if !enabled {
					stopTerminal()
				}
				if running && cancel != nil {
					terminalReconnect = true
					readyMode.Enable(false)
					cancel()
				}
				refresh()
			case C.ACTION_TERMINAL_STOP:
				stopTerminal()
			case C.ACTION_HELPER_WITHDRAW:
				if helper.canWithdraw() {
					helper.stop()
					desktopText("Elevated Terminal: "+helper.lifecycleLabel(), func(raw *C.char) {
						C.desktop_set_elevated(raw, 0)
					})
				}
			case C.ACTION_THEME:
				next := C.GoString(C.desktop_theme())
				if err := saveLinuxTheme(next); err != nil {
					desktopStatus("Could not save appearance preference.")
				} else {
					mode = next
				}
				desktopApplyTheme(mode)
			case C.ACTION_SYSTEM_THEME:
				if mode == "auto" {
					desktopApplyTheme(mode)
				}
			case C.ACTION_X11_CONSENT:
				enabled := C.desktop_x11_consent() != 0
				if !ready || busy || !state.Valid() || (enabled && C.desktop_confirm_x11() == 0) {
					C.desktop_set_x11_consent(cbool(linuxX11Consent(state)))
					continue
				}
				if err := setLinuxX11Consent(state, enabled); err != nil {
					C.desktop_set_x11_consent(cbool(linuxX11Consent(state)))
					desktopStatus("Could not save native X11 consent.")
				}
			case C.ACTION_READY_MODE:
				enabled := C.desktop_ready_mode() != 0
				if !ready || !state.Valid() || os.Getenv("XDG_SESSION_TYPE") != "wayland" ||
					(enabled && !readyPreference && C.desktop_confirm_ready_mode() == 0) {
					C.desktop_set_ready_mode(cbool(readyPreference))
					continue
				}
				if err := setLinuxReadyMode(state, enabled); err != nil {
					C.desktop_set_ready_mode(cbool(readyPreference))
					desktopStatus("Could not save Remote Ready Mode preference.")
				} else {
					readyPreference = enabled
					readyMode.Enable(enabled && running)
				}
			case C.ACTION_REMOTE_STOP:
				stopRemote()
			case C.ACTION_HIDE:
				if C.desktop_hide() == 0 {
					desktopStatus("System tray unavailable; keeping the window visible.")
				}
			case C.ACTION_SHOW:
				C.desktop_show()
			case C.ACTION_EXIT:
				quit()
			}
		}
		if quitting && !busy && remote == nil && terminalSession == nil && !helper.attached() {
			return finish()
		}
		if updateDone != nil {
			select {
			case result := <-updateDone:
				cancelled := updateCtx.Err() != nil
				updateCancel()
				updateDone, updateCtx, updateCancel = nil, nil, nil
				pendingRecovery = result.pending || result.retryRecovery
				eligible := result.pending || (result.prepared != nil && !cancelled && autoUpdateEnabled && loadLinuxAutoUpdate() && state.Valid() && state.Origin == result.origin)
				if eligible && interactiveUpdateIdle(quitting, terminalReconnect, busy && (!running || cancel == nil), remote != nil, terminalSession != nil || helper.busy() || helper.attached()) {
					installResult = &result
					restartMode = linuxRestartMode{hidden: C.desktop_visible() == 0, connect: running}
					quit()
				} else {
					result.discard()
					delay := agentupdate.CheckInterval
					if updateImmediate {
						updateImmediate = false
						delay = 0
					}
					scheduleUpdate(delay)
				}
			default:
			}
		}
		if quitting && !busy && remote == nil && terminalSession == nil && !helper.attached() {
			return finish()
		}
		C.desktop_wait()
	}
}

func linuxDesktopSmoke() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !desktopInit(false) {
		return errors.New("GTK initialization failed")
	}
	defer C.desktop_destroy()
	C.desktop_set_auto_update(1)
	if C.desktop_auto_update() != 1 {
		return errors.New("Auto Update switch did not turn on")
	}
	C.desktop_set_auto_update(0)
	if C.desktop_auto_update() != 0 {
		return errors.New("Auto Update switch did not turn off")
	}
	C.desktop_set_terminal(1)
	if C.desktop_terminal() != 1 {
		return errors.New("Remote Terminal switch did not turn on")
	}
	C.desktop_set_terminal(0)
	if C.desktop_terminal() != 0 {
		return errors.New("Remote Terminal switch did not turn off")
	}
	desktopApplyTheme("light")
	desktopApplyTheme("dark")
	desktopApplyTheme("auto")
	desktopStatus(fmt.Sprintf("AllMy Remote v%s", agentVersion))
	C.desktop_set_state(1, 0, 0, 0)
	return nil
}
