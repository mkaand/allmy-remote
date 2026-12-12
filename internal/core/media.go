package core

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/media"
)

// mediaCoordinator is disabled by default. It is installed only in an isolated
// TLS harness or by explicit trusted-proxy opt-in. Mutable records are protected by
// DeviceRegistry.mu, including authentication mutation and session admission.
type mediaCoordinator struct {
	auth       *Auth
	hub        *media.Hub
	records    map[string]*mediaRecord
	generation uint64
	workers    sync.WaitGroup
	closeOnce  sync.Once
	admission  chan struct{}
	window     time.Time
	proxied    bool
	attempts   int
}

type mediaRecord struct {
	session       media.Session
	login         [32]byte
	deadline      time.Time
	delivered     bool
	viewerTicket  string
	approved      bool
	secure        bool
	sessionSecret string
}

// enableIsolatedMedia must be called before constructing Handler and before
// starting any device connections. No configuration or production route enables it.
func enableIsolatedMedia(a *Auth) bool {
	if a == nil || !media.IsolatedOrigin(a.origin) {
		return false
	}
	return enableMedia(a, false)
}

// Proxied mode requires a trusted HTTPS reverse proxy, not an external
// identity provider. The proxy must overwrite the forwarded protocol.
func enableProxiedMedia(a *Auth) bool {
	if a == nil || !a.devices.trustedProxy.IsValid() || media.IsolatedOrigin(a.origin) {
		return false
	}
	u, err := url.Parse(a.origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return enableMedia(a, true)
}

func enableMedia(a *Auth, proxied bool) bool {
	if a == nil || a.devices.media != nil {
		return false
	}
	m := &mediaCoordinator{
		auth:      a,
		proxied:   proxied,
		hub:       media.NewHub(),
		records:   make(map[string]*mediaRecord),
		admission: make(chan struct{}, 8),
	}
	a.devices.media = m
	m.workers.Add(1)
	go m.sweep()
	return true
}

func (m *mediaCoordinator) localRequest(r *http.Request) bool {
	u, err := url.Parse(m.auth.origin)
	if err != nil || r.Host != u.Host || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return false
	}
	if m.proxied {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		proto := r.Header.Values("X-Forwarded-Proto")
		return err == nil && peer.Addr().Zone() == "" &&
			peer.Addr().Unmap() == m.auth.devices.trustedProxy &&
			len(proto) == 1 && proto[0] == "https"
	}
	host, _, splitErr := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return splitErr == nil && ip != nil && ip.IsLoopback() && r.TLS != nil
}

func (m *mediaCoordinator) bindLocked(c *deviceConnection) bool {
	if m.generation == ^uint64(0) {
		return false
	}
	key, _, err := newToken()
	if err != nil {
		return false
	}
	m.generation++
	c.generation = m.generation
	c.mediaKey = key
	return true
}

func loginID(hash [32]byte) string {
	return base64.RawURLEncoding.EncodeToString(hash[:])
}

func (m *mediaCoordinator) loginValidLocked(ctx context.Context, hash [32]byte) bool {
	var id int
	err := m.auth.store.db.QueryRowContext(ctx, "SELECT operator_id FROM operator_sessions WHERE token_hash=? AND expires_at>?", hash[:], m.auth.now().Unix()).Scan(&id)
	return err == nil && id == 1
}

func (m *mediaCoordinator) connectionLocked(b media.Binding) *deviceConnection {
	d := m.auth.devices
	c := d.active[b.Device]
	if d.ctx.Err() != nil || c == nil || c.generation == 0 || c.generation != b.Generation || c.lastSeen.IsZero() || d.now().Sub(c.lastSeen) >= offlineAfter {
		return nil
	}
	return c
}

func ended(s media.Session) bool {
	select {
	case <-s.Done:
		return true
	default:
		return false
	}
}

func (m *mediaCoordinator) stopLocked(id string, rec *mediaRecord) {
	_ = m.hub.StopViewer(id, rec.session.Binding.Operator)
	rec.viewerTicket = ""
	rec.sessionSecret = ""
	delete(m.records, id)
	log.Printf("media ref=%s stage=record_removed", media.DiagnosticRef(id))
}

func (m *mediaCoordinator) stopAllLocked() {
	for id, rec := range m.records {
		m.stopLocked(id, rec)
	}
}

func (m *mediaCoordinator) stopLoginLocked(hash [32]byte) {
	for id, rec := range m.records {
		if rec.login == hash {
			m.stopLocked(id, rec)
		}
	}
}

