//go:build linux && cgo && linuxdesktop

package capture

import (
	"context"
	"testing"
)

func TestPortalNativeFrameBounds(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		w, h, stride, offset, size, total int
		ok                                bool
	}{
		{"tight", 2, 2, 8, 0, 16, 16, true},
		{"padded", 2, 2, 12, 4, 20, 24, true},
		{"short", 2, 2, 12, 4, 19, 24, false},
		{"outside", 2, 2, 8, 9, 16, 24, false},
		{"negative", 2, 2, -8, 0, 16, 16, false},
		{"zero", 0, 2, 8, 0, 16, 16, false},
		{"width", 3841, 1, 15364, 0, 15364, 15364, false},
		{"height", 1, 2161, 4, 0, 8644, 8644, false},
		{"pitch", 2, 2, 65537, 0, 65545, 65545, false},
		{"mapped", 2, 2, 8, 0, 16, 64*1024*1024 + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nativePortalFrameValid(tc.w, tc.h, tc.stride, tc.offset, tc.size, tc.total); got != tc.ok {
				t.Fatalf("got %v, want %v", got, tc.ok)
			}
		})
	}
}

func TestPortalRejectsInvalidStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RunPortal(ctx, func(Frame) error { t.Fatal("unexpected frame"); return nil }); err == nil {
		t.Fatal("cancelled start accepted")
	}
	if err := RunPortal(context.Background(), nil); err == nil {
		t.Fatal("nil consumer accepted")
	}
}

func TestPortalLoginEligibility(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		expected, uid          uint32
		active, locked, remote int
		kind                   string
		want                   int
	}{
		{"eligible", 1000, 1000, 1, 0, 0, "wayland", 2},
		{"locked", 1000, 1000, 1, 1, 0, "wayland", 1},
		{"inactive", 1000, 1000, 0, 0, 0, "wayland", 0},
		{"remote", 1000, 1000, 1, 0, 1, "wayland", 0},
		{"x11", 1000, 1000, 1, 0, 0, "x11", 2},
		{"tty", 1000, 1000, 1, 0, 0, "tty", 0},
		{"wrong uid", 1000, 1001, 1, 0, 0, "wayland", -1},
		{"root", 0, 0, 1, 0, 0, "wayland", -1},
		{"unknown lock", 1000, 1000, 1, -1, 0, "wayland", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nativeLoginClassify(tc.expected, tc.uid, tc.active, tc.locked, tc.remote, tc.kind); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestPersistentPortalRejectsInvalidState(t *testing.T) {
	for _, restore := range []string{"bad\x00token", string([]byte{0xff})} {
		if err := RunPortalPersistent(context.Background(), restore, func(string) {}, func(Frame) error { return nil }); err == nil {
			t.Fatal("invalid restore state accepted")
		}
	}
	if err := RunPortalPersistent(context.Background(), "", nil, func(Frame) error { return nil }); err == nil {
		t.Fatal("missing persistence callback accepted")
	}
}

func TestPortalBackendLoss(t *testing.T) {
	const backend = "org.freedesktop.impl.portal.desktop.gnome"
	if !nativePortalBackendLost(backend, ":1.2", "") ||
		!nativePortalBackendLost(backend, ":1.2", ":1.3") ||
		nativePortalBackendLost(backend, "", ":1.2") ||
		nativePortalBackendLost("org.example.Other", ":1.2", "") {
		t.Fatal("incorrect backend owner-loss classification")
	}
}
