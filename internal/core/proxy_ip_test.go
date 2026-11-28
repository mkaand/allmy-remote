package core

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestTrustedProxyConfig(t *testing.T) {
	for _, raw := range []string{"", "127.0.0.1", "::1", "172.20.0.1", "fd00::1"} {
		cfg, err := LoadConfig(func(key string) string {
			if key == "ALLMY_TRUSTED_PROXY_IP" {
				return raw
			}
			return ""
		})
		if err != nil || (raw != "" && cfg.TrustedProxyIP.String() != raw) || (raw == "" && cfg.TrustedProxyIP.IsValid()) {
			t.Fatal("valid proxy configuration rejected")
		}
	}
	for _, raw := range []string{"0.0.0.0", "8.8.8.8", "172.20.0.0/16", "localhost", "127.0.0.1:80", "fe80::1%eth0", "127.0.0.1,127.0.0.2"} {
		if _, err := trustedProxyIP(raw); err == nil {
			t.Fatal("unsafe proxy configuration accepted")
		}
	}
}

func TestProxyExternalIP(t *testing.T) {
	trusted := netip.MustParseAddr("172.20.0.1")
	r := httptest.NewRequest("GET", "/api/v1/device/channel", nil)
	r.RemoteAddr = "172.20.0.1:54321"
	r.Header.Set("CF-Connecting-IP", "8.8.8.8")
	r.Header.Set("X-Forwarded-For", "8.8.8.8")
	r.Header.Set("X-Real-IP", "8.8.8.8")
	if proxyExternalIP(r, trusted) != "" {
		t.Fatal("arbitrary forwarding header trusted")
	}
	r.Header.Set(proxyClientIPHeader, "8.8.4.4")
	if proxyExternalIP(r, netip.Addr{}) != "" || proxyExternalIP(r, trusted) != "8.8.4.4" {
		t.Fatal("explicit trust gate failed")
	}
	r.RemoteAddr = "172.20.0.2:54321"
	if proxyExternalIP(r, trusted) != "" {
		t.Fatal("untrusted peer accepted")
	}
	r.RemoteAddr = "172.20.0.1:54321"
	for _, raw := range []string{"", "8.8.4.4,8.8.8.8", "192.168.1.1", "127.0.0.1", "100.64.0.1", "192.0.2.1", "169.254.1.1", "224.0.0.1", "0.0.0.0", "::1", "fc00::1", "2001:db8::1", "fe80::1", "8.8.4.4:80"} {
		r.Header.Set(proxyClientIPHeader, raw)
		if proxyExternalIP(r, trusted) != "" {
			t.Fatal("malformed or non-public address accepted")
		}
	}
	r.Header.Set(proxyClientIPHeader, "2606:4700:4700::1111")
	if proxyExternalIP(r, trusted) != "2606:4700:4700::1111" {
		t.Fatal("valid IPv6 address rejected")
	}
	r.Header.Add(proxyClientIPHeader, "8.8.4.4")
	if proxyExternalIP(r, trusted) != "" {
		t.Fatal("duplicate proxy header accepted")
	}
}