func (m *mediaCoordinator) validLocked(ctx context.Context, id string, rec *mediaRecord) bool {
	if rec == nil {
		return false
	}
	reason := ""
	if ended(rec.session) {
		reason = "session_already_ended"
	} else if !m.loginValidLocked(ctx, rec.login) {
		reason = "operator_login_invalid_or_unavailable"
	} else if m.connectionLocked(rec.session.Binding) == nil {
		reason = "device_control_unavailable"
	}
	if reason != "" {
		log.Printf("media ref=%s stage=coordinator_stop reason=%s", media.DiagnosticRef(id), reason)
		m.stopLocked(id, rec)
		return false
	}
	if !rec.approved && !m.auth.devices.now().Before(rec.deadline) {
		log.Printf("media ref=%s stage=coordinator_stop reason=consent_expired", media.DiagnosticRef(id))
		m.stopLocked(id, rec)
		return false
	}
	return true
}

func (m *mediaCoordinator) sweep() {
	defer m.workers.Done()
	d := m.auth.devices
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
			d.mu.Lock()
			ctx, cancel := context.WithTimeout(d.ctx, time.Second)
			for id, rec := range m.records {
				m.validLocked(ctx, id, rec)
			}
			cancel()
			d.mu.Unlock()
		}
	}
}

func (m *mediaCoordinator) close() {
	m.closeOnce.Do(func() {
		m.workers.Wait()
		m.auth.devices.mu.Lock()
		m.stopAllLocked()
		m.auth.devices.mu.Unlock()
		m.hub.Close()
	})
}

func (m *mediaCoordinator) offerLocked(id string, c *deviceConnection) *media.Offer {
	ctx, cancel := context.WithTimeout(m.auth.devices.ctx, time.Second)
	defer cancel()
	for session, rec := range m.records {
		if rec.session.Binding.Device == id && rec.session.Binding.Generation == c.generation &&
			!rec.delivered && !rec.approved && m.validLocked(ctx, session, rec) {
			rec.delivered = true
			offer := &media.Offer{Session: session, ConnectionKey: c.mediaKey, Secure: rec.secure, SessionSecret: rec.sessionSecret}
			rec.sessionSecret = ""
			return offer
		}
	}
	return nil
}

func (m *mediaCoordinator) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/media/request", m.guard(m.request))
	mux.HandleFunc("POST /api/v1/media/status", m.guard(m.sessionStatus))
	mux.HandleFunc("POST /api/v1/media/stop", m.guard(m.stopViewer))
	mux.HandleFunc("POST /api/v1/media/approve", m.guard(m.approve))
	mux.HandleFunc("POST /api/v1/media/agent-stop", m.guard(m.stopAgent))
	mux.HandleFunc("GET /api/v1/media/agent", m.guard(m.attachAgent))
	mux.HandleFunc("GET /api/v1/media/viewer", m.guard(m.attachViewer))
}

// Global isolated admission budget; not production abuse protection. The
// semaphore bounds simultaneous upgrades/requests, not established relay peers.
func (m *mediaCoordinator) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !m.localRequest(r) {
			status(w, 403, "forbidden")
			return
		}
		select {
		case m.admission <- struct{}{}:
			defer func() { <-m.admission }()
		default:
			status(w, 429, "rate_limited")
			return
		}
		d := m.auth.devices
		d.mu.Lock()
		now := time.Now()
		if m.window.IsZero() || now.Sub(m.window) >= time.Second {
			m.window, m.attempts = now, 0
		}
		ok := d.ctx.Err() == nil && m.attempts < 32
		if ok {
			m.attempts++
		}
		d.mu.Unlock()
		if !ok {
			status(w, 429, "rate_limited")
			return
		}
		next(w, r)
	}
}

func (m *mediaCoordinator) viewerBoundary(r *http.Request) bool {
	// Application session and exact Origin are checked in operatorLocked.
	// External access-control headers grant no authority.
	return m.localRequest(r)
}

func (m *mediaCoordinator) operatorLocked(r *http.Request) ([32]byte, bool) {
	hash, ok := cookieHash(r)
	origins := r.Header.Values("Origin")
	return hash, ok && m.viewerBoundary(r) && len(origins) == 1 && origins[0] == m.auth.origin &&
		m.loginValidLocked(r.Context(), hash)
}

