//go:build windows && amd64

package capture

import (
	"context"
	"errors"
	"testing"
	"unsafe"
)

func TestGDIABIs(t *testing.T) {
	if unsafe.Sizeof(gdiMonitorInfo{}) != 40 || unsafe.Sizeof(gdiBitmapHeader{}) != 40 {
		t.Fatal("GDI ABI layout mismatch")
	}
	if nonBlackGDI([]byte{0, 0, 0, 255}) || !nonBlackGDI([]byte{0, 1, 0, 0}) {
		t.Fatal("black frame check included alpha or ignored RGB")
	}
}

func TestGDIFallbackPolicy(t *testing.T) {
	denied := hrError("DuplicateOutput", 0x80070005)
	for _, tc := range []struct {
		name string

		err error

		off, delivered, revoke, topology, want bool
	}{
		{name: "off initialization denied", err: denied, off: true, want: true},
		{name: "display on or unknown", err: denied},
		{name: "already delivered", err: denied, off: true, delivered: true},
		{name: "protected", err: ErrProtected, off: true},
		{name: "revoked", err: denied, off: true, revoke: true},
		{name: "topology changed", err: denied, off: true, topology: true},
		{name: "different failure", err: hrError("Map staging texture", 0x80070005), off: true},
		{name: "first frame timeout", err: errFirstFrame, off: true},
		{name: "success", off: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			active := true
			var epoch uint64
			called := false
			primary := func(_ context.Context, _ func() bool, _ func() uint64, consume func(Frame) error, _ func(string)) error {
				if tc.delivered {
					_ = consume(Frame{})
				}
				active = !tc.revoke
				if tc.topology {
					epoch++
				}
				return tc.err
			}
			fallback := func(context.Context, func() bool, func() uint64, func(Frame) error, func(string)) error {
				called = true
				return nil
			}
			err := runResilientPrimary(context.Background(), func() bool { return active }, func() uint64 { return epoch }, func() bool { return tc.off }, func(Frame) error { return nil }, func(string) {}, primary, fallback)
			if called != tc.want {
				t.Fatal("incorrect fallback selection", called, err)
			}
			if tc.revoke && !errors.Is(err, context.Canceled) {
				t.Fatal("revocation not honored", err)
			}
		})
	}
}
