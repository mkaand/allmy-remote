//go:build linux || windows

package agent

import (
	"context"
	"encoding/json"
	"errors"
)

// ProvisionNativeHelper is a first-provisioning primitive for a trusted
// already privileged local installer, AFTER explicit elevated-terminal
// consent and independent signed installation verification. It is not
// exposed through the ordinary agent or a remote command. state must be
// the separate helper enrollment returned to the privileged installer.
// The caller must independently verify its device/origin and local user.
func ProvisionNativeHelper(ctx context.Context, state TerminalHelperState, principal string) error {
	if ctx.Err() != nil || !state.Valid() || !validHelperPrincipal(principal) {
		return errHelperConsent
	}
	c := helperLocalConsent{Version: 1, Enabled: true, Origin: state.Origin, Device: state.Device, Principal: principal}
	raw, err := json.Marshal(c)
	if err != nil {
		return errHelperConsent
	}
	if _, err := decodeHelperConsent(raw); err != nil {
		return err
	}
	session, err := nativeHelperSession(principal)
	if err != nil || session == "" {
		return errHelperConsent
	}
	// Never silently replace another enrollment. The protected consent
	// becomes visible only after credential protection has succeeded.
	return provisionNativeHelper(ctx, c, state, raw, session)
}

// RevokeNativeHelperConsent only withdraws local permission. It does not
// destroy the credential, change ordinary enrollment, or claim a native
// process has stopped. Native lifecycle and server revocation are separate.
func RevokeNativeHelperConsent() error {
	return revokeNativeHelperConsent()
}

func checkProvisionBinding(ctx context.Context, c helperLocalConsent, session string) error {
	if ctx.Err() != nil || session == "" {
		return errHelperConsent
	}
	actual, err := nativeHelperSession(c.Principal)
	if err != nil || actual != session {
		return errors.New("local helper login changed")
	}
	return nil
}
