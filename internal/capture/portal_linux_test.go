//go:build linux && cgo && linuxdesktop

package capture

import (
	"context"
	"errors"
	"reflect"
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

func TestTerminalLockPolicy(t *testing.T) {
	for _, classification := range []int{-1, 0, 1, 2} {
		if got := nativeLoginPermitted(classification, false); got != (classification == 2) {
			t.Fatalf("capture policy changed for classification %d", classification)
		}
		if got := nativeLoginPermitted(classification, true); got != (classification == 1 || classification == 2) {
			t.Fatalf("terminal policy mismatch for classification %d", classification)
		}
	}
}

func TestPersistentPortalRejectsInvalidState(t *testing.T) {
	save := func(context.Context, string) error { return nil }
	take := func(context.Context) (string, bool, error) { return "", true, nil }
	consume := func(Frame) error { return nil }
	if err := RunPortalPersistent(context.Background(), nil, save, consume); err == nil {
		t.Fatal("missing take callback accepted")
	}
	if err := RunPortalPersistent(context.Background(), take, nil, consume); err == nil {
		t.Fatal("missing save callback accepted")
	}
	for _, restore := range []string{"bad\x00token", string([]byte{0xff})} {
		if validPortalRestore(restore) {
			t.Fatal("invalid restore state accepted")
		}
	}
}

func TestPortalRestoreLifecycle(t *testing.T) {
	failure := errors.New("synthetic failure")
	for _, tc := range []struct {
		name                                                                                                   string
		unsupported, prepareFail, takeFail, cancelTake, cancelStart, startFail, dispatched, saveFail, pipeFail bool
		replacement                                                                                            string
		want                                                                                                   []string
		wantErr                                                                                                bool
	}{
		{name: "prepare failure preserves token", prepareFail: true, want: []string{"prepare"}, wantErr: true},
		{name: "legacy portal leaves token untouched", unsupported: true, want: []string{"prepare", "start:", "connect"}},
		{name: "take failure", takeFail: true, want: []string{"prepare", "take"}, wantErr: true},
		{name: "cancel after take restores unsent", cancelTake: true, want: []string{"prepare", "take", "save:old"}, wantErr: true},
		{name: "pre-dispatch failure", startFail: true, want: []string{"prepare", "take", "start:old", "save:old"}, wantErr: true},
		{name: "ambiguous dispatch never replays", startFail: true, dispatched: true, want: []string{"prepare", "take", "start:old"}, wantErr: true},
		{name: "replacement before PipeWire", dispatched: true, replacement: "new", want: []string{"prepare", "take", "start:old", "save:new", "connect"}},
		{name: "PipeWire failure preserves replacement", dispatched: true, replacement: "new", pipeFail: true, want: []string{"prepare", "take", "start:old", "save:new", "connect"}, wantErr: true},
		{name: "canceled Start response saves replacement", dispatched: true, replacement: "new", cancelStart: true, startFail: true, want: []string{"prepare", "take", "start:old", "save:new"}, wantErr: true},
		{name: "save failure stops setup", dispatched: true, replacement: "new", saveFail: true, want: []string{"prepare", "take", "start:old", "save:new"}, wantErr: true},
		{name: "no replacement after dispatch", dispatched: true, want: []string{"prepare", "take", "start:old", "connect"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var events []string
			err := portalSetup(ctx, func(storageCtx context.Context) (string, bool, error) {
				events = append(events, "take")
				if tc.takeFail {
					return "", false, failure
				}
				if tc.cancelTake {
					cancel()
				}
				if storageCtx.Err() != nil {
					t.Fatal("storage context canceled")
				}
				return "old", true, nil
			}, func(storageCtx context.Context, token string) error {
				events = append(events, "save:"+token)
				if storageCtx.Err() != nil {
					t.Fatal("storage context canceled")
				}
				if tc.saveFail {
					return failure
				}
				return nil
			}, func() (bool, error) {
				events = append(events, "prepare")
				if tc.prepareFail {
					return false, failure
				}
				return !tc.unsupported, nil
			}, func(token string, persist bool) (portalStartResult, error) {
				events = append(events, "start:"+token)
				if persist == tc.unsupported {
					t.Fatal("unexpected persistence mode")
				}
				result := portalStartResult{replacement: tc.replacement, dispatched: tc.dispatched}
				if tc.cancelStart {
					cancel()
				}
				if tc.startFail {
					return result, failure
				}
				return result, nil
			}, func() error {
				events = append(events, "connect")
				if tc.pipeFail {
					return failure
				}
				return nil
			})
			if (err != nil) != tc.wantErr || !reflect.DeepEqual(events, tc.want) {
				t.Fatalf("events=%v error=%v; want %v, error=%v", events, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestGNOMEScreenShieldGate(t *testing.T) {
	for _, tc := range []struct {
		name                string
		shell, active, want int
	}{
		{"other desktop", 0, -1, 1},
		{"GNOME awake", 1, 0, 1},
		{"GNOME idle shield", 1, 1, 0},
		{"GNOME state unknown", 1, -1, -1},
		{"desktop detection failure", -1, -1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nativeGNOMEGate(tc.shell, tc.active); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestScreenShieldRestoreProtection(t *testing.T) {
	for _, when := range []string{"prepare", "before SelectSources", "before Start"} {
		t.Run(when, func(t *testing.T) {
			var events []string
			blocked := &PortalStageError{Stage: "GNOME screen shield active; wake locally"}
			err := portalSetup(context.Background(), func(context.Context) (string, bool, error) {
				events = append(events, "take")
				return "old", true, nil
			}, func(_ context.Context, token string) error {
				events = append(events, "save:"+token)
				return nil
			}, func() (bool, error) {
				events = append(events, "prepare")
				if when == "prepare" && nativeGNOMEGate(1, 1) == 0 {
					return false, blocked
				}
				return true, nil
			}, func(string, bool) (portalStartResult, error) {
				events = append(events, "start")
				if nativeGNOMEGate(1, 1) != 0 {
					t.Fatal("active shield accepted")
				}
				return portalStartResult{dispatched: when == "before Start"}, blocked
			}, func() error {
				t.Fatal("unexpected PipeWire connection")
				return nil
			})
			want := []string{"prepare"}
			if when != "prepare" {
				want = append(want, "take", "start")
				if when == "before SelectSources" {
					want = append(want, "save:old")
				}
			}
			if !errors.Is(err, blocked) || !reflect.DeepEqual(events, want) {
				t.Fatalf("events=%v error=%v; want %v", events, err, want)
			}
		})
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
