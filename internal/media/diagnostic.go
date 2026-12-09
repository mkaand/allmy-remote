package media

import (
	"crypto/sha256"
	"encoding/hex"
)

// DiagnosticRef is a one-way correlation label, not a session ID or credential.
func DiagnosticRef(session string) string {
	if len(session) != 43 {
		return "invalid"
	}
	sum := sha256.Sum256([]byte("allmy-media-diagnostic-v1:" + session))
	return hex.EncodeToString(sum[:8])
}
