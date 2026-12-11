package media

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/coder/websocket"
)

func TestDiagnosticErrorRedactsPeerData(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "completed"},
		{context.Canceled, "canceled"},
		{context.DeadlineExceeded, "deadline"},
		{ErrFrame, "invalid_frame"},
		{io.EOF, "eof"},
		{errors.New("synthetic private error text"), "error"},
		{websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "synthetic private reason"}, "websocket_close_1000"},
	} {
		if got := DiagnosticError(tc.err); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
}
