//go:build linux && cgo && linuxdesktop

package capture

import "testing"

func TestReadyPowerPolicy(t *testing.T) {
	for _, tc := range []struct {
		name       string
		power      int
		view, sole bool
		idle       uint64
		delay      uint32
		hold       bool
		want       int
	}{
		{"active", 0, false, true, 100, 300, false, -1},
		{"idle", 0, false, true, 300000, 300, false, 3},
		{"never", 0, false, true, 999999, 0, false, -1},
		{"other inhibitor", 0, false, false, 999999, 300, false, -1},
		{"viewing", 0, true, true, 999999, 300, false, -1},
		{"wake for view", 3, true, true, 999999, 300, false, 0},
		{"wake for input", 3, false, true, 1, 300, false, 0},
		{"wake for another inhibitor", 3, false, false, 999999, 300, false, 0},
		{"stay asleep", 3, false, true, 999999, 300, false, -1},
		{"post-view hold", 0, false, true, 999999, 300, true, -1},
		{"unknown state", -1, true, true, 999999, 300, false, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := readyPowerAction(tc.power, tc.view, tc.sole, tc.idle, tc.delay, tc.hold); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}
