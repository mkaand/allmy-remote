package terminal

const ControlProtocol = "allmy.control.terminal.v1"
const CombinedControlProtocol = "allmy.control.desktop-terminal.v1"
const HelperControlProtocol = "allmy.control.terminal-helper.v1"

// Mode names the requested terminal privilege. Only standard is currently
// supported by the network protocol. Never fall back from elevated.
type Mode string

const (
	ModeStandard Mode = "standard"
	ModeElevated Mode = "elevated"
)

func (m Mode) StandardOnly() bool {
	return m == "" || m == ModeStandard
}

// Offer belongs only to a negotiated terminal-capable control connection.
// ConnectionKey and SessionSecret are short-lived and must never be logged.
type Offer struct {
	Session       string `json:"session"`
	ConnectionKey string `json:"connection_key"`
	SessionSecret string `json:"session_secret"`
	Mode          Mode   `json:"mode,omitempty"`
}
