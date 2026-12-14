package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

func newHelperFixture(t *testing.T) *mediaFixture {
	t.Helper()
	s, _ := testStore(t)
	if err := s.InitAdmin(context.Background(), "test-password-long"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	a := NewAuth(s, "https://"+server.Listener.Addr().String())
	if !enableIsolatedTerminal(a) {
		t.Fatal("isolated terminal not enabled")
	}
	h := newIsolatedHelperEnrollment(a.devices.terminal)
	if h == nil {
		t.Fatal("isolated helper enrollment unavailable")
	}
	mux := http.NewServeMux()
	h.register(mux)
	mux.Handle("/", Handler(func() bool { return true }, a))
	server.Config.Handler = mux
	server.StartTLS()
	f := &mediaFixture{a: a, server: server}
	t.Cleanup(func() {
		a.devices.Close()
		server.Close()
	})
	f.login(t)
	var grant struct {
		Grant string `json:"grant"`
	}
	f.post(t, "/api/v1/enrollment/grants", map[string]string{"name": "Synthetic Helper"}, 201, &grant)
	var err error
	f.state, err = agent.Enroll(context.Background(), server.URL, grant.Grant, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestTerminalHelperEnrollmentIsolatedTLS(t *testing.T) {
	f := newHelperFixture(t)
	ctx := context.Background()
	input := map[string]string{"device": f.state.ID}
	const grantPath = "/api/v1/terminal/helper/grant"
	const enrollPath = "/api/v1/terminal/helper/enroll"
	const verifyPath = "/api/v1/terminal/helper/verify"
	const revokePath = "/api/v1/terminal/helper/revoke"
	f.postWith(t, grantPath, input, 403, nil, nil, "", f.state.Credential, "")
	f.postWith(t, grantPath, input, 403, nil, f.cookie, "https://wrong.example", "", "")
	var result struct {
		Grant string `json:"grant"`
	}
	f.post(t, grantPath, input, 201, &result)
	f.post(t, grantPath, input, 409, nil)
	f.postWith(t, enrollPath, map[string]string{"grant": result.Grant, "platform": "linux"}, 403, nil, nil, "", "", "")
	f.postWith(t, enrollPath, map[string]string{"grant": result.Grant, "platform": "windows"}, 403, nil, f.cookie, f.server.URL, "", "")
	helper, err := agent.EnrollTerminalHelper(ctx, f.server.URL, result.Grant, "windows", f.server.Client())
	if err != nil || helper.Device != f.state.ID || !helper.Valid() {
		t.Fatal("independent helper enrollment failed")
	}
	if err := helper.Verify(ctx, f.server.Client()); err != nil {
		t.Fatal("helper authentication failed")
	}
	if _, err := agent.EnrollTerminalHelper(ctx, f.server.URL, result.Grant, "windows", f.server.Client()); err == nil {
		t.Fatal("one-use grant replay accepted")
	}
	f.post(t, grantPath, input, 409, nil)
	f.postWith(t, verifyPath, input, 403, nil, nil, "", f.state.Credential, "")
	f.postWith(t, verifyPath, input, 403, nil, f.cookie, f.server.URL, helper.Credential, "")
	f.postWith(t, "/api/v1/terminal/helper/revoke", input, 403, nil, nil, "", helper.Credential, "")
	f.post(t, revokePath, input, 200, nil)
	if err := helper.Verify(ctx, f.server.Client()); err == nil {
		t.Fatal("revoked helper authenticated")
	}
	f.post(t, grantPath, input, 201, &result)
	helper, err = agent.EnrollTerminalHelper(ctx, f.server.URL, result.Grant, "windows", f.server.Client())
	if err != nil {
		t.Fatal("explicit re-enrollment failed")
	}
	f.post(t, "/api/v1/devices/"+f.state.ID+"/revoke", struct{}{}, 200, nil)
	if err := helper.Verify(ctx, f.server.Client()); err == nil {
		t.Fatal("revoked device helper authenticated")
	}
	f.post(t, grantPath, input, 409, nil)
}

func TestTerminalHelperGrantLoginAndExpiry(t *testing.T) {
	f := newHelperFixture(t)
	var result struct {
		Grant string `json:"grant"`
	}
	input := map[string]string{"device": f.state.ID}
	f.post(t, "/api/v1/terminal/helper/grant", input, 201, &result)
	f.login(t)
	if _, err := agent.EnrollTerminalHelper(context.Background(), f.server.URL, result.Grant, "windows", f.server.Client()); err == nil {
		t.Fatal("grant survived operator login replacement")
	}
	f.post(t, "/api/v1/terminal/helper/grant", input, 201, &result)
	d := f.a.devices
	d.mu.Lock()
	now := d.now().Add(grantTTL + time.Second)
	d.now = func() time.Time { return now }
	d.mu.Unlock()
	if _, err := agent.EnrollTerminalHelper(context.Background(), f.server.URL, result.Grant, "windows", f.server.Client()); err == nil {
		t.Fatal("expired grant accepted")
	}
}

func TestTerminalHelperRoutesNotRegistered(t *testing.T) {
	f := newInteractiveFixture(t, true)
	f.post(t, "/api/v1/terminal/helper/grant", map[string]string{"device": f.state.ID}, 404, nil)
	f.post(t, "/api/v1/terminal/helper/enroll", struct{}{}, 404, nil)
	f.post(t, "/api/v1/terminal/helper/verify", struct{}{}, 404, nil)
	f.post(t, "/api/v1/terminal/helper/revoke", struct{}{}, 404, nil)
	req, err := http.NewRequest("GET", f.server.URL+"/api/v1/terminal/helper/channel", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal("ordinary Handler registered helper control")
	}
}

// Persist only hashes, not the bearer token. Reopen the database, construct
// a fresh coordinator, verify that the hash survives, then verify revocation
// and the foreign-key deletion boundary. No production migration is invoked.
func TestTerminalHelperCredentialPersistence(t *testing.T) {
	ctx := context.Background()
	s, dir := testStore(t)
	device := "synthetic-device"
	_, deviceHash, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("INSERT INTO devices(id,name,credential_hash,created_at,platform) VALUES(?,?,?,?,?)",
		device, "Synthetic", deviceHash[:], time.Now().Unix(), "linux"); err != nil {
		t.Fatal(err)
	}
	a := NewAuth(s, "https://localhost:12345")
	h := newIsolatedHelperEnrollment(&terminalCoordinator{auth: a})
	_, hash, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.insertCredential(ctx, device, hash); err != nil {
		t.Fatal(err)
	}
	if err := h.insertCredential(ctx, device, hash); err == nil {
		t.Fatal("duplicate helper credential accepted")
	}
	a.devices.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := OpenStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	a = NewAuth(next, "https://localhost:12345")
	defer a.devices.Close()
	h = newIsolatedHelperEnrollment(&terminalCoordinator{auth: a})
	if got, exists, err := h.credential(ctx, device); err != nil || !exists || got != hash {
		t.Fatal("helper credential hash did not survive restart")
	}
	if err := h.deleteCredential(ctx, device); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := h.credential(ctx, device); err != nil || exists {
		t.Fatal("revoked helper hash survived")
	}
	if err := h.insertCredential(ctx, device, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := next.db.Exec("DELETE FROM devices WHERE id=?", device); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := h.credential(ctx, device); err != nil || exists {
		t.Fatal("deleted device retained helper credential")
	}
}

func assertHelperCapability(t *testing.T, f *mediaFixture, want bool) {
	t.Helper()
	req, err := http.NewRequest("GET", f.server.URL+"/api/v1/devices", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(f.cookie)
	res, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var devices []deviceView
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&devices) != nil {
		t.Fatal("device snapshot unavailable")
	}
	for _, d := range devices {
		if d.ID == f.state.ID {
			if d.ElevatedTerminalAvailable != want {
				t.Fatalf("elevated capability: got %t want %t", d.ElevatedTerminalAvailable, want)
			}
			return
		}
	}
	t.Fatal("missing device")
}

func TestIsolatedElevatedHelperControl(t *testing.T) {
	f := newHelperFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	standard := terminalControl(t, f, terminal.ControlProtocol)
	assertHelperCapability(t, f, false)
	device := map[string]string{"device": f.state.ID}
	request := map[string]string{"device": f.state.ID, "mode": "elevated"}
	f.post(t, "/api/v1/terminal/request", request, 409, nil)
	var grant map[string]string
	// expires_at is numeric, so decode only the grant field.
	var enrollment struct {
		Grant string `json:"grant"`
	}
	f.post(t, "/api/v1/terminal/helper/grant", device, 201, &enrollment)
	// A wrong expected device must not consume a valid one-use grant.
	wrong, err := http.NewRequestWithContext(ctx, "POST", f.server.URL+"/api/v1/terminal/helper/enroll", strings.NewReader(
		"{\"grant\":\""+enrollment.Grant+"\",\"platform\":\"windows\",\"device\":\"wrong-device\"}"))
	if err != nil {
		t.Fatal(err)
	}
	wrong.Header.Set("Content-Type", "application/json")
	denied, err := f.server.Client().Do(wrong)
	if err != nil {
		t.Fatal(err)
	}
	denied.Body.Close()
	if denied.StatusCode != 403 {
		t.Fatal("helper grant accepted for wrong device")
	}
	helper, err := agent.EnrollTerminalHelper(ctx, f.server.URL, enrollment.Grant, "windows", f.server.Client())
	if err != nil {
		t.Fatal(err)
	}
	dial := func(credential, protocol string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "wss"+strings.TrimPrefix(f.server.URL, "https")+"/api/v1/terminal/helper/channel", &websocket.DialOptions{
			HTTPClient:   f.server.Client(),
			HTTPHeader:   http.Header{"Authorization": {"Bearer " + credential}},
			Subprotocols: []string{protocol},
		})
	}
	assertHelperCapability(t, f, false)
	if c, _, err := dial(f.state.Credential, terminal.HelperControlProtocol); err == nil {
		_ = c.CloseNow()
		t.Fatal("standard credential authenticated as helper")
	}
	conn, _, err := dial(helper.Credential, terminal.HelperControlProtocol)
	if err != nil || conn.Subprotocol() != terminal.HelperControlProtocol {
		t.Fatal("helper control negotiation failed")
	}
	defer conn.CloseNow()
	if ack := terminalControlExchange(t, conn, "hello"); ack.TerminalOffer != nil || ack.Offer != nil {
		t.Fatal("unexpected hello offer")
	}
	assertHelperCapability(t, f, true)
	if c, _, err := dial(helper.Credential, terminal.HelperControlProtocol); err == nil {
		_ = c.CloseNow()
		t.Fatal("duplicate helper connection accepted")
	}
	f.post(t, "/api/v1/terminal/request", request, 201, &grant)
	id := grant["session"]
	if grant["mode"] != "elevated" || len(id) != 43 || len(grant["session_secret"]) != 22 {
		t.Fatal("invalid elevated grant")
	}
	f.post(t, "/api/v1/terminal/request", device, 409, nil)
	time.Sleep(1100 * time.Millisecond)
	if ack := terminalControlExchange(t, standard, "heartbeat"); ack.TerminalOffer != nil {
		t.Fatal("elevated secret leaked to ordinary control")
	}
	ack := terminalControlExchange(t, conn, "heartbeat")
	offer := ack.TerminalOffer
	if offer == nil || offer.Mode != terminal.ModeElevated || offer.Session != id || offer.SessionSecret != grant["session_secret"] {
		t.Fatal("helper did not receive elevated-only offer")
	}
	// Even possession of the helper's connection key does not turn an
	// ordinary agent credential into the elevated identity.
	terminalAgentPost(t, f, "/api/v1/terminal/approve", id, offer.ConnectionKey, 403, nil)
	helperPost := func(path, key string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", f.server.URL+path, strings.NewReader("{\"session\":\""+id+"\"}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+helper.Credential)
		req.Header.Set("X-AllMy-Terminal-Control-Key", key)
		res, err := f.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("helper approval: got %d want %d", res.StatusCode, want)
		}
	}
	helperPost("/api/v1/terminal/approve", strings.Repeat("A", 43), 403)
	helperPost("/api/v1/terminal/approve", offer.ConnectionKey, 200)
	f.a.devices.mu.Lock()
	rec := f.a.devices.terminal.records[id]
	f.a.devices.mu.Unlock()
	if rec == nil {
		t.Fatal("missing elevated record")
	}
	f.post(t, "/api/v1/terminal/helper/revoke", device, 200, nil)
	select {
	case <-rec.session.Done:
	case <-ctx.Done():
		t.Fatal("helper revocation did not stop session")
	}
	f.post(t, "/api/v1/terminal/request", request, 409, nil)
	helperPost("/api/v1/terminal/approve", offer.ConnectionKey, 403)
	assertHelperCapability(t, f, false)
}
