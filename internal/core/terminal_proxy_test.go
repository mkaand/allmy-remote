package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestProxiedTerminalBoundary(t *testing.T) {
	s, _ := testStore(t)
	a := NewAuth(s, "https://remote.example.com")
	defer a.devices.Close()
	if enableProxiedTerminal(a) {
		t.Fatal("terminal enabled without trusted peer")
	}
	a.devices.trustedProxy = netip.MustParseAddr("172.19.0.1")
	if !enableProxiedTerminal(a) {
		t.Fatal("explicit proxy rejected")
	}
	m := a.devices.terminal
	for _, tt := range []struct {
		name, peer, target string
		proto              []string
		ok                 bool
	}{
		{"trusted", "172.19.0.1:1234", "http://remote.example.com/api/v1/terminal/request", []string{"https"}, true},
		{"untrusted", "172.19.0.2:1234", "http://remote.example.com/api/v1/terminal/request", []string{"https"}, false},
		{"missing", "172.19.0.1:1234", "http://remote.example.com/api/v1/terminal/request", nil, false},
		{"duplicate", "172.19.0.1:1234", "http://remote.example.com/api/v1/terminal/request", []string{"https", "https"}, false},
		{"chain", "172.19.0.1:1234", "http://remote.example.com/api/v1/terminal/request", []string{"https, http"}, false},
		{"wrong host", "172.19.0.1:1234", "http://other.example.com/api/v1/terminal/request", []string{"https"}, false},
		{"query", "172.19.0.1:1234", "http://remote.example.com/api/v1/terminal/request?x=1", []string{"https"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tt.target, nil)
			r.RemoteAddr = tt.peer
			r.Header["X-Forwarded-Proto"] = tt.proto
			if got := m.localRequest(r); got != tt.ok {
				t.Fatalf("got %v, want %v", got, tt.ok)
			}
		})
	}
}

// A normal HTTPS reverse proxy is sufficient. No external identity header
// grants authority or is required; application login and exact Origin remain mandatory.
func TestProxiedTerminalViewerAuthorization(t *testing.T) {
	s, _ := testStore(t)
	if err := s.InitAdmin(context.Background(), "test-password-long"); err != nil {
		t.Fatal(err)
	}
	a := NewAuth(s, "https://remote.example.com")
	defer a.devices.Close()
	a.devices.trustedProxy = netip.MustParseAddr("172.19.0.1")
	if !enableProxiedTerminal(a) {
		t.Fatal("terminal setup failed")
	}
	handler := Handler(func() bool { return true }, a)
	login := httptest.NewRequest(http.MethodPost, a.origin+"/api/v1/session/login", strings.NewReader(`{"username":"admin","password":"test-password-long"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Origin", a.origin)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, login)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 {
		t.Fatal("login failed")
	}
	for _, tt := range []struct {
		name, peer, origin string
		verified           []string
		cookie             bool
		want               int
	}{
		{"ordinary HTTPS proxy", "172.19.0.1:1234", a.origin, nil, true, 409},
		{"ignored legacy header", "172.19.0.1:1234", a.origin, []string{"1"}, true, 409},
		{"ignored duplicate header", "172.19.0.1:1234", a.origin, []string{"1", "1"}, true, 409},
		{"forged peer", "172.19.0.2:1234", a.origin, []string{"1"}, true, 403},
		{"wrong origin", "172.19.0.1:1234", "https://other.example.com", []string{"1"}, true, 403},
		{"missing origin", "172.19.0.1:1234", "", nil, true, 403},
		{"missing cookie", "172.19.0.1:1234", a.origin, []string{"1"}, false, 403},
		{"no external identity or cookie", "172.19.0.1:1234", a.origin, nil, false, 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, a.origin+"/api/v1/terminal/request", strings.NewReader(`{"device":"not-online"}`))
			r.RemoteAddr = tt.peer
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", tt.origin)
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header["X-Allmy-Verified-Viewer"] = tt.verified
			if tt.cookie {
				r.AddCookie(cookies[0])
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Fatalf("got %d, want %d", w.Code, tt.want)
			}
		})
	}
}
