package main

import (
	"context"
	"net"
)

const wmHelperIPC = 0x8007

func (u *nativeUI) helperAvailable() bool {
	u.mu.Lock()
	pending := u.remoteOffer != nil || u.terminalOffer != nil
	u.mu.Unlock()
	return !pending && !u.exiting && !u.terminalReconnect && u.busy && u.cancel != nil &&
		u.state.Valid() && u.terminalEnabled && loadWindowsTerminal(u.state) &&
		u.preview == nil && !u.remotePrompt && u.terminalActive == nil &&
		u.tray && u.remoteIcon != 0 && localConsoleSession()
}

// The future trusted launcher calls this on the native UI thread after
// endpoint and peer verification. It is not reachable from CLI arguments,
// ordinary preferences, or the network.
func (u *nativeUI) attachElevatedIPC(conn net.Conn) bool {
	if !u.helperAvailable() {
		if conn != nil {
			_ = conn.Close()
		}
		return false
	}
	hwnd := u.hwnd
	return u.helper.attach(context.Background(), conn, func() {
		user32.NewProc("PostMessageW").Call(hwnd, wmHelperIPC, 0, 0)
	})
}

func (u *nativeUI) dispatchElevatedIPC() {
	u.helper.dispatch(u.helperAvailable, func() bool {
		if !u.notify(1, "Elevated terminal active") {
			return false
		}
		u.report("Connected; elevated terminal active. Disconnect or tray Stop.")
		return u.tray && !u.helper.stopping
	}, func() {
		if u.tray {
			u.notify(1, "Open agent")
		}
		if u.cancel != nil {
			u.report("Connected; elevated terminal ended.")
		}
	})
	u.refresh()
	if u.exiting && !u.helper.attached() {
		u.quit()
	}
}
