package core

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"
)

// This isolated enrollment prototype is deliberately not registered by
// Handler or the production terminal coordinator. Credentials are volatile
// until a separately reviewed persistent store and helper installer exist.
const helperGrantPrefix = "thg1."
const helperCredentialPrefix = "th1."

type helperGrant struct {
	device, platform string
	login            [32]byte
	expires          time.Time
}

type helperEnrollment struct {
	terminal    *terminalCoordinator
	grants      map[[32]byte]helperGrant
	credentials map[string][32]byte
}

func helperTokenHash(value, prefix string) ([32]byte, bool) {
	raw, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return [32]byte{}, false
	}
	return tokenHash(raw)
}

// Only the isolated loopback TLS fixture can register this prototype.
// It cannot launch a terminal or advertise an elevated capability.
func newIsolatedHelperEnrollment(m *terminalCoordinator) *helperEnrollment {
	if m == nil || m.proxied {
		return nil
	}
	return &helperEnrollment{
		terminal: m, grants: make(map[[32]byte]helperGrant),
		credentials: make(map[string][32]byte),
	}
}

func (h *helperEnrollment) register(mux *http.ServeMux) {
	m := h.terminal
	mux.HandleFunc("POST /api/v1/terminal/helper/grant", m.guard(h.issue))
	mux.HandleFunc("POST /api/v1/terminal/helper/enroll", m.guard(h.enroll))
	mux.HandleFunc("POST /api/v1/terminal/helper/verify", m.guard(h.verify))
	mux.HandleFunc("POST /api/v1/terminal/helper/revoke", m.guard(h.revoke))
}

// All enrollment state is serialized under DeviceRegistry.mu, including
// the device revocation and operator-login checks.
func (h *helperEnrollment) platform(ctx context.Context, device string) string {
	var platform string
	err := h.terminal.auth.store.db.QueryRowContext(ctx,
		"SELECT platform FROM devices WHERE id=? AND revoked_at IS NULL AND platform IN ('windows','linux')", device).Scan(&platform)
	if err != nil {
		return ""
	}
	return platform
}

func (h *helperEnrollment) issue(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Device string `json:"device"`
	}
	if !decodeRequest(w, r, &input) {
		return
	}
	m := h.terminal
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	login, ok := m.operatorLocked(r)
	if !ok {
		status(w, 403, "forbidden")
		return
	}
	platform := h.platform(r.Context(), input.Device)
	if platform == "" {
		status(w, 409, "device_unavailable")
		return
	}
	if _, exists := h.credentials[input.Device]; exists {
		status(w, 409, "helper_already_enrolled")
		return
	}
	now := d.now()
	for hash, grant := range h.grants {
		if !now.Before(grant.expires) || !m.loginValidLocked(r.Context(), grant.login) {
			delete(h.grants, hash)
		} else if grant.device == input.Device {
			status(w, 409, "helper_grant_pending")
			return
		}
	}
	if len(h.grants) >= maxGrants || len(h.credentials) >= maxDevices {
		status(w, 409, "helper_limit")
		return
	}
	token, hash, err := newToken()
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	expiry := now.Add(grantTTL)
	h.grants[hash] = helperGrant{device: input.Device, platform: platform, login: login, expires: expiry}
	writeJSON(w, 201, map[string]any{"grant": helperGrantPrefix + token, "expires_at": expiry.Unix()})
}

func helperNativeRequest(r *http.Request) bool {
	return len(r.Header.Values("Origin")) == 0 && len(r.Header.Values("Cookie")) == 0
}

func (h *helperEnrollment) enroll(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Grant    string `json:"grant"`
		Platform string `json:"platform"`
	}
	if !decodeRequest(w, r, &input) {
		return
	}
	if !helperNativeRequest(r) || len(r.Header.Values("Authorization")) != 0 {
		status(w, 403, "forbidden")
		return
	}
	hash, valid := helperTokenHash(input.Grant, helperGrantPrefix)
	m := h.terminal
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	grant, exists := h.grants[hash]
	if !valid || !exists || input.Platform != grant.platform {
		status(w, 403, "forbidden")
		return
	}
	if !d.now().Before(grant.expires) || !m.loginValidLocked(r.Context(), grant.login) ||
		h.platform(r.Context(), grant.device) != grant.platform {
		delete(h.grants, hash)
		status(w, 403, "forbidden")
		return
	}
	if _, exists := h.credentials[grant.device]; exists || len(h.credentials) >= maxDevices {
		delete(h.grants, hash)
		status(w, 409, "helper_unavailable")
		return
	}
	token, credentialHash, err := newToken()
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	delete(h.grants, hash)
	h.credentials[grant.device] = credentialHash
	writeJSON(w, 201, map[string]string{"device": grant.device, "credential": helperCredentialPrefix + token})
}

func (h *helperEnrollment) verify(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Device string `json:"device"`
	}
	if !decodeRequest(w, r, &input) {
		return
	}
	values := r.Header.Values("Authorization")
	if !helperNativeRequest(r) || len(values) != 1 {
		status(w, 403, "forbidden")
		return
	}
	token, bearer := strings.CutPrefix(values[0], "Bearer ")
	hash, valid := helperTokenHash(token, helperCredentialPrefix)
	d := h.terminal.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	expected, exists := h.credentials[input.Device]
	if !bearer || !valid || !exists || subtle.ConstantTimeCompare(hash[:], expected[:]) != 1 || h.platform(r.Context(), input.Device) == "" {
		status(w, 403, "forbidden")
		return
	}
	status(w, 200, "authenticated")
}

func (h *helperEnrollment) revoke(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Device string `json:"device"`
	}
	if !decodeRequest(w, r, &input) {
		return
	}
	m := h.terminal
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := m.operatorLocked(r); !ok {
		status(w, 403, "forbidden")
		return
	}
	delete(h.credentials, input.Device)
	for hash, grant := range h.grants {
		if grant.device == input.Device {
			delete(h.grants, hash)
		}
	}
	status(w, 200, "revoked")
}
