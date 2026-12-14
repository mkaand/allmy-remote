//go:build linux && cgo && linuxdesktop

package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/mkaand/allmy-remote/internal/agent"
)

func TestLinuxTerminalEnrollmentPreference(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	state := agent.State{
		Origin:     "https://example.com",
		ID:         base64.RawURLEncoding.EncodeToString(make([]byte, 16)),
		Credential: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
	}
	if linuxTerminalEnabled(state) {
		t.Fatal("default permission must be off")
	}
	if err := setLinuxTerminal(state, true); err != nil || !linuxTerminalEnabled(state) {
		t.Fatalf("enable failed: %v", err)
	}
	other := state
	other.Origin = "https://other.example.com"
	if linuxTerminalEnabled(other) || linuxTerminalEnabled(agent.State{}) {
		t.Fatal("permission inherited across enrollment")
	}
	if err := saveLinuxAutoUpdate(true); err != nil || !linuxTerminalEnabled(state) {
		t.Fatal("unrelated preference changed permission")
	}
	if err := setLinuxTerminal(state, false); err != nil || linuxTerminalEnabled(state) {
		t.Fatalf("disable failed: %v", err)
	}
	path, err := linuxTerminalPath()
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "unrelated")
	if err := os.WriteFile(target, []byte(linuxTerminalValue(state)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if linuxTerminalEnabled(state) || setLinuxTerminal(state, true) == nil {
		t.Fatal("symlink permission accepted")
	}
}
