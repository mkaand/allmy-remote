package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strconv"

	"github.com/coder/websocket"
)

// DiagnosticRef is a one-way correlation label, not a session ID or credential.
func DiagnosticRef(session string) string {
	if len(session) != 43 {
		return "invalid"
	}
	sum := sha256.Sum256([]byte("allmy-media-diagnostic-v1:" + session))
	return hex.EncodeToString(sum[:8])
}

// DiagnosticError returns only bounded classifications, never peer-controlled
// close messages, URLs, request headers, error strings or credentials.
func DiagnosticError(err error) string {
	switch {
	case err == nil:
		return "completed"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, ErrFrame):
		return "invalid_frame"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	}
	if code := websocket.CloseStatus(err); code >= 1000 && code <= 4999 {
		return "websocket_close_" + strconv.Itoa(int(code))
	}
	return "error"
}
