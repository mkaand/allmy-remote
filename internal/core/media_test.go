package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/media"
)

type mediaFixture struct {
	a      *Auth
	server *httptest.Server
	cookie *http.Cookie
	state  agent.State
}

func newMediaFixture(t *testing.T) *mediaFixture {
	t.Helper()
	return newInteractiveFixture(t, false)
}

func newInteractiveFixture(t *testing.T, withTerminal bool) *mediaFixture {
	t.Helper()
	s, _ := testStore(t)
	if err := s.InitAdmin(context.Background(), "test-password-long"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	a := NewAuth(s, "https://"+server.Listener.Addr().String())
	if !enableIsolatedMedia(a) {
		t.Fatal("isolated media not enabled")
	}
	if withTerminal && !enableIsolatedTerminal(a) {
		t.Fatal("isolated terminal not enabled")
	}
	server.Config.Handler = Handler(func() bool { return true }, a)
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
	f.post(t, "/api/v1/enrollment/grants", map[string]string{"name": "Synthetic Windows"}, 201, &grant)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var err error
	f.state, err = agent.Enroll(ctx, server.URL, grant.Grant, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *mediaFixture) login(t *testing.T) {
	t.Helper()
	req, err := http.NewRequest("POST", f.server.URL+"/api/v1/session/login", strings.NewReader(`{"username":"admin","password":"test-password-long"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", f.server.URL)
	req.Header.Set("Content-Type", "application/json")
	res, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || len(res.Cookies()) != 1 {
		t.Fatal("real login failed")
	}
	f.cookie = res.Cookies()[0]
}

func (f *mediaFixture) post(t *testing.T, path string, input any, want int, output any) {
	t.Helper()
	f.postWith(t, path, input, want, output, f.cookie, f.server.URL, "", "")
}

func (f *mediaFixture) postWith(t *testing.T, path string, input any, want int, output any, cookie *http.Cookie, origin, credential, key string) {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", f.server.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	if key != "" {
		req.Header.Set("X-AllMy-Control-Key", key)
	}
	res, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("%s: got status %d, want %d", path, res.StatusCode, want)
	}
	if output != nil {
		dec := json.NewDecoder(io.LimitReader(res.Body, 4096))
		if err := dec.Decode(output); err != nil {
			t.Fatal(err)
		}
	}
}

func mediaAwait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(25 * time.Second):
		t.Fatal("media lifecycle timeout")
	}
}

func (f *mediaFixture) viewer(t *testing.T, ctx context.Context, session, ticket string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(f.server.URL, "https")+"/api/v1/media/viewer", &websocket.DialOptions{
		HTTPClient: f.server.Client(),
		HTTPHeader: http.Header{
			"Origin": {f.server.URL},
			"Cookie": {f.cookie.Name + "=" + f.cookie.Value},
		},
		Subprotocols:    []string{media.SecureProtocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		t.Fatal("viewer connection failed")
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	c.SetReadLimit(media.SecureMaxMessageSize)
	data, _ := json.Marshal(map[string]string{"session": session, "ticket": ticket})
	if err := c.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatal("viewer attachment failed")
	}
	return c
}

func TestAuthenticatedMediaLifecycle(t *testing.T) {
	for _, platform := range []string{"windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			testAuthenticatedMediaLifecycle(t, platform)
		})
	}
}

func testAuthenticatedMediaLifecycle(t *testing.T, platform string) {
	f := newMediaFixture(t)
	if platform == "linux" {
		var grant struct {
			Grant string `json:"grant"`
		}
		f.post(t, "/api/v1/enrollment/grants", map[string]string{"name": "Synthetic Linux"}, 201, &grant)
		var err error
		f.state, err = agent.EnrollPlatform(context.Background(), f.server.URL, grant.Grant, "linux", f.server.Client())
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	online, offered, approved, captured, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	consent := make(chan struct{})
	done := make(chan error, 1)
	result := make(chan error, 1)
	go func() {
		done <- agent.RunWithMedia(ctx, f.state, f.server.Client(), func(message string) {
			if strings.HasPrefix(message, "Connected") {
				select {
				case <-online:
				default:
					close(online)
				}
			}
		}, nil, func(control context.Context, request agent.ViewRequest) {
			secret, err := request.AutomaticSecret()
			if err != nil {
				result <- err
				return
			}
			defer clear(secret)
			close(offered)
			select {
			case <-consent:
			case <-control.Done():
				return
			}
			grant, err := request.Approve(control)
			if err != nil {
				result <- err
				return
			}
			close(approved)
			err = agent.RunSecureMediaSender(control, f.state, grant, f.server.Client(), func() bool { return true }, func(source context.Context, consume func(capture.Frame) error) error {
				close(captured)
				defer close(stopped)
				if err := consume(capture.Frame{Width: 32, Height: 16, Pixels: make([]byte, 32*16*4)}); err != nil {
					return err
				}
				<-source.Done()
				return source.Err()
			}, secret)
			result <- err
		})
	}()
	mediaAwait(t, online)
	var request struct {
		Session       string `json:"session"`
		SessionSecret string `json:"session_secret"`
	}
	device := map[string]any{"device": f.state.ID, "secure": true}
	f.post(t, "/api/v1/media/request", map[string]any{"device": f.state.ID}, 403, nil)
	f.postWith(t, "/api/v1/media/request", device, 403, nil, nil, f.server.URL, "", "")
	f.postWith(t, "/api/v1/media/request", device, 403, nil, f.cookie, "https://wrong.example", "", "")
	f.post(t, "/api/v1/media/request", device, 201, &request)
	if len(request.Session) != 43 {
		t.Fatal("invalid session ID")
	}
	input := mediaInput{Session: request.Session}
	f.post(t, "/api/v1/media/request", device, 409, nil)
	mediaAwait(t, offered)
	f.postWith(t, "/api/v1/media/approve", input, 403, nil, nil, "", f.state.Credential, strings.Repeat("A", 43))
	var status struct {
		State  string `json:"state"`
		Ticket string `json:"ticket"`
	}
	f.post(t, "/api/v1/media/status", input, 200, &status)
	if status.State != "requested" || status.Ticket != "" {
		t.Fatal("ticket issued before consent")
	}
	close(consent)
	mediaAwait(t, approved)
	select {
	case <-captured:
		t.Fatal("capture before viewer attached")
	default:
	}
	f.post(t, "/api/v1/media/status", input, 200, &status)
	if status.State != "attaching" || len(status.Ticket) != 43 {
		t.Fatal("viewer ticket not issued")
	}
	ticket := status.Ticket
	status.Ticket = ""
	f.post(t, "/api/v1/media/status", input, 200, &status)
	if status.Ticket != "" {
		t.Fatal("viewer ticket issued twice")
	}
	readCtx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	viewer := f.viewer(t, readCtx, request.Session, ticket)
	secret, err := base64.RawURLEncoding.Strict().DecodeString(request.SessionSecret)
	if err != nil || len(secret) != media.SecretSize {
		t.Fatal("missing automatic session secret")
	}
	defer clear(secret)
	crypt, err := media.NewSecureSession(secret, request.Session)
	if err != nil {
		t.Fatal(err)
	}
	defer crypt.Close()
	select {
	case <-captured:
		t.Fatal("capture before viewer proof")
	default:
	}
	proof := crypt.ViewerProof()
	if err := viewer.Write(readCtx, websocket.MessageBinary, proof[:]); err != nil {
		t.Fatal(err)
	}
	kind, data, err := viewer.Read(readCtx)
	if err != nil || kind != websocket.MessageBinary {
		t.Fatal("no authenticated media frame")
	}
	h, payload, err := crypt.Open(nil, data)
	if err != nil || h.Sequence != 1 || h.Width != 32 || h.Height != 16 {
		t.Fatal("invalid authenticated frame")
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(payload))
	if err != nil || config.Width != 32 || config.Height != 16 {
		t.Fatal("invalid JPEG geometry")
	}
	ack, _ := media.MarshalAck(h.Sequence)
	if err := viewer.Write(readCtx, websocket.MessageBinary, ack[:]); err != nil {
		t.Fatal("ack failed")
	}
	f.post(t, "/api/v1/devices/"+f.state.ID+"/revoke", struct{}{}, 200, nil)
	mediaAwait(t, stopped)
	select {
	case <-result:
	case <-time.After(8 * time.Second):
		t.Fatal("sender did not release")
	}
	f.post(t, "/api/v1/media/status", input, 403, nil)
	f.post(t, "/api/v1/media/request", device, 409, nil)
	cancel()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("control worker did not stop")
	}
}

func TestMediaRoutesDisabledByDefault(t *testing.T) {
	s, _ := testStore(t)
	a := NewAuth(s, "https://example.com")
	defer a.devices.Close()
	if enableIsolatedMedia(a) {
		t.Fatal("public origin enabled media")
	}
	r := httptest.NewRequest("POST", "https://example.com/api/v1/media/request", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	Handler(func() bool { return true }, a).ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal("normal server exposed media endpoint")
	}
}

func (f *mediaFixture) control(t *testing.T) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(f.server.URL, "https")+"/api/v1/device/channel", &websocket.DialOptions{
		HTTPClient:      f.server.Client(),
		HTTPHeader:      http.Header{"Authorization": {"Bearer " + f.state.Credential}},
		Subprotocols:    []string{media.ControlProtocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil || c.Subprotocol() != media.ControlProtocol {
		t.Fatal("control negotiation failed")
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	f.controlExchange(t, c, "hello")
	return c
}

func (f *mediaFixture) controlExchange(t *testing.T, c *websocket.Conn, kind string) *media.Offer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, _ := json.Marshal(controlMessage{Version: 1, Type: kind, ID: kind})
	if err := c.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatal("control write failed")
	}
	typ, data, err := c.Read(ctx)
	var ack controlMessage
	if err != nil || typ != websocket.MessageText || json.Unmarshal(data, &ack) != nil ||
		ack.Type != kind+"_ack" || ack.CorrelationID != kind {
		t.Fatal("control acknowledgment failed")
	}
	return ack.Offer
}

func (f *mediaFixture) offer(t *testing.T, c *websocket.Conn) media.Offer {
	t.Helper()
	var req mediaInput
	f.post(t, "/api/v1/media/request", map[string]string{"device": f.state.ID}, 201, &req)
	time.Sleep(1100 * time.Millisecond)
	offer := f.controlExchange(t, c, "heartbeat")
	if offer == nil || offer.Session != req.Session {
		t.Fatal("missing control offer")
	}
	return *offer
}

func (f *mediaFixture) waitEnded(t *testing.T, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.a.devices.mu.Lock()
		rec := f.a.devices.media.records[id]
		done := rec == nil || ended(rec.session)
		f.a.devices.mu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("session did not end")
}

func TestMediaLoginAndControlInvalidation(t *testing.T) {
	f := newMediaFixture(t)
	c := f.control(t)
	offer := f.offer(t, c)
	input := mediaInput{Session: offer.Session}
	oldCookie := f.cookie
	f.login(t)
	f.waitEnded(t, offer.Session)
	f.postWith(t, "/api/v1/media/status", input, 403, nil, oldCookie, f.server.URL, "", "")
	f.postWith(t, "/api/v1/media/approve", input, 403, nil, nil, "", f.state.Credential, offer.ConnectionKey)

	// Wait for the old Hub slot to drain before requesting another session.
	time.Sleep(100 * time.Millisecond)
	offer = f.offer(t, c)
	input = mediaInput{Session: offer.Session}
	_ = c.CloseNow()
	f.waitEnded(t, offer.Session)
	f.postWith(t, "/api/v1/media/approve", input, 403, nil, nil, "", f.state.Credential, offer.ConnectionKey)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.a.devices.mu.Lock()
		gone := f.a.devices.active[f.state.ID] == nil
		f.a.devices.mu.Unlock()
		if gone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	c = f.control(t)
	newOffer := f.offer(t, c)
	newInput := mediaInput{Session: newOffer.Session}
	if newOffer.ConnectionKey == offer.ConnectionKey {
		t.Fatal("control key reused")
	}
	f.postWith(t, "/api/v1/media/approve", newInput, 403, nil, nil, "", f.state.Credential, offer.ConnectionKey)
	f.post(t, "/api/v1/session/logout", struct{}{}, 200, nil)
	f.waitEnded(t, newOffer.Session)
	f.postWith(t, "/api/v1/media/approve", newInput, 403, nil, nil, "", f.state.Credential, newOffer.ConnectionKey)
}
