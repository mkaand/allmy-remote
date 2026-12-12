//go:build linux && cgo && linuxdesktop

package main

import "testing"

func TestLinuxUpdateRestartMode(t *testing.T) {
	for _, mode := range []linuxRestartMode{{false, false}, {true, false}, {false, true}, {true, true}} {
		got, err := parseLinuxRestartMode(mode.args())
		if err != nil || got != mode {
			t.Fatalf("restart mode round trip: %v", err)
		}
	}
	for _, args := range [][]string{nil, {"true"}, {"1", "true"}, {"true", "false", "extra"}} {
		if _, err := parseLinuxRestartMode(args); err == nil {
			t.Fatal("invalid restart arguments accepted")
		}
	}
}
