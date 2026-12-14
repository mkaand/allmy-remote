package core

import (
	"context"
	"crypto/subtle"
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
	"github.com/mkaand/allmy-remote/internal/terminal"
)

// terminalCoordinator is disabled by default and requires explicit startup
// configuration outside isolated fixtures. Records and admission share DeviceRegistry.mu.
type terminalCoordinator struct {
	auth       *Auth
	hub        *terminal.Hub
	records    map[string]*terminalRecord
	generation uint64
	workers    sync.WaitGroup
	closeOnce  sync.Once
	admission  chan struct{}
	window     time.Time
	proxied    bool
	attempts   int
	helper     *helperEnrollment // isolated fixture only
}

type terminalRecord struct {
	session       media.Session
	mode          terminal.Mode
	standard      *deviceConnection
	login         [32]byte
	deadline      time.Time
	delivered     bool
	viewerTicket  string
	approved      bool
	sessionSecret string
}

// enableIsolatedTerminal must be called before constructing Handler and before
// starting any device connections. This loopback TLS path is test-only.
func enableIsolatedTerminal(a *Auth) bool {
	if a == nil || !media.IsolatedOrigin(a.origin) {
		return false
	}
	return enableTerminal(a, false)
}

// Proxied mode requires a trusted HTTPS reverse proxy, not an external
// identity provider. The proxy must overwrite the forwarded protocol.
func enableProxiedTerminal(a *Auth) bool {
	if a == nil || !a.devices.trustedProxy.IsValid() || media.IsolatedOrigin(a.origin) {
		return false
	}
	u, err := url.Parse(a.origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return enableTerminal(a, true)
}

func enableTerminal(a *Auth, proxied bool) bool {
	if a == nil || a.devices.terminal != nil {
		return false
	}
	m := &terminalCoordinator{
		auth:      a,
		proxied:   proxied,
		hub:       terminal.NewHub(),
		records:   make(map[string]*terminalRecord),
		admission: make(chan struct{}, 8),
	}
	a.devices.terminal = m
	m.workers.Add(1)
	go m.sweep()
	return true
}

func (m *terminalCoordinator) localRequest(r *http.Request) bool {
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

func (m *terminalCoordinator) bindLocked(c *deviceConnection) bool {
	if m.generation == ^uint64(0) {
		return false
	}
	key, _, err := newToken()
	if err != nil {
		return false
	}
	m.generation++
	c.terminalGeneration = m.generation
	c.terminalKey = key
	return true
}

func (m *terminalCoordinator) loginValidLocked(ctx context.Context, hash [32]byte) bool {
	var id int
	err := m.auth.store.db.QueryRowContext(ctx, "SELECT operator_id FROM operator_sessions WHERE token_hash=? AND expires_at>?", hash[:], m.auth.now().Unix()).Scan(&id)
	return err == nil && id == 1
}

func (m *terminalCoordinator) connectionLocked(b media.Binding) *deviceConnection {
	d := m.auth.devices
	c := d.active[b.Device]
	if d.ctx.Err() != nil || c == nil || c.terminalGeneration == 0 || c.terminalGeneration != b.Generation || c.lastSeen.IsZero() || d.now().Sub(c.lastSeen) >= offlineAfter {
		return nil
	}
	return c
}

// recordConnectionLocked separates helper generations from standard agent
// generations. Elevated sessions also require a live standard device.
func (m *terminalCoordinator) recordConnectionLocked(ctx context.Context, rec *terminalRecord) *deviceConnection {
	if rec.mode == terminal.ModeElevated {
		if m.proxied || m.helper == nil || rec.standard == nil || m.auth.devices.active[rec.session.Binding.Device] != rec.standard {
			return nil
		}
		return m.helper.connectionLocked(ctx, rec.session.Binding)
	}
	return m.connectionLocked(rec.session.Binding)
}

func (m *terminalCoordinator) stopLocked(id string, rec *terminalRecord) {
	_ = m.hub.StopViewer(id, rec.session.Binding.Operator)
	rec.viewerTicket = ""
	rec.sessionSecret = ""
	delete(m.records, id)
	log.Printf("terminal ref=%s stage=record_removed", media.DiagnosticRef(id))
}

func (m *terminalCoordinator) stopAllLocked() {
	for id, rec := range m.records {
		m.stopLocked(id, rec)
	}
}

func (m *terminalCoordinator) stopLoginLocked(hash [32]byte) {
	for id, rec := range m.records {
		if rec.login == hash {
			m.stopLocked(id, rec)
		}
	}
}

func (m *terminalCoordinator) validLocked(ctx context.Context, id string, rec *terminalRecord) bool {
	if rec == nil {
		return false
	}
	reason := ""
	if ended(rec.session) {
		reason = "session_already_ended"
	} else if !m.loginValidLocked(ctx, rec.login) {
		reason = "operator_login_invalid_or_unavailable"
	} else if m.recordConnectionLocked(ctx, rec) == nil {
		reason = "device_control_unavailable"
	}
	if reason != "" {
		log.Printf("terminal ref=%s stage=coordinator_stop reason=%s", media.DiagnosticRef(id), reason)
		m.stopLocked(id, rec)
		return false
	}
	if !rec.approved && !m.auth.devices.now().Before(rec.deadline) {
		log.Printf("terminal ref=%s stage=coordinator_stop reason=consent_expired", media.DiagnosticRef(id))
		m.stopLocked(id, rec)
		return false
	}
	return true
}

func (m *terminalCoordinator) sweep() {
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

func (m *terminalCoordinator) close() {
	m.closeOnce.Do(func() {
		m.workers.Wait()
		m.auth.devices.mu.Lock()
		m.stopAllLocked()
		m.auth.devices.mu.Unlock()
		m.hub.Close()
	})
}

func (m *terminalCoordinator) offerLocked(id string, c *deviceConnection) *terminal.Offer {
	return m.offerModeLocked(id, c, terminal.ModeStandard)
}

func (m *terminalCoordinator) offerModeLocked(id string, c *deviceConnection, mode terminal.Mode) *terminal.Offer {
	ctx, cancel := context.WithTimeout(m.auth.devices.ctx, time.Second)
	defer cancel()
	for session, rec := range m.records {
		if rec.mode == mode && rec.session.Binding.Device == id && rec.session.Binding.Generation == c.terminalGeneration &&
			!rec.delivered && !rec.approved && m.validLocked(ctx, session, rec) {
			rec.delivered = true
			offer := &terminal.Offer{Session: session, ConnectionKey: c.terminalKey, SessionSecret: rec.sessionSecret}
			if mode == terminal.ModeElevated {
				offer.Mode = mode
			}
			rec.sessionSecret = ""
			return offer
		}
	}
	return nil
}

func (m *terminalCoordinator) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/terminal/request", m.guard(m.request))
	mux.HandleFunc("POST /api/v1/terminal/status", m.guard(m.sessionStatus))
	mux.HandleFunc("POST /api/v1/terminal/stop", m.guard(m.stopViewer))
	mux.HandleFunc("POST /api/v1/terminal/approve", m.guard(m.approve))
	mux.HandleFunc("POST /api/v1/terminal/agent-stop", m.guard(m.stopAgent))
	mux.HandleFunc("GET /api/v1/terminal/agent", m.guard(m.attachAgent))
	mux.HandleFunc("GET /api/v1/terminal/viewer", m.guard(m.attachViewer))
}

// Global isolated admission budget; not production abuse protection. The
// semaphore bounds simultaneous upgrades/requests, not established relay peers.
func (m *terminalCoordinator) guard(next http.HandlerFunc) http.HandlerFunc {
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

func (m *terminalCoordinator) viewerBoundary(r *http.Request) bool {
	// Application session and exact Origin are checked in operatorLocked.
	// External access-control headers grant no authority.
	return m.localRequest(r)
}

func (m *terminalCoordinator) operatorLocked(r *http.Request) ([32]byte, bool) {
	hash, ok := cookieHash(r)
	origins := r.Header.Values("Origin")
	return hash, ok && m.viewerBoundary(r) && len(origins) == 1 && origins[0] == m.auth.origin &&
		m.loginValidLocked(r.Context(), hash)
}

func (m *terminalCoordinator) agentLocked(r *http.Request, rec *terminalRecord, keyRequired bool) bool {
	if rec == nil || len(r.Header.Values("Origin")) != 0 {
		return false
	}
	if rec.mode == terminal.ModeElevated {
		return !m.proxied && m.helper != nil && m.helper.agentLocked(r, rec, keyRequired)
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
		keys := r.Header.Values("X-AllMy-Terminal-Control-Key")
		return len(keys) == 1 && len(keys[0]) == 43 && subtle.ConstantTimeCompare([]byte(keys[0]), []byte(c.terminalKey)) == 1
	}
	return true
}

type terminalInput struct {
	Session string `json:"session"`
}

func (m *terminalCoordinator) request(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Device string        `json:"device"`
		Mode   terminal.Mode `json:"mode,omitempty"`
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
	mode := terminal.ModeStandard
	var c *deviceConnection
	switch {
	case input.Mode.StandardOnly():
		c = d.active[input.Device]
		if c == nil || c.terminalGeneration == 0 || m.connectionLocked(media.Binding{Device: input.Device, Generation: c.terminalGeneration}) == nil {
			status(w, 409, "device_unavailable")
			return
		}
	case input.Mode == terminal.ModeElevated && !m.proxied && m.helper != nil:
		mode = terminal.ModeElevated
		entry := m.helper.active[input.Device]
		if entry != nil {
			c = m.helper.connectionLocked(r.Context(), media.Binding{Device: input.Device, Generation: entry.connection.terminalGeneration})
		}
		if c == nil {
			status(w, 409, "terminal_mode_unavailable")
			return
		}
	default:
		status(w, 409, "terminal_mode_unavailable")
		return
	}
	// Terminal requires an explicitly negotiated capability. Do not let an
	// ordinary desktop session imply terminal access.
	if d.media != nil && d.media.busyLocked(input.Device) {
		status(w, 409, "device_busy")
		return
	}
	for id, rec := range m.records {
		m.validLocked(r.Context(), id, rec)
	}
	secret, err := media.NewMediaSecret()
	if err != nil {
		status(w, 503, "terminal_unavailable")
		return
	}
	code := media.MediaCode(secret)
	clear(secret[:])
	s, err := m.hub.Request(media.Binding{Operator: loginID(hash), Device: input.Device, Generation: c.terminalGeneration})
	if err != nil {
		status(w, 409, "terminal_unavailable")
		return
	}
	log.Printf("terminal ref=%s stage=request_accepted", media.DiagnosticRef(s.ID))
	rec := &terminalRecord{session: s, mode: mode, login: hash, deadline: d.now().Add(media.ConsentTTL), sessionSecret: code}
	if mode == terminal.ModeElevated {
		rec.standard = d.active[input.Device]
	}
	m.records[s.ID] = rec
	response := map[string]string{"session": s.ID}
	if mode == terminal.ModeElevated {
		response["mode"] = string(mode)
	}
	if code != "" {
		response["session_secret"] = code
	}
	writeJSON(w, 201, response)
}

func (m *terminalCoordinator) sessionStatus(w http.ResponseWriter, r *http.Request) {
	var input terminalInput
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

func (m *terminalCoordinator) stopViewer(w http.ResponseWriter, r *http.Request) {
	var input terminalInput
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
		log.Printf("terminal ref=%s stage=coordinator_stop reason=viewer_stop_request", media.DiagnosticRef(input.Session))
		m.stopLocked(input.Session, rec)
	}
	status(w, 200, "ended")
}

func (m *terminalCoordinator) approve(w http.ResponseWriter, r *http.Request) {
	var input terminalInput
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
		status(w, 409, "terminal_unavailable")
		return
	}
	rec.approved, rec.viewerTicket = true, tickets.Viewer
	log.Printf("terminal ref=%s stage=approved", media.DiagnosticRef(input.Session))
	response := map[string]string{"session": input.Session, "ticket": tickets.Agent}
	if rec.mode == terminal.ModeElevated {
		response["mode"] = string(rec.mode)
	}
	writeJSON(w, 200, response)
}

func (m *terminalCoordinator) stopAgent(w http.ResponseWriter, r *http.Request) {
	var input terminalInput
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
			log.Print("terminal stage=agent_stop_record_missing")
		} else {
			log.Printf("terminal ref=%s stage=agent_stop_denied", media.DiagnosticRef(input.Session))
		}
		status(w, 403, "forbidden")
		return
	}
	log.Printf("terminal ref=%s stage=coordinator_stop reason=agent_stop_request", media.DiagnosticRef(input.Session))
	m.stopLocked(input.Session, rec)
	status(w, 200, "ended")
}

