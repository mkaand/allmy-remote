//go:build linux && cgo && linuxdesktop

package main

import (
	"errors"
	"testing"
)

func TestKeyringRecoveryPolicy(t *testing.T) {
	for _, tc := range []struct {
		err    error
		label  string
		prompt bool
		retry  bool
	}{
		{nil, "Retry keyring access", false, false},
		{keyringLocked, "Unlock keyring", true, true},
		{keyringMissing, "Set up default keyring", true, false},
		{keyringUnavailable, "Retry keyring access", false, true},
		{keyringCancelled, "Retry keyring access", false, false},
		{keyringInvalid, "Retry keyring access", false, false},
		{errors.New("other"), "Retry keyring access", false, false},
	} {
		_, prompt := keyringPromptAction(tc.err)
		if keyringActionLabel(tc.err) != tc.label || prompt != tc.prompt || keyringRetryAllowed(tc.err, 0) != tc.retry {
			t.Fatalf("unexpected recovery policy for %v", tc.err)
		}
		if keyringRetryAllowed(tc.err, maxKeyringRetries) {
			t.Fatal("retry limit exceeded")
		}
	}
}
