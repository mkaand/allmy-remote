package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/mkaand/allmy-remote/internal/agent"
	"golang.org/x/sys/windows/registry"
)

func TestWindowsTerminalEnrollmentPreference(t *testing.T) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	path := "Software\\AllMyRemote-Terminal-Test-" + hex.EncodeToString(id[:])
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, path)
	defer k.Close()
	state := agent.State{
		Origin:     "https://example.com",
		ID:         base64.RawURLEncoding.EncodeToString(id[:]),
		Credential: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
	}
	if readWindowsTerminal(k, state) {
		t.Fatal("default permission is not off")
	}
	if err := writeWindowsTerminal(k, state, true); err != nil || !readWindowsTerminal(k, state) {
		t.Fatalf("enable failed: %v", err)
	}
	other := state
	other.Origin = "https://other.example.com"
	if readWindowsTerminal(k, other) || readWindowsTerminal(k, agent.State{}) {
		t.Fatal("permission inherited across enrollment")
	}
	if err := writeWindowsTerminal(k, state, false); err != nil || readWindowsTerminal(k, state) {
		t.Fatalf("disable failed: %v", err)
	}
	if err := k.SetDWordValue(terminalPreferenceValue, 1); err != nil || readWindowsTerminal(k, state) {
		t.Fatal("invalid registry type accepted")
	}
}
