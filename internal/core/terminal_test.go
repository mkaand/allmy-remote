package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/media"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

func terminalControl(t *testing.T, f *mediaFixture, protocol string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(f.server.URL, "https")+"/api/v1/device/channel", &websocket.DialOptions{
		HTTPClient:      f.server.Client(),
		HTTPHeader:      http.Header{"Authorization": {"Bearer " + f.state.Credential}},
		Subprotocols:    []string{protocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil || c.Subprotocol() != protocol {
		t.Fatalf("control negotiation failed: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	ack := terminalControlExchange(t, c, "hello")
	if ack.Offer != nil || ack.TerminalOffer != nil {
		t.Fatal("unexpected hello offer")
	}
	return c
}

func terminalControlExchange(t *testing.T, c *websocket.Conn, kind string) controlMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, _ := json.Marshal(controlMessage{Version: 1, Type: kind, ID: kind})
	if err := c.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
	typ, data, err := c.Read(ctx)
	var ack controlMessage
	if err != nil || typ != websocket.MessageText || json.Unmarshal(data, &ack) != nil ||
		ack.Type != kind+"_ack" || ack.CorrelationID != kind {
		t.Fatal("control acknowledgment failed")
	}
	return ack
}

func terminalAgentPost(t *testing.T, f *mediaFixture, path, id, key string, want int, result any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	body, _ := json.Marshal(terminalInput{Session: id})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.server.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.state.Credential)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AllMy-Terminal-Control-Key", key)
	res, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("%s: got %d, want %d", path, res.StatusCode, want)
	}
	if result != nil && json.NewDecoder(res.Body).Decode(result) != nil {
		t.Fatal("invalid response")
	}
}

func TestTerminalRoutesDisabled(t *testing.T) {
	f := newMediaFixture(t)
	f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID}, 404, nil)
}

func TestTerminalLegacyControlDenied(t *testing.T) {
	f := newInteractiveFixture(t, true)
	_ = terminalControl(t, f, media.AutomaticControlProtocol)
	f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID}, 409, nil)
}

func TestTerminalUnsupportedModeDenied(t *testing.T) {
	f := newInteractiveFixture(t, true)
	c := terminalControl(t, f, terminal.CombinedControlProtocol)
	for _, mode := range []string{"elevated", "root", "administrator", "unknown"} {
		f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID, "mode": mode}, 409, nil)
	}
	// The control channel enforces a minimum one-second message interval.
	time.Sleep(1100 * time.Millisecond)
	ack := terminalControlExchange(t, c, "heartbeat")
	if ack.TerminalOffer != nil {
		t.Fatal("unsupported mode generated a terminal offer")
	}
	f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID, "mode": "standard"}, 201, nil)
}

func TestTerminalAuthorizationLifecycle(t *testing.T) {
	f := newInteractiveFixture(t, true)
	c := terminalControl(t, f, terminal.CombinedControlProtocol)
	request := map[string]string{"device": f.state.ID}
	f.postWith(t, "/api/v1/terminal/request", request, 403, nil, nil, f.server.URL, "", "")
	f.postWith(t, "/api/v1/terminal/request", request, 403, nil, f.cookie, "https://other.example.com", "", "")
	var response struct {
		Session       string
		SessionSecret string
	}
	// Use a map to decode the explicitly snake-cased wire keys.
	var reply map[string]string
	f.post(t, "/api/v1/terminal/request", request, 201, &reply)
	response.Session, response.SessionSecret = reply["session"], reply["session_secret"]
	if len(response.Session) != 43 || len(response.SessionSecret) != 22 {
		t.Fatal("invalid terminal grant")
	}
	f.post(t, "/api/v1/media/request", map[string]any{"device": f.state.ID, "secure": true}, 409, nil)
	time.Sleep(1100 * time.Millisecond)
	ack := terminalControlExchange(t, c, "heartbeat")
	offer := ack.TerminalOffer
	if ack.Offer != nil || offer == nil || offer.Session != response.Session ||
		offer.SessionSecret != response.SessionSecret || len(offer.ConnectionKey) != 43 {
		t.Fatal("invalid purpose-bound offer")
	}
	input := terminalInput{Session: offer.Session}
	terminalAgentPost(t, f, "/api/v1/terminal/approve", offer.Session, strings.Repeat("A", 43), 403, nil)
	// A terminal control key never approves a desktop session.
	f.postWith(t, "/api/v1/media/approve", input, 403, nil, nil, "", f.state.Credential, offer.ConnectionKey)
	var agentGrant map[string]string
	terminalAgentPost(t, f, "/api/v1/terminal/approve", offer.Session, offer.ConnectionKey, 200, &agentGrant)
	var viewerGrant map[string]string
	f.post(t, "/api/v1/terminal/status", input, 200, &viewerGrant)
	if len(agentGrant["ticket"]) != 43 || len(viewerGrant["ticket"]) != 43 ||
		agentGrant["ticket"] == viewerGrant["ticket"] {
		t.Fatal("invalid role tickets")
	}
	var repeated map[string]string
	f.post(t, "/api/v1/terminal/status", input, 200, &repeated)
	if repeated["ticket"] != "" {
		t.Fatal("viewer ticket repeated")
	}
	f.a.devices.mu.Lock()
	rec := f.a.devices.terminal.records[offer.Session]
	f.a.devices.mu.Unlock()
	if rec == nil {
		t.Fatal("missing terminal session")
	}
	oldCookie := f.cookie
	f.login(t)
	select {
	case <-rec.session.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("login replacement did not cancel terminal")
	}
	f.postWith(t, "/api/v1/terminal/status", input, 403, nil, oldCookie, f.server.URL, "", "")
	terminalAgentPost(t, f, "/api/v1/terminal/approve", offer.Session, offer.ConnectionKey, 403, nil)
}
