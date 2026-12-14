package core

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

// The isolated enrollment prototype is not registered by Handler or the
// production terminal coordinator. Schema 6 provides separate hash storage;
// migration alone never authorizes or activates the helper.
const helperGrantPrefix = "thg1."
const helperCredentialPrefix = "th1."

type helperGrant struct {
	device, platform string
	login            [32]byte
	expires          time.Time
}

type helperEnrollment struct {
	terminal *terminalCoordinator
	grants   map[[32]byte]helperGrant
	active   map[string]*helperConnection
}

// Schema 6 creates this table in the explicit offline migration or a fresh
// database. Only the isolated TLS fixture may use the enrollment routes.
const helperCredentialTable = "CREATE TABLE terminal_helper_credentials (device_id TEXT PRIMARY KEY NOT NULL REFERENCES devices(id) ON DELETE CASCADE, credential_hash BLOB UNIQUE NOT NULL CHECK(length(credential_hash)=32))"

func (h *helperEnrollment) credential(ctx context.Context, device string) ([32]byte, bool, error) {
	var hash [32]byte
	var raw []byte
	err := h.terminal.auth.store.db.QueryRowContext(ctx,
		"SELECT credential_hash FROM terminal_helper_credentials WHERE device_id=?", device).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return hash, false, nil
	}
	if err != nil {
		return hash, false, err
	}
	if len(raw) != len(hash) {
		return hash, false, errors.New("invalid helper credential hash")
	}
	copy(hash[:], raw)
	return hash, true, nil
}

func (h *helperEnrollment) credentialCount(ctx context.Context) (int, error) {
	var count int
	err := h.terminal.auth.store.db.QueryRowContext(ctx,
		"SELECT count(*) FROM terminal_helper_credentials AS h JOIN devices AS d ON d.id=h.device_id WHERE d.revoked_at IS NULL").Scan(&count)
	return count, err
}

func (h *helperEnrollment) insertCredential(ctx context.Context, device string, hash [32]byte) error {
	_, err := h.terminal.auth.store.db.ExecContext(ctx,
		"INSERT INTO terminal_helper_credentials(device_id,credential_hash) VALUES(?,?)", device, hash[:])
	return err
}

func (h *helperEnrollment) deleteCredential(ctx context.Context, device string) error {
	_, err := h.terminal.auth.store.db.ExecContext(ctx,
		"DELETE FROM terminal_helper_credentials WHERE device_id=?", device)
	return err
}

func helperTokenHash(value, prefix string) ([32]byte, bool) {
	raw, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return [32]byte{}, false
	}
	return tokenHash(raw)
}

// Only the isolated loopback TLS fixture can register this prototype.
// No proxied coordinator may register its routes or advertise its capability.
func newIsolatedHelperEnrollment(m *terminalCoordinator) *helperEnrollment {
	if m == nil || m.proxied {
		return nil
	}
	return &helperEnrollment{
		terminal: m, grants: make(map[[32]byte]helperGrant), active: make(map[string]*helperConnection),
	}
}

func (h *helperEnrollment) register(mux *http.ServeMux) {
	m := h.terminal
	if m == nil || m.proxied {
		return
	}
	// Only called by the isolated TLS fixture, never by Handler.
	m.helper = h
	mux.HandleFunc("GET /api/v1/terminal/helper/channel", h.channel)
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
	_, exists, err := h.credential(r.Context(), input.Device)
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	if exists {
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
	count, err := h.credentialCount(r.Context())
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	if len(h.grants) >= maxGrants || count >= maxDevices {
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
		Device   string `json:"device,omitempty"`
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
	if !valid || !exists || input.Platform != grant.platform || (input.Device != "" && input.Device != grant.device) {
		status(w, 403, "forbidden")
		return
	}
	if !d.now().Before(grant.expires) || !m.loginValidLocked(r.Context(), grant.login) ||
		h.platform(r.Context(), grant.device) != grant.platform {
		delete(h.grants, hash)
		status(w, 403, "forbidden")
		return
	}
	_, exists, err := h.credential(r.Context(), grant.device)
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	count, err := h.credentialCount(r.Context())
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	if exists || count >= maxDevices {
		delete(h.grants, hash)
		status(w, 409, "helper_unavailable")
		return
	}
	token, credentialHash, err := newToken()
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	// Consume the grant only after the credential has been persisted.
	if err := h.insertCredential(r.Context(), grant.device, credentialHash); err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	delete(h.grants, hash)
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
	expected, exists, err := h.credential(r.Context(), input.Device)
	if err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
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
	if err := h.deleteCredential(r.Context(), input.Device); err != nil {
		status(w, 503, "helper_unavailable")
		return
	}
	if entry := h.active[input.Device]; entry != nil {
		entry.connection.cancel()
		m.hub.StopConnection(input.Device, entry.connection.terminalGeneration)
	}
	for hash, grant := range h.grants {
		if grant.device == input.Device {
			delete(h.grants, hash)
		}
	}
	status(w, 200, "revoked")
}
