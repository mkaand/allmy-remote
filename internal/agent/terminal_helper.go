package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// TerminalHelperState is separate from State; its credential must eventually
// be stored only in a privileged OS-protected location. This prototype does
// not persist it, elevate a process, start a shell or run a control worker.
type TerminalHelperState struct {
	Origin     string `json:"origin"`
	Device     string `json:"device"`
	Credential string `json:"credential"`
}

func helperToken(value, prefix string) bool {
	raw, ok := strings.CutPrefix(value, prefix)
	return ok && token(raw, 32)
}

func (s TerminalHelperState) Valid() bool {
	origin, err := Origin(s.Origin)
	return err == nil && origin == s.Origin && token(s.Device, 16) && helperToken(s.Credential, "th1.")
}

func helperPost(ctx context.Context, base *http.Client, origin, path, credential string, body any) (*http.Response, error) {
	if base == nil {
		return nil, errors.New("helper transport unavailable")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, errors.New("invalid helper request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("invalid helper request")
	}
	req.Header.Set("Content-Type", "application/json")
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	// Do not send normal agent/browser cookies or follow redirects.
	c := client(base)
	c.Jar = nil
	return c.Do(req)
}

func EnrollTerminalHelper(ctx context.Context, origin, grant, platform string, base *http.Client) (TerminalHelperState, error) {
	return enrollTerminalHelper(ctx, origin, grant, platform, "", base)
}

func enrollTerminalHelper(ctx context.Context, origin, grant, platform, device string, base *http.Client) (TerminalHelperState, error) {
	origin, err := Origin(origin)
	if err != nil || !helperToken(grant, "thg1.") || (platform != "windows" && platform != "linux") || (device != "" && !token(device, 16)) {
		return TerminalHelperState{}, errors.New("invalid helper enrollment")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	input := map[string]string{"grant": grant, "platform": platform}
	if device != "" {
		input["device"] = device
	}
	res, err := helperPost(ctx, base, origin, "/api/v1/terminal/helper/enroll", "", input)
	if err != nil {
		return TerminalHelperState{}, errors.New("helper enrollment unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return TerminalHelperState{}, ErrDenied
	}
	var result struct {
		Device     string `json:"device"`
		Credential string `json:"credential"`
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 1025))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF {
		return TerminalHelperState{}, errors.New("invalid helper enrollment response")
	}
	state := TerminalHelperState{Origin: origin, Device: result.Device, Credential: result.Credential}
	if !state.Valid() || (device != "" && state.Device != device) {
		return TerminalHelperState{}, errors.New("invalid helper identity")
	}
	return state, nil
}

func (s TerminalHelperState) Verify(ctx context.Context, base *http.Client) error {
	if !s.Valid() {
		return ErrDenied
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := helperPost(ctx, base, s.Origin, "/api/v1/terminal/helper/verify", s.Credential, map[string]string{"device": s.Device})
	if err != nil {
		return errors.New("helper authentication unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ErrDenied
	}
	var result struct {
		Status string `json:"status"`
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 1025))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF || result.Status != "authenticated" {
		return ErrDenied
	}
	return nil
}
