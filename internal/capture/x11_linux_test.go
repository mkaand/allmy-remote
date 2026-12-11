//go:build linux && cgo && linuxdesktop

package capture

import (
	"context"
	"testing"
)

func TestNativeX11DisplayAndBounds(t *testing.T) {
	for _, s := range []string{":0", ":12", ":1.0"} {
		if !nativeX11DisplayValid(s) {
			t.Fatal("rejected local display", s)
		}
	}
	for _, s := range []string{"", "localhost:0", "host:10.0", ":0.1", ":123456", ":x", "unix:0"} {
		if nativeX11DisplayValid(s) {
			t.Fatal("accepted unsupported display", s)
		}
	}
	if !nativeX11Bounds(1920, 0, 1920, 1080, 3840, 1080) ||
		nativeX11Bounds(-1, 0, 1920, 1080, 3840, 1080) ||
		nativeX11Bounds(1920, 0, 1921, 1080, 3840, 1080) ||
		nativeX11Bounds(0, 0, 3841, 1080, 3841, 1080) {
		t.Fatal("incorrect monitor bounds")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if RunX11Primary(ctx, func(Frame) error { t.Fatal("canceled capture"); return nil }) == nil || X11Available(ctx) {
		t.Fatal("canceled X11 start accepted")
	}
}

func TestNativeX11BlankDisplayBinding(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		env, reported           string
		probe, verified, accept bool
	}{
		{"matching", ":0", ":0.0", false, false, true},
		{"blank probe only", ":0", "", true, false, true},
		{"blank unverified capture", ":0", "", false, false, false},
		{"blank verified capture", ":0", "", false, true, true},
		{"explicit mismatch", ":0", ":1", true, true, false},
		{"explicit remote display", ":0", "localhost:0", true, true, false},
		{"forwarded environment", "localhost:0", "", true, true, false},
		{"other screen", ":0.1", "", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nativeX11DisplayMatches(tc.env, tc.reported, tc.probe, tc.verified); got != tc.accept {
				t.Fatalf("got %v, want %v", got, tc.accept)
			}
		})
	}
}

func TestNativeX11PeerSessionBinding(t *testing.T) {
	const session = "/org/freedesktop/login1/session/c1"
	for _, tc := range []struct {
		name, exe, actual string
		want              bool
	}{
		{"same native session", "/usr/lib/xorg/Xorg", session, true},
		{"alternate Xorg executable", "/usr/bin/Xorg.bin", session, true},
		{"wrong session", "/usr/lib/xorg/Xorg", "/org/freedesktop/login1/session/c2", false},
		{"unattributed server", "/usr/lib/xorg/Xorg", "", false},
		{"unreadable executable", "", session, false},
		{"Xwayland", "/usr/bin/Xwayland", session, false},
		{"nested X server", "/usr/bin/Xephyr", session, false},
		{"virtual X server", "/usr/bin/Xvfb", session, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nativeX11PeerMatches(tc.exe, session, tc.actual); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNativeX11FailureDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		canceled, connectionError int
		want                      string
	}{
		{1, 0, "X11 reply canceled"},
		{1, 1, "X11 reply canceled"},
		{0, 1, "X11 connection failed"},
		{0, 0, "X11 reply timeout"},
	} {
		if got := nativeX11ReplyReason(tc.canceled, tc.connectionError); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
	for _, tc := range []struct {
		depthOK, visualOK, sizeOK int
		want                      string
	}{
		{0, 1, 1, "X11 frame depth mismatch"},
		{1, 0, 1, "X11 frame visual mismatch"},
		{1, 1, 0, "X11 frame size mismatch"},
		{1, 1, 1, ""},
	} {
		if got := nativeX11FrameReason(tc.depthOK, tc.visualOK, tc.sizeOK); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
}
