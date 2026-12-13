package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/media"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

// RunIsolatedTerminalHelper is a loopback TLS integration primitive. It is
// intentionally unavailable for public origins and has no production caller.
// The injected process is synthetic in integration tests. A real privileged
// executable must independently establish its protected local consent,
// identity, environment and credential storage before any production wiring.
// One control connection owns one worker; cancellation joins native cleanup.
func RunIsolatedTerminalHelper(parent context.Context, state TerminalHelperState, base *http.Client, allowed func() bool, start TerminalStarter, online func()) error {
	if !state.Valid() || !media.IsolatedOrigin(state.Origin) || base == nil ||
		allowed == nil || start == nil || parent.Err() != nil || !allowed() {
		return ErrDenied
	}
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	c := client(base)
	c.Jar = nil
	dialCtx, finish := context.WithTimeout(ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(state.Origin, "https")+"/api/v1/terminal/helper/channel", &websocket.DialOptions{
		HTTPClient:      c,
		HTTPHeader:      http.Header{"Authorization": {"Bearer " + state.Credential}},
		Subprotocols:    []string{terminal.HelperControlProtocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	finish()
	if err != nil {
		return errors.New("helper channel unavailable")
	}
	defer conn.CloseNow()
	if conn.Subprotocol() != terminal.HelperControlProtocol {
		return ErrDenied
	}
	conn.SetReadLimit(4096)
	workers.Add(1)
	go func() {
		defer workers.Done()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !allowed() {
					cancel()
					return
				}
			}
		}
	}()
	if _, err := helperExchange(ctx, conn, "hello"); err != nil {
		return err
	}
	if ctx.Err() != nil || !allowed() {
		return ErrDenied
	}
	if online != nil {
		online()
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	results := make(chan error, 1)
	active := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-results:
			active = false
			if err != nil {
				return err
			}
		case <-ticker.C:
			offer, err := helperExchange(ctx, conn, "heartbeat")
			if err != nil {
				return err
			}
			if offer == nil {
				continue
			}
			// A stale or overlapping offer cannot start another process.
			if active || !allowed() {
				return ErrDenied
			}
			active = true
			workers.Add(1)
			go func(o terminal.Offer) {
				defer workers.Done()
				results <- runHelperOffer(ctx, state, c, o, allowed, start)
			}(*offer)
		}
	}
}

func helperExchange(ctx context.Context, conn *websocket.Conn, kind string) (*terminal.Offer, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, errors.New("helper message ID unavailable")
	}
	id := base64.RawURLEncoding.EncodeToString(raw[:])
	body, _ := json.Marshal(message{Version: 1, Type: kind, ID: id})
	work, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := conn.Write(work, websocket.MessageText, body); err != nil {
		return nil, errors.New("helper control write failed")
	}
	typ, data, err := conn.Read(work)
	var ack message
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err != nil || typ != websocket.MessageText || dec.Decode(&ack) != nil || dec.Decode(new(any)) != io.EOF ||
		ack.Version != 1 || ack.Type != kind+"_ack" || ack.ID != id || ack.CorrelationID != id || ack.Payload != nil || ack.Offer != nil {
		return nil, errors.New("invalid helper control response")
	}
	if o := ack.TerminalOffer; o != nil {
		if kind != "heartbeat" || o.Mode != terminal.ModeElevated || !token(o.Session, 32) ||
			!token(o.ConnectionKey, 32) || !token(o.SessionSecret, terminal.SecretSize) {
			return nil, errors.New("invalid elevated offer")
		}
	}
	return ack.TerminalOffer, nil
}

func runHelperOffer(ctx context.Context, state TerminalHelperState, c *http.Client, offer terminal.Offer, allowed func() bool, start TerminalStarter) error {
	if !state.Valid() || !media.IsolatedOrigin(state.Origin) || offer.Mode != terminal.ModeElevated ||
		!token(offer.Session, 32) || !token(offer.ConnectionKey, 32) || !token(offer.SessionSecret, terminal.SecretSize) ||
		ctx.Err() != nil || !allowed() {
		return ErrDenied
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(offer.SessionSecret)
	if err != nil || len(secret) != terminal.SecretSize {
		clear(secret)
		return ErrDenied
	}
	defer clear(secret)
	work, cancel := context.WithTimeout(ctx, 5*time.Second)
	body, _ := json.Marshal(map[string]string{"session": offer.Session})
	req, err := http.NewRequestWithContext(work, http.MethodPost, state.Origin+"/api/v1/terminal/approve", bytes.NewReader(body))
	if err != nil {
		cancel()
		return ErrDenied
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+state.Credential)
	req.Header.Set("X-AllMy-Terminal-Control-Key", offer.ConnectionKey)
	res, err := c.Do(req)
	if err != nil {
		cancel()
		return ErrDenied
	}
	var grant struct {
		Session string        `json:"session"`
		Ticket  string        `json:"ticket"`
		Mode    terminal.Mode `json:"mode"`
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 1025))
	dec.DisallowUnknownFields()
	valid := res.StatusCode == http.StatusOK && dec.Decode(&grant) == nil && dec.Decode(new(any)) == io.EOF &&
		grant.Mode == terminal.ModeElevated && grant.Session == offer.Session && token(grant.Ticket, 32)
	_ = res.Body.Close()
	cancel()
	if !valid || ctx.Err() != nil || !allowed() {
		return ErrDenied
	}
	dialCtx, finish := context.WithTimeout(ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(state.Origin, "https")+"/api/v1/terminal/agent", &websocket.DialOptions{
		HTTPClient: c,
		HTTPHeader: http.Header{
			"Authorization":            {"Bearer " + state.Credential},
			"X-AllMy-Terminal-Session": {grant.Session},
			"X-AllMy-Terminal-Ticket":  {grant.Ticket},
		},
		Subprotocols:    []string{terminal.Protocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	finish()
	if err != nil {
		return errors.New("helper terminal attachment failed")
	}
	defer conn.CloseNow()
	if conn.Subprotocol() != terminal.Protocol {
		return ErrDenied
	}
	return runTerminalMode(ctx, conn, grant.Session, secret, terminal.ModeElevated, allowed, start)
}
