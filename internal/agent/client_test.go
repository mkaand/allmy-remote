package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func testToken(n int) string { return base64.RawURLEncoding.EncodeToString(make([]byte, n)) }

func TestOrigin(t *testing.T) {
	for _, invalid := range []string{"http://example.com", "https://user:pass@example.com", "https://example.com/path", "https://example.com?x=y", "https://example.com/#x"} {
		if _, err := Origin(invalid); err == nil {
			t.Fatal("unsafe origin accepted")
		}
	}
	if origin, err := Origin("https://example.com/"); err != nil || origin != "https://example.com" {
		t.Fatal("valid HTTPS origin rejected")
	}
}

func TestEnrollmentAndChannel(t *testing.T) {
	grant, credential, id := testToken(32), testToken(32), testToken(16)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/enrollment/exchange", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["platform"] != "windows" || body["grant"] != grant {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "credential": credential, "platform": "windows"})
	})
	mux.HandleFunc("GET /api/v1/device/channel", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+credential {
			w.WriteHeader(401)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		_, body, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(body, &m) != nil || m.Type != "hello" || m.Version != 1 {
			return
		}
		m.Type, m.CorrelationID = "hello_ack", m.ID
		body, _ = json.Marshal(m)
		_ = conn.Write(ctx, websocket.MessageText, body)
		<-ctx.Done()
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s, err := Enroll(ctx, server.URL, grant, server.Client())
	if err != nil || !s.Valid() {
		t.Fatal("enrollment failed")
	}
	online := false
	if err := Run(ctx, s, server.Client(), func(status string) {
		if status == "Connected; heartbeat only." {
			online = true
			cancel()
		}
	}); err != nil || !online {
		t.Fatal("agent failed to connect")
	}
	bad := s
	bad.Credential = base64.RawURLEncoding.EncodeToString([]byte("12345678901234567890123456789012"))
	deniedCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	denied := false
	if err := Run(deniedCtx, bad, server.Client(), func(status string) {
		if status == "access denied; retrying slowly." {
			denied = true
			stop()
		}
		if status == "Connected; heartbeat only." {
			t.Error("unauthorized agent connected")
		}
	}); err != nil || !denied {
		t.Fatal("unauthorized agent did not report denial")
	}
}

func TestEnrollmentDoesNotFollowRedirect(t *testing.T) {
	called := false
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(500)
	}))
	defer destination.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, 307)
	}))
	defer server.Close()
	if _, err := Enroll(context.Background(), server.URL, testToken(32), server.Client()); err == nil || called {
		t.Fatal("redirect was not rejected")
	}
}

func TestRetryAcrossExtendedOutage(t *testing.T) {
	// A fake wait advances retries without hours of wall-clock delay.
	statuses := []int{503, 502, 504, 409, 429, 403, 401, 307}
	for i := 0; i < 20; i++ {
		statuses = append(statuses, 403)
	}
	statuses = append(statuses, 503, 0)
	attempts := make(chan int, len(statuses))
	redirected := make(chan struct{}, 1)
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected <- struct{}{}
		w.WriteHeader(500)
	}))
	defer destination.Close()
	requests := make(chan int, len(statuses))
	for _, code := range statuses {
		requests <- code
	}
	close(requests)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code, ok := <-requests
		if !ok || r.Header.Get("Authorization") != "Bearer "+testToken(32) {
			w.WriteHeader(400)
			return
		}
		attempts <- code
		if code == 307 {
			http.Redirect(w, r, destination.URL, code)
			return
		}
		if code != 0 {
			w.WriteHeader(code)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_, body, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(body, &m) != nil || m.Type != "hello" {
			return
		}
		m.Type, m.CorrelationID = "hello_ack", m.ID
		body, _ = json.Marshal(m)
		_ = conn.Write(r.Context(), websocket.MessageText, body)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := State{Origin: server.URL, ID: testToken(16), Credential: testToken(32)}
	online := false
	waits := 0
	lastStatus := ""
	err := runWithRetry(ctx, s, server.Client(), func(status string) {
		lastStatus = status
		if status == "Connected; heartbeat only." {
			online = true
			cancel()
		}
	}, nil, func(ctx context.Context, delay time.Duration) bool {
		if waits >= len(statuses)-1 {
			t.Fatal("retry continued past successful recovery")
		}
		code := statuses[waits]
		if code == 401 || code == 403 || code/100 == 3 {
			if lastStatus != "access denied; retrying slowly." || delay < 30*time.Second || delay > 5*time.Minute {
				t.Fatal("invalid denial retry")
			}
		} else if lastStatus != "Disconnected; retrying." || delay < time.Second/2 || delay > time.Minute {
			t.Fatal("invalid normal retry")
		}
		waits++
		return ctx.Err() == nil
	})
	if err != nil || !online || waits != len(statuses)-1 || len(attempts) != len(statuses) {
		t.Fatal("agent failed to recover after prolonged outage")
	}
	if len(redirected) != 0 {
		t.Fatal("agent followed a redirect")
	}
}

func TestWaitRetryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitRetry(ctx, 5*time.Minute) {
		t.Fatal("canceled retry continued")
	}
}
