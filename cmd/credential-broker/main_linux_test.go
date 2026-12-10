//go:build linux

package main

import "testing"

func TestConfiguredUID(t *testing.T) {
	if uid, err := configuredUID("1000"); err != nil || uid != 1000 {
		t.Fatal("valid UID rejected")
	}
	for _, value := range []string{"", "0", "-1", "+1000", "01000", "4294967295", "4294967296", "1000/other"} {
		if _, err := configuredUID(value); err == nil {
			t.Fatalf("invalid UID accepted: %q", value)
		}
	}
}
