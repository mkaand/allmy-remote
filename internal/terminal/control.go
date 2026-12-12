package terminal

const ControlProtocol = "allmy.control.terminal.v1"
const CombinedControlProtocol = "allmy.control.desktop-terminal.v1"

// Offer belongs only to a negotiated terminal-capable control connection.
// ConnectionKey and SessionSecret are short-lived and must never be logged.
type Offer struct {
	Session       string `json:"session"`
	ConnectionKey string `json:"connection_key"`
	SessionSecret string `json:"session_secret"`
}
