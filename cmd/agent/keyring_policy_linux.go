//go:build linux && cgo && linuxdesktop

package main

import "errors"

const maxKeyringRetries = 12

func keyringPromptAction(err error) (keyringStatus, bool) {
	var status keyringStatus
	if errors.As(err, &status) && (status == keyringLocked || status == keyringMissing) {
		return status, true
	}
	return keyringReady, false
}

func keyringActionLabel(err error) string {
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
	return retries < maxKeyringRetries && (errors.Is(err, keyringLocked) || errors.Is(err, keyringUnavailable))
}
