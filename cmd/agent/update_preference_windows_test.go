package main

import (
	"crypto/rand"
	"encoding/hex"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestWindowsAutoUpdatePreference(t *testing.T) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	path := `Software\AllMyRemote-Test-` + hex.EncodeToString(id[:])
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, path)
	defer key.Close()
	if readWindowsAutoUpdate(key) {
		t.Fatal("default must be off")
	}
	if err := writeWindowsAutoUpdate(key, true); err != nil || !readWindowsAutoUpdate(key) {
		t.Fatalf("enable failed: %v", err)
	}
	if err := writeWindowsAutoUpdate(key, false); err != nil || readWindowsAutoUpdate(key) {
		t.Fatalf("disable failed: %v", err)
	}
	if err := key.SetQWordValue(autoUpdateValue, 1); err != nil || readWindowsAutoUpdate(key) {
		t.Fatal("unexpected registry type accepted")
	}
	if err := key.SetDWordValue(autoUpdateValue, 2); err != nil || readWindowsAutoUpdate(key) {
		t.Fatal("invalid preference accepted")
	}
}
