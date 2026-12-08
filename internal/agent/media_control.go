package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/mkaand/allmy-remote/internal/media"
)

// ViewHandler is called on a bounded worker tied to the control connection.
// Paired devices may automatically accept authenticated view requests.
// Keep a visible Stop UI and return on cancellation.
type ViewHandler func(context.Context, ViewRequest)

type ViewRequest struct {
	state  State
	offer  media.Offer
	client *http.Client
}

func (r ViewRequest) Secure() bool { return r.offer.Secure }

// AutomaticSecret returns the fresh server-provisioned session key material.
// It is never persisted or displayed; the trusted self-hosted server knows it.
func (r ViewRequest) AutomaticSecret() ([]byte, error) {
	secret, err := base64.RawURLEncoding.Strict().DecodeString(r.offer.SessionSecret)
	if err != nil || !r.offer.Secure || len(secret) != media.SecretSize || base64.RawURLEncoding.EncodeToString(secret) != r.offer.SessionSecret {
		clear(secret)
		return nil, errors.New("automatic media unavailable")
	}
	return secret, nil
}

func (r ViewRequest) call(ctx context.Context, path string) (*http.Response, error) {
	if !r.state.Valid() || (!r.offer.Secure && !media.IsolatedOrigin(r.state.Origin)) || !token(r.offer.Session, 32) || !token(r.offer.ConnectionKey, 32) || r.client == nil {
		return nil, errors.New("invalid view request")
	}
	body, _ := json.Marshal(map[string]string{"session": r.offer.Session})
	req, err := http.NewRequestWithContext(ctx, "POST", r.state.Origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("media control unavailable")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.state.Credential)
	req.Header.Set("X-AllMy-Control-Key", r.offer.ConnectionKey)
	res, err := client(r.client).Do(req)
	if err != nil {
		return nil, errors.New("media control unavailable")
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return nil, errors.New("media control denied")
	}
	return res, nil
}

// Approve binds the one-use attachment to the current enrolled connection.
func (r ViewRequest) Approve(ctx context.Context) (MediaGrant, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := r.call(ctx, "/api/v1/media/approve")
	if err != nil {
		return MediaGrant{}, err
	}
	defer res.Body.Close()
	var result struct {
		Session string `json:"session"`
		Ticket  string `json:"ticket"`
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 1025))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF || result.Session != r.offer.Session || !token(result.Ticket, 32) {
		return MediaGrant{}, errors.New("invalid media grant")
	}
	return MediaGrant{Session: result.Session, Ticket: result.Ticket}, nil
}

func (r ViewRequest) stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := r.call(ctx, "/api/v1/media/agent-stop")
	if err == nil {
		_ = res.Body.Close()
	}
}
