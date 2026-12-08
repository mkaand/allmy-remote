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
