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
