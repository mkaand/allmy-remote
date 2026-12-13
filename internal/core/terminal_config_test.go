package core

import "testing"

func TestTerminalConfigOptIn(t *testing.T) {
	for _, tt := range []struct {
		flag, origin, proxy string
		valid, enabled      bool
	}{
		{"", "https://remote.example.com", "", true, false},
		{"false", "https://remote.example.com", "", true, false},
		{"yes", "https://remote.example.com", "", false, false},
		{"true", "https://remote.example.com", "", false, false},
		{"true", "https://localhost", "127.0.0.1", false, false},
		{"true", "http://127.0.0.1:8080", "172.19.0.1", false, false},
		{"true", "https://remote.example.com", "172.19.0.1", true, true},
	} {
		cfg, err := LoadConfig(func(key string) string {
			switch key {
			case "ALLMY_TERMINAL_ENABLED":
				return tt.flag
			case "ALLMY_ORIGIN":
				return tt.origin
			case "ALLMY_TRUSTED_PROXY_IP":
				return tt.proxy
			default:
				return ""
			}
		})
		if (err == nil) != tt.valid || cfg.TerminalEnabled != tt.enabled || cfg.MediaEnabled {
			t.Fatalf("flag %q: enabled=%v, media=%v, err=%v", tt.flag, cfg.TerminalEnabled, cfg.MediaEnabled, err)
		}
	}
}