func (m *mediaCoordinator) agentLocked(r *http.Request, rec *mediaRecord, keyRequired bool) bool {
	if rec == nil || len(r.Header.Values("Origin")) != 0 {
		return false
	}
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return false
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	hash, valid := tokenHash(token)
	if !ok || !valid {
		return false
	}
	var id string
	err := m.auth.store.db.QueryRowContext(r.Context(), "SELECT id FROM devices WHERE credential_hash=? AND revoked_at IS NULL AND platform IN ('windows','linux')", hash[:]).Scan(&id)
	c := m.connectionLocked(rec.session.Binding)
	if err != nil || id != rec.session.Binding.Device || c == nil {
		return false
	}
	if keyRequired {
		keys := r.Header.Values("X-AllMy-Control-Key")
		return len(keys) == 1 && len(keys[0]) == 43 && subtle.ConstantTimeCompare([]byte(keys[0]), []byte(c.mediaKey)) == 1
	}
	return true
}

type mediaInput struct {
	Session string `json:"session"`
}

func (m *mediaCoordinator) request(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Device string `json:"device"`
		Secure bool   `json:"secure,omitempty"`
	}
	if !decodeRequest(w, r, &input) {
		return
	}
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	hash, ok := m.operatorLocked(r)
	if !ok {
		status(w, 403, "forbidden")
		return
	}
	c := d.active[input.Device]
	if c == nil || c.generation == 0 || m.connectionLocked(media.Binding{Device: input.Device, Generation: c.generation}) == nil {
		status(w, 409, "device_unavailable")
		return
	}
	if d.terminal != nil && d.terminal.busyLocked(input.Device) {
		status(w, 409, "device_busy")
		return
	}
	if (m.proxied || c.secureOnly) && !input.Secure {
		status(w, 403, "secure_media_required")
		return
	}
	for id, rec := range m.records {
		m.validLocked(r.Context(), id, rec)
	}
	request := m.hub.Request
	if input.Secure {
		request = m.hub.RequestSecure
	}
	var code string
	if c.automatic {
		secret, err := media.NewMediaSecret()
		if err != nil {
			status(w, 503, "media_unavailable")
			return
		}
		code = media.MediaCode(secret)
		clear(secret[:])
	}
	s, err := request(media.Binding{Operator: loginID(hash), Device: input.Device, Generation: c.generation})
	if err != nil {
		status(w, 409, "media_unavailable")
		return
	}
	log.Printf("media ref=%s stage=request_accepted", media.DiagnosticRef(s.ID))
	m.records[s.ID] = &mediaRecord{session: s, login: hash, deadline: d.now().Add(media.ConsentTTL), secure: input.Secure, sessionSecret: code}
	response := map[string]string{"session": s.ID}
	if code != "" {
		response["session_secret"] = code
	}
	writeJSON(w, 201, response)
}

func (m *mediaCoordinator) sessionStatus(w http.ResponseWriter, r *http.Request) {
	var input mediaInput
	if !decodeRequest(w, r, &input) {
		return
	}
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	hash, ok := m.operatorLocked(r)
	rec := m.records[input.Session]
	if !ok || rec == nil || rec.login != hash || !m.validLocked(r.Context(), input.Session, rec) {
		status(w, 403, "forbidden")
		return
	}
	state := "requested"
	if rec.approved {
		state = "attaching"
	}
	select {
	case <-rec.session.Ready:
		state = "active"
	default:
	}
	// Transfer once; a lost response requires a fresh consent session.
	ticket := rec.viewerTicket
	rec.viewerTicket = ""
	writeJSON(w, 200, struct {
		State  string `json:"state"`
		Ticket string `json:"ticket,omitempty"`
	}{state, ticket})
}

func (m *mediaCoordinator) stopViewer(w http.ResponseWriter, r *http.Request) {
	var input mediaInput
	if !decodeRequest(w, r, &input) {
		return
	}
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	hash, ok := m.operatorLocked(r)
	rec := m.records[input.Session]
	if !ok || (rec != nil && rec.login != hash) {
		status(w, 403, "forbidden")
		return
	}
	if rec != nil {
		log.Printf("media ref=%s stage=coordinator_stop reason=viewer_stop_request", media.DiagnosticRef(input.Session))
		m.stopLocked(input.Session, rec)
	}
	status(w, 200, "ended")
}

