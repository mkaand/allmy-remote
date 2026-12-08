package core

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestProxiedMediaBoundary(t *testing.T) {
	s, _ := testStore(t)
	a := NewAuth(s, "https://remote.example.com")
	defer a.devices.Close()
	if enableProxiedMedia(a) {
		t.Fatal("media enabled without trusted peer")
	}
	a.devices.trustedProxy = netip.MustParseAddr("172.19.0.1")
	if !enableProxiedMedia(a) {
		t.Fatal("explicit proxy rejected")
	}
	m := a.devices.media
	for _, tt := range []struct {
		name, peer, target string
		proto              []string
		ok                 bool
	}{
		{"trusted", "172.19.0.1:1234", "http://remote.example.com/api/v1/media/request", []string{"https"}, true},
		{"untrusted", "172.19.0.2:1234", "http://remote.example.com/api/v1/media/request", []string{"https"}, false},
		{"missing", "172.19.0.1:1234", "http://remote.example.com/api/v1/media/request", nil, false},
		{"duplicate", "172.19.0.1:1234", "http://remote.example.com/api/v1/media/request", []string{"https", "https"}, false},
		{"chain", "172.19.0.1:1234", "http://remote.example.com/api/v1/media/request", []string{"https, http"}, false},
		{"wrong host", "172.19.0.1:1234", "http://other.example.com/api/v1/media/request", []string{"https"}, false},
		{"query", "172.19.0.1:1234", "http://remote.example.com/api/v1/media/request?x=1", []string{"https"}, false},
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

func TestMediaConfigOptIn(t *testing.T) {
	for _, tt := range []struct {
		flag, origin, proxy string
		valid, enabled      bool
	}{
		{"", "https://remote.example.com", "", true, false},
		{"false", "https://remote.example.com", "", true, false},
		{"yes", "https://remote.example.com", "", false, false},
		{"true", "https://remote.example.com", "", false, false},
		{"true", "https://localhost", "127.0.0.1", false, false},
		{"true", "https://remote.example.com", "172.19.0.1", true, true},
	} {
		cfg, err := LoadConfig(func(key string) string {
			switch key {
			case "ALLMY_MEDIA_ENABLED":
				return tt.flag
			case "ALLMY_ORIGIN":
				return tt.origin
			case "ALLMY_TRUSTED_PROXY_IP":
				return tt.proxy
			}
			return ""
		})
		if (err == nil) != tt.valid || cfg.MediaEnabled != tt.enabled {
			t.Fatalf("flag %q: got enabled=%v, err=%v", tt.flag, cfg.MediaEnabled, err)
		}
	}
}
