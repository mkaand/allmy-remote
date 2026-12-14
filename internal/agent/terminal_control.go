package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

// TerminalHandler runs on the same exclusive, cancellable worker as desktop.
// A native GUI must enforce its own explicit permission and local Stop.
type TerminalHandler func(context.Context, TerminalRequest)

type TerminalRequest struct {
	state  State
	offer  terminal.Offer
	client *http.Client
	used   *atomic.Bool
}

func (r TerminalRequest) call(ctx context.Context, path string) (*http.Response, error) {
	if !r.state.Valid() || r.client == nil || !r.offer.Mode.StandardOnly() || !token(r.offer.Session, 32) ||
		!token(r.offer.ConnectionKey, 32) || !token(r.offer.SessionSecret, terminal.SecretSize) {
		return nil, errors.New("invalid terminal request")
	}
	body, _ := json.Marshal(map[string]string{"session": r.offer.Session})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.state.Origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("terminal control unavailable")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.state.Credential)
	req.Header.Set("X-AllMy-Terminal-Control-Key", r.offer.ConnectionKey)
	res, err := client(r.client).Do(req)
	if err != nil {
		return nil, errors.New("terminal control unavailable")
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return nil, errors.New("terminal control denied")
	}
	return res, nil
}

func (r TerminalRequest) stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := r.call(ctx, "/api/v1/terminal/agent-stop")
	if err == nil {
		_ = res.Body.Close()
	}
}

// Run approves and attaches exactly once, only while the caller's local
// authorization gate permits it. The starter is not called before the
// authenticated browser Ready proof. The caller must cancel on local Stop
// or opt-out and must keep allowed safe for concurrent reads.
func (r TerminalRequest) Run(ctx context.Context, allowed func() bool, start TerminalStarter) error {
	if r.used == nil || !r.used.CompareAndSwap(false, true) || !r.offer.Mode.StandardOnly() || allowed == nil || start == nil ||
		ctx.Err() != nil || !allowed() {
		return errors.New("terminal permission denied")
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(r.offer.SessionSecret)
	if err != nil || len(secret) != terminal.SecretSize {
		clear(secret)
		return errors.New("invalid terminal secret")
	}
	defer clear(secret)
	approvalCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	res, err := r.call(approvalCtx, "/api/v1/terminal/approve")
	if err != nil {
		cancel()
		return err
	}
	var grant struct {
		Session string `json:"session"`
		Ticket  string `json:"ticket"`
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 1025))
	dec.DisallowUnknownFields()
	valid := dec.Decode(&grant) == nil && dec.Decode(new(any)) == io.EOF &&
		grant.Session == r.offer.Session && token(grant.Ticket, 32)
	_ = res.Body.Close()
	cancel()
	if !valid || ctx.Err() != nil || !allowed() {
		return errors.New("terminal approval denied")
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(r.state.Origin, "https")+"/api/v1/terminal/agent", &websocket.DialOptions{
		HTTPClient: client(r.client),
		HTTPHeader: http.Header{
			"Authorization":            {"Bearer " + r.state.Credential},
			"X-AllMy-Terminal-Session": {grant.Session},
			"X-AllMy-Terminal-Ticket":  {grant.Ticket},
		},
		Subprotocols:    []string{terminal.Protocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	cancelDial()
	if err != nil {
		return errors.New("terminal attachment failed")
	}
	defer conn.CloseNow()
	if conn.Subprotocol() != terminal.Protocol {
		return errors.New("terminal protocol denied")
	}
	return runTerminal(ctx, conn, grant.Session, secret, allowed, start)
}
