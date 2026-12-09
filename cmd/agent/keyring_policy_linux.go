//go:build linux && cgo && linuxdesktop

package main

import (
	"errors"

	"github.com/mkaand/allmy-remote/internal/credentialbroker"
)

const maxKeyringRetries = 12

func keyringPromptAction(err error) (keyringStatus, bool) {
	if credentialMode != modeKeyring {
		return keyringReady, false
	}
	var status keyringStatus
	if errors.As(err, &status) && (status == keyringLocked || status == keyringMissing) {
		return status, true
	}
	return keyringReady, false
}

func keyringActionLabel(err error) string {
	if credentialMode == modeBroker {
		return "Retry secure storage"
	}
	action, _ := keyringPromptAction(err)
	switch action {
	case keyringLocked:
		return "Unlock keyring"
	case keyringMissing:
		return "Set up default keyring"
	default:
		return "Retry keyring access"
	}
}

func keyringRetryAllowed(err error, retries int) bool {
	if credentialMode == modeBroker {
		return retries < maxKeyringRetries && errors.Is(err, credentialbroker.ErrUnavailable)
	}
	return retries < maxKeyringRetries && (errors.Is(err, keyringLocked) || errors.Is(err, keyringUnavailable))
}
