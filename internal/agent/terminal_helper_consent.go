//go:build linux || windows

package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

const maxHelperConsent = 4096

var errHelperConsent = errors.New("local elevated terminal authorization unavailable")

// Consent contains no credential or executable argument. Only the privileged
// local provisioning boundary may create this explicit opt-in record.
type helperLocalConsent struct {
	Version   int    `json:"version"`
	Enabled   bool   `json:"enabled"`
	Origin    string `json:"origin"`
	Device    string `json:"device"`
	Principal string `json:"principal"`
}

func decodeHelperConsent(raw []byte) (helperLocalConsent, error) {
	var c helperLocalConsent
	if len(raw) == 0 || len(raw) > maxHelperConsent {
		return c, errHelperConsent
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return helperLocalConsent{}, errHelperConsent
	}
	origin, err := Origin(c.Origin)
	if err != nil || origin != c.Origin || c.Version != 1 || !c.Enabled ||
		!token(c.Device, 16) || !validHelperPrincipal(c.Principal) {
		return helperLocalConsent{}, errHelperConsent
	}
	return c, nil
}

type helperLocalAuthorization struct {
	consent helperLocalConsent
	state   TerminalHelperState
	session string
}

// Recheck the protected consent, protected credential and pinned active
// physical login. A caller cannot substitute a new login after activation.
func (a helperLocalAuthorization) allowed() bool {
	if a.session == "" || !a.state.Valid() {
		return false
	}
	current, err := readNativeHelperConsent()
	if err != nil || current != a.consent {
		return false
	}
	session, err := nativeHelperSession(current.Principal)
	if err != nil || session != a.session {
		return false
	}
	state, err := nativeHelperCredential(current)
	return err == nil && state == a.state
}

func openHelperLocalAuthorization() (helperLocalAuthorization, error) {
	c, err := readNativeHelperConsent()
	if err != nil {
		return helperLocalAuthorization{}, errHelperConsent
	}
	session, err := nativeHelperSession(c.Principal)
	if err != nil || session == "" {
		return helperLocalAuthorization{}, errHelperConsent
	}
	state, err := nativeHelperCredential(c)
	if err != nil || !state.Valid() || state.Origin != c.Origin || state.Device != c.Device {
		return helperLocalAuthorization{}, errHelperConsent
	}
	a := helperLocalAuthorization{consent: c, state: state, session: session}
	if !a.allowed() {
		return helperLocalAuthorization{}, errHelperConsent
	}
	return a, nil
}

// VerifyNativeHelperAuthorization is a read-only local preflight. It returns
// no credential, registers no permission, performs no network requests and
// starts no terminal. Production runtime must still bind this gate to local
// Stop, standard-terminal consent, active indicators and native cleanup.
func VerifyNativeHelperAuthorization() error {
	_, err := openHelperLocalAuthorization()
	return err
}
