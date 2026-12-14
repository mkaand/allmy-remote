package core

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/media"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

// All fields are accessed under DeviceRegistry.mu. The helper has a
// separate authenticated control generation; it cannot replace telemetry.
type helperConnection struct {
	connection *deviceConnection
	standard   *deviceConnection
	hash       [32]byte
}

func helperBearer(r *http.Request) ([32]byte, bool) {
	values := r.Header.Values("Authorization")
	if !helperNativeRequest(r) || len(values) != 1 {
		return [32]byte{}, false
	}
	value, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok {
		return [32]byte{}, false
	}
	return helperTokenHash(value, helperCredentialPrefix)
}

func (h *helperEnrollment) connectionLocked(ctx context.Context, b media.Binding) *deviceConnection {
	d := h.terminal.auth.devices
	entry := h.active[b.Device]
	standard := d.active[b.Device]
	if d.ctx.Err() != nil || entry == nil || standard == nil || entry.standard != standard || standard.terminalGeneration == 0 || standard.lastSeen.IsZero() ||
		d.now().Sub(standard.lastSeen) >= offlineAfter {
		return nil
	}
	c := entry.connection
	if c.terminalGeneration == 0 || c.terminalGeneration != b.Generation ||
		c.lastSeen.IsZero() || d.now().Sub(c.lastSeen) >= offlineAfter {
		return nil
	}
	hash, exists, err := h.credential(ctx, b.Device)
	if err != nil || !exists || subtle.ConstantTimeCompare(hash[:], entry.hash[:]) != 1 || h.platform(ctx, b.Device) == "" {
		return nil
	}
	return c
}

func (h *helperEnrollment) agentLocked(r *http.Request, rec *terminalRecord, keyRequired bool) bool {
	hash, ok := helperBearer(r)
	if !ok {
		return false
	}
	b := rec.session.Binding
	c := h.terminal.recordConnectionLocked(r.Context(), rec)
	entry := h.active[b.Device]
	if c == nil || entry == nil || subtle.ConstantTimeCompare(hash[:], entry.hash[:]) != 1 {
		return false
	}
	if keyRequired {
		keys := r.Header.Values("X-AllMy-Terminal-Control-Key")
		return len(keys) == 1 && len(keys[0]) == 43 && subtle.ConstantTimeCompare([]byte(keys[0]), []byte(c.terminalKey)) == 1
	}
	return true
}

// Only the loopback TLS fixture registers this channel. No production
// helper binary, OS privilege grant or real shell is exposed by this code.
func (h *helperEnrollment) channel(w http.ResponseWriter, r *http.Request) {
	m := h.terminal
	if m.proxied || !m.localRequest(r) {
		status(w, 403, "forbidden")
		return
	}
	hash, ok := helperBearer(r)
	if !ok {
		status(w, 403, "forbidden")
		return
	}
	d := m.auth.devices
	d.mu.Lock()
	var device string
	err := m.auth.store.db.QueryRowContext(r.Context(),
		"SELECT d.id FROM terminal_helper_credentials AS h JOIN devices AS d ON d.id=h.device_id WHERE h.credential_hash=? AND d.revoked_at IS NULL AND d.platform IN ('windows','linux')", hash[:]).Scan(&device)
	if err != nil || d.ctx.Err() != nil {
		d.mu.Unlock()
		status(w, 403, "forbidden")
		return
	}
	if h.active[device] != nil || len(h.active) >= maxDevices {
		d.mu.Unlock()
		status(w, 409, "helper_connection_unavailable")
		return
	}
	standard := d.active[device]
	if standard == nil || standard.terminalGeneration == 0 || standard.lastSeen.IsZero() || d.now().Sub(standard.lastSeen) >= offlineAfter {
		d.mu.Unlock()
		status(w, 409, "device_unavailable")
		return
	}
	ctx, cancel := context.WithCancel(d.ctx)
	c := &deviceConnection{cancel: cancel}
	if !m.bindLocked(c) {
		cancel()
		d.mu.Unlock()
		status(w, 503, "helper_unavailable")
		return
	}
	entry := &helperConnection{connection: c, standard: standard, hash: hash}
	h.active[device] = entry
	d.connections.Add(1)
	d.mu.Unlock()
	defer d.connections.Done()
	defer func() {
		cancel()
		d.mu.Lock()
		m.hub.StopConnection(device, c.terminalGeneration)
		if h.active[device] == entry {
			delete(h.active, device)
		}
		d.mu.Unlock()
	}()
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:    []string{terminal.HelperControlProtocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	if conn.Subprotocol() != terminal.HelperControlProtocol {
		return
	}
	conn.SetReadLimit(4096)
	expected := "hello"
	var previous time.Time
	for {
		readCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		if expected == "heartbeat" {
			stop()
			readCtx, stop = context.WithTimeout(ctx, offlineAfter)
		}
		kind, data, err := conn.Read(readCtx)
		stop()
		if err != nil || kind != websocket.MessageText {
			return
		}
		msg, valid := parseControl(data, expected)
		if !valid || len(msg.Payload) != 0 {
			return
		}
		d.mu.Lock()
		now := d.now()
		current, exists, err := h.credential(ctx, device)
		if ctx.Err() != nil || h.active[device] != entry || d.active[device] != standard ||
			standard.lastSeen.IsZero() || now.Sub(standard.lastSeen) >= offlineAfter || err != nil || !exists ||
			subtle.ConstantTimeCompare(current[:], hash[:]) != 1 || h.platform(ctx, device) == "" ||
			(!previous.IsZero() && now.Sub(previous) < time.Second) {
			d.mu.Unlock()
			return
		}
		c.lastSeen = now
		var offer *terminal.Offer
		if expected == "heartbeat" {
			offer = m.offerModeLocked(device, c, terminal.ModeElevated)
		}
		d.mu.Unlock()
		previous = now
		ack := controlMessage{Version: 1, Type: expected + "_ack", ID: msg.ID, CorrelationID: msg.ID, TerminalOffer: offer}
		raw, err := json.Marshal(ack)
		if err != nil {
			return
		}
		writeCtx, finish := context.WithTimeout(ctx, 5*time.Second)
		err = conn.Write(writeCtx, websocket.MessageText, raw)
		finish()
		if err != nil {
			return
		}
		expected = "heartbeat"
	}
}
