//go:build linux && cgo && linuxdesktop

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxAutoUpdatePreference(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if loadLinuxAutoUpdate() {
		t.Fatal("default must be off")
	}
	if err := saveLinuxAutoUpdate(true); err != nil || !loadLinuxAutoUpdate() {
		t.Fatalf("enable failed: %v", err)
	}
	if err := saveLinuxTheme("dark"); err != nil || !loadLinuxAutoUpdate() {
		t.Fatalf("theme changed update preference: %v", err)
	}
	if err := saveLinuxAutoUpdate(false); err != nil || loadLinuxAutoUpdate() {
		t.Fatalf("disable failed: %v", err)
	}
	path, err := linuxAutoUpdatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid\n"), 0600); err != nil || loadLinuxAutoUpdate() {
		t.Fatal("invalid preference must fail closed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "unrelated")
	if err := os.WriteFile(target, []byte("on\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if loadLinuxAutoUpdate() || saveLinuxAutoUpdate(true) == nil {
		t.Fatal("symlink preference accepted")
	}
}
