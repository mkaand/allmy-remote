package media

import (
	"net"
	"net/url"
)

const ControlProtocol = "allmy.control.media.v1"
const SecureControlProtocol = "allmy.control.media.v2"
const AutomaticControlProtocol = "allmy.control.media.v3"

// Offer is carried only in a negotiated heartbeat acknowledgement.
// ConnectionKey is a short-lived proof of the current control connection;
// it is not a device credential and must never be logged or persisted.
type Offer struct {
	Session       string `json:"session"`
	ConnectionKey string `json:"connection_key"`
	Secure        bool   `json:"secure,omitempty"`
	SessionSecret string `json:"session_secret,omitempty"`
}

// IsolatedOrigin is deliberately narrower than the normal HTTPS origin.
// Legacy plaintext fixtures are restricted to loopback TLS.
func IsolatedOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
}
