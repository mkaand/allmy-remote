package main

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/mkaand/allmy-remote/internal/agent"
	"golang.org/x/sys/windows/registry"
)

const terminalPreferenceValue = "RemoteTerminalEnrollment"

func terminalEnrollmentValue(state agent.State) string {
	sum := sha256.Sum256([]byte(state.Origin + "\n" + state.ID))
	return fmt.Sprintf("terminal-v1:%x", sum)
}

func readWindowsTerminal(key registry.Key, state agent.State) bool {
	if !state.Valid() {
		return false
	}
	value, typ, err := key.GetStringValue(terminalPreferenceValue)
	return err == nil && typ == registry.SZ && value == terminalEnrollmentValue(state)
}

func writeWindowsTerminal(key registry.Key, state agent.State, enabled bool) error {
	if !enabled {
		return key.SetStringValue(terminalPreferenceValue, "")
	}
	if !state.Valid() {
		return errors.New("valid enrollment required")
	}
	return key.SetStringValue(terminalPreferenceValue, terminalEnrollmentValue(state))
}

func loadWindowsTerminal(state agent.State) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, preferenceKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	return readWindowsTerminal(k, state)
}

func saveWindowsTerminal(state agent.State, enabled bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, preferenceKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return writeWindowsTerminal(k, state, enabled)
}