func (m *terminalCoordinator) attachAgent(w http.ResponseWriter, r *http.Request) {
	ids := r.Header.Values("X-AllMy-Terminal-Session")
	tickets := r.Header.Values("X-AllMy-Terminal-Ticket")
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
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{terminal.Protocol}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	b := rec.session.Binding
	if _, err = m.hub.AttachAgent(ids[0], b.Device, b.Generation, tickets[0], conn); err != nil {
		log.Printf("terminal ref=%s stage=agent_attachment_denied", media.DiagnosticRef(ids[0]))
		_ = conn.CloseNow()
	} else {
		log.Printf("terminal ref=%s stage=agent_attached", media.DiagnosticRef(ids[0]))
	}
}

// Browser cannot set arbitrary handshake headers. Authenticate the cookie
// and exact Origin before upgrade, then accept a bounded one-use first text
// message, and revalidate under the registry lock before transferring ownership.
func (m *terminalCoordinator) attachViewer(w http.ResponseWriter, r *http.Request) {
	d := m.auth.devices
	d.mu.Lock()
	hash, ok := m.operatorLocked(r)
	d.mu.Unlock()
	if !ok {
		status(w, 403, "forbidden")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{terminal.Protocol}, CompressionMode: websocket.CompressionDisabled})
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
		log.Printf("terminal ref=%s stage=viewer_attached", media.DiagnosticRef(input.Session))
	} else {
		log.Printf("terminal ref=%s stage=viewer_attachment_denied", media.DiagnosticRef(input.Session))
	}
}

// busyLocked retains exclusion until the hub releases the old socket pair.
func (m *terminalCoordinator) busyLocked(device string) bool {
	return m.hub.BusyDevice(device)
}
