package core

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/mkaand/allmy-remote/internal/media"
)

// Config holds the local-only development listener settings.
type Config struct {
	Address         string
	DataDir         string
	Origin          string
	TrustedProxyIP  netip.Addr
	MediaEnabled    bool
	TerminalEnabled bool
}

// LoadConfig allows only loopback listeners unless explicitly overridden for
// isolated containers. This does not make the preview suitable for public use.
func LoadConfig(getenv func(string) string) (Config, error) {
	address := strings.TrimSpace(getenv("ALLMY_LISTEN"))
	if address == "" {
		address = "127.0.0.1:8080"
	}

	allow := strings.TrimSpace(getenv("ALLMY_ALLOW_NON_LOOPBACK"))
	if allow != "" && allow != "true" && allow != "false" {
		return Config{}, fmt.Errorf("invalid ALLMY_ALLOW_NON_LOOPBACK value")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return Config{}, fmt.Errorf("ALLMY_LISTEN must contain an IP address and port")
	}
	ip := net.ParseIP(host)
	n, err := strconv.Atoi(port)
	if ip == nil || err != nil || n < 1 || n > 65535 {
		return Config{}, fmt.Errorf("ALLMY_LISTEN must contain an IP address and valid port")
	}
	if !ip.IsLoopback() && allow != "true" {
		return Config{}, fmt.Errorf("non-loopback listener requires explicit isolated-container opt-in")
	}
	dir := strings.TrimSpace(getenv("ALLMY_DATA_DIR"))
	if dir == "" {
		dir = "data"
	}
	origin := strings.TrimSpace(getenv("ALLMY_ORIGIN"))
	if origin == "" {
		origin = "http://localhost:8080"
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return Config{}, fmt.Errorf("ALLMY_ORIGIN must be an absolute origin without path")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return Config{}, fmt.Errorf("ALLMY_ORIGIN requires HTTPS outside loopback")
	}
	trusted, err := trustedProxyIP(strings.TrimSpace(getenv("ALLMY_TRUSTED_PROXY_IP")))
	if err != nil {
		return Config{}, err
	}
	mediaFlag := strings.TrimSpace(getenv("ALLMY_MEDIA_ENABLED"))
	if mediaFlag != "" && mediaFlag != "true" && mediaFlag != "false" {
		return Config{}, fmt.Errorf("invalid ALLMY_MEDIA_ENABLED value")
	}
	if mediaFlag == "true" && (!trusted.IsValid() || u.Scheme != "https" || media.IsolatedOrigin(origin)) {
		return Config{}, fmt.Errorf("media requires a public HTTPS origin and an explicit trusted proxy")
	}
	terminalFlag := strings.TrimSpace(getenv("ALLMY_TERMINAL_ENABLED"))
	if terminalFlag != "" && terminalFlag != "true" && terminalFlag != "false" {
		return Config{}, fmt.Errorf("invalid ALLMY_TERMINAL_ENABLED value")
	}
	if terminalFlag == "true" && (!trusted.IsValid() || u.Scheme != "https" || media.IsolatedOrigin(origin)) {
		return Config{}, fmt.Errorf("terminal requires a public HTTPS origin and an explicit trusted proxy")
	}
	return Config{Address: address, DataDir: dir, Origin: origin, TrustedProxyIP: trusted, MediaEnabled: mediaFlag == "true", TerminalEnabled: terminalFlag == "true"}, nil
}
