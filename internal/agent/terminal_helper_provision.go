//go:build linux || windows

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"runtime"

	"github.com/mkaand/allmy-remote/internal/media"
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

// EnrollNativeIsolatedHelper is called only by the independently verified
// privileged installation entry after explicit local consent. The expected
// ordinary device and current physical login are bound before consuming a
// grant. There is no public-origin enrollment through this entry.
func EnrollNativeIsolatedHelper(ctx context.Context, origin, device, grant, principal string, base *http.Client) error {
	if ctx.Err() != nil || base == nil || !media.IsolatedOrigin(origin) || !token(device, 16) ||
		!helperToken(grant, "thg1.") || !validHelperPrincipal(principal) {
		return errHelperConsent
	}
	canonical, err := Origin(origin)
	if err != nil || canonical != origin {
		return errHelperConsent
	}
	c := helperLocalConsent{Version: 1, Enabled: true, Origin: origin, Device: device, Principal: principal}
	raw, err := json.Marshal(c)
	if err != nil {
		return errHelperConsent
	}
	session, err := nativeHelperSession(principal)
	if err != nil || session == "" || nativeHelperProvisionAvailable() != nil {
		return errHelperConsent
	}
	if err := checkProvisionBinding(ctx, c, session); err != nil {
		return err
	}
	state, err := enrollTerminalHelper(ctx, origin, grant, runtime.GOOS, device, base)
	if err != nil {
		return err
	}
	// Do not silently repeat enrollment or replace an existing protected
	// credential. If the remote credential was issued but local commit
	// fails, an operator must explicitly revoke it before retrying.
	if err := checkProvisionBinding(ctx, c, session); err != nil {
		return errors.New("helper enrollment requires operator recovery")
	}
	if err := state.Verify(ctx, base); err != nil {
		return errors.New("helper enrollment requires operator recovery")
	}
	if err := provisionNativeHelper(ctx, c, state, raw, session); err != nil {
		return errors.New("helper enrollment requires operator recovery")
	}
	return nil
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
