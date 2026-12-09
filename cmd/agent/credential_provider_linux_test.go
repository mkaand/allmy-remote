//go:build linux && cgo && linuxdesktop

package main

import (
	"errors"
	"testing"

	"github.com/mkaand/allmy-remote/internal/credentialbroker"
)

func TestCredentialPolicyModes(t *testing.T) {
	for _, tc := range []struct {
		value string
		mode  linuxCredentialMode
	}{
		{"migration-v1\n", modeMigration},
		{"broker-v1\n", modeBroker},
	} {
		mode, err := parseCredentialMode(tc.value)
		if err != nil || mode != tc.mode {
			t.Fatal("valid provider policy rejected")
		}
	}
	for _, value := range []string{"", "broker-v1", "keyring\n", "broker-v1\nextra"} {
		if _, err := parseCredentialMode(value); !errors.Is(err, errCredentialPolicy) {
			t.Fatal("unsafe provider policy accepted")
		}
	}
}

func TestBrokerDoesNotPromptForKeyring(t *testing.T) {
	previous := credentialMode
	defer func() { credentialMode = previous }()
	credentialMode = modeBroker
	if _, ok := keyringPromptAction(keyringLocked); ok {
		t.Fatal("broker mode prompted for legacy keyring")
	}
	if keyringActionLabel(keyringLocked) == "Unlock keyring" {
		t.Fatal("legacy unlock action shown in broker mode")
	}
	if !keyringRetryAllowed(credentialbroker.ErrUnavailable, 0) || keyringRetryAllowed(keyringLocked, 0) || keyringRetryAllowed(credentialbroker.ErrUnavailable, maxKeyringRetries) {
		t.Fatal("unexpected broker retry policy")
	}
}