func (m *mediaCoordinator) approve(w http.ResponseWriter, r *http.Request) {
	var input mediaInput
	if !decodeRequest(w, r, &input) {
		return
	}
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := m.records[input.Session]
	if !m.agentLocked(r, rec, true) || !m.validLocked(r.Context(), input.Session, rec) || !rec.delivered || rec.approved {
		status(w, 403, "forbidden")
		return
	}
	b := rec.session.Binding
	tickets, err := m.hub.Approve(input.Session, b.Device, b.Generation)
	if err != nil {
		status(w, 409, "media_unavailable")
		return
	}
	rec.approved, rec.viewerTicket = true, tickets.Viewer
	log.Printf("media ref=%s stage=approved", media.DiagnosticRef(input.Session))
	writeJSON(w, 200, map[string]string{"session": input.Session, "ticket": tickets.Agent})
}

func (m *mediaCoordinator) stopAgent(w http.ResponseWriter, r *http.Request) {
	var input mediaInput
	if !decodeRequest(w, r, &input) {
		return
	}
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := m.records[input.Session]
	if !m.agentLocked(r, rec, true) {
		// No change to auth semantics. Distinguish missing record from denial.
		if rec == nil {
			log.Print("media stage=agent_stop_record_missing")
		} else {
			log.Printf("media ref=%s stage=agent_stop_denied", media.DiagnosticRef(input.Session))
		}
		status(w, 403, "forbidden")
		return
	}
	log.Printf("media ref=%s stage=coordinator_stop reason=agent_stop_request", media.DiagnosticRef(input.Session))
	m.stopLocked(input.Session, rec)
	status(w, 200, "ended")
}

func (m *mediaCoordinator) attachAgent(w http.ResponseWriter, r *http.Request) {
	ids := r.Header.Values("X-AllMy-Media-Session")
	tickets := r.Header.Values("X-AllMy-Media-Ticket")
	if len(ids) != 1 || len(tickets) != 1 || len(ids[0]) != 43 || len(tickets[0]) != 43 {
		status(w, 403, "forbidden")
		return
	}
	d := m.auth.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := m.records[ids[0]]
	if !m.agentLocked(r, rec, false) || !m.validLocked(r.Context(), ids[0], rec) || !rec.approved {
		status(w, 403, "forbidden")
		return
	}
	protocol := media.Protocol
	if rec.secure {
		protocol = media.SecureProtocol
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	b := rec.session.Binding
	if _, err = m.hub.AttachAgent(ids[0], b.Device, b.Generation, tickets[0], conn); err != nil {
		log.Printf("media ref=%s stage=agent_attachment_denied", media.DiagnosticRef(ids[0]))
		_ = conn.CloseNow()
	} else {
		log.Printf("media ref=%s stage=agent_attached", media.DiagnosticRef(ids[0]))
	}
}

// Browser cannot set arbitrary handshake headers. Authenticate the cookie
// and exact Origin before upgrade, then accept a bounded one-use first text
// message, and revalidate under the registry lock before transferring ownership.
func (m *mediaCoordinator) attachViewer(w http.ResponseWriter, r *http.Request) {
	d := m.auth.devices
	d.mu.Lock()
	hash, ok := m.operatorLocked(r)
	d.mu.Unlock()
	if !ok {
		status(w, 403, "forbidden")
		return
	}
	protocols := []string{media.SecureProtocol}
	if !m.proxied {
		protocols = append(protocols, media.Protocol)
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: protocols, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	owned := false
	defer func() {
		if !owned {
			_ = conn.CloseNow()
		}
	}()
	conn.SetReadLimit(256)
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
	defer cancel()
	kind, data, err := conn.Read(ctx)
	var input struct {
		Session string `json:"session"`
		Ticket  string `json:"ticket"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err != nil || kind != websocket.MessageText || decoder.Decode(&input) != nil ||
		decoder.Decode(new(any)) != io.EOF || len(input.Session) != 43 || len(input.Ticket) != 43 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := m.records[input.Session]
	if rec == nil || rec.login != hash || !m.validLocked(ctx, input.Session, rec) || !rec.approved {
		return
	}
	if _, err := m.hub.AttachViewer(input.Session, loginID(hash), input.Ticket, conn); err == nil {
		owned = true
		log.Printf("media ref=%s stage=viewer_attached", media.DiagnosticRef(input.Session))
	} else {
		log.Printf("media ref=%s stage=viewer_attachment_denied", media.DiagnosticRef(input.Session))
	}
}

func (m *mediaCoordinator) busyLocked(device string) bool {
	for _, rec := range m.records {
		if rec.session.Binding.Device == device && !ended(rec.session) {
			return true
		}
	}
	return false
}
