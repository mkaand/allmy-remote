// Package agent implements the explicitly enrolled native client.
package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	randv2 "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/media"
	"github.com/mkaand/allmy-remote/internal/telemetry"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

type State struct {
	Origin     string `json:"origin"`
	ID         string `json:"id"`
	Credential string `json:"credential"`
}

var ErrDenied = errors.New("access denied; check enrollment or access policy")

func Origin(value string) (string, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return "", errors.New("server must be an HTTPS origin without a path or credentials")
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func token(value string, size int) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(b) == size && base64.RawURLEncoding.EncodeToString(b) == value
}

func (s State) Valid() bool {
	o, err := Origin(s.Origin)
	return err == nil && o == s.Origin && token(s.ID, 16) && token(s.Credential, 32)
}

// Disable redirects, including cross-origin redirects, for every secret-bearing request.
func client(base *http.Client) *http.Client {
	c := *base
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func Enroll(ctx context.Context, origin, grant string, base *http.Client) (State, error) {
	return EnrollPlatform(ctx, origin, grant, "windows", base)
}

// EnrollPlatform preserves the shared HTTPS enrollment contract for native agents.
func EnrollPlatform(ctx context.Context, origin, grant, platform string, base *http.Client) (State, error) {
	if platform != "windows" && platform != "linux" {
		return State{}, errors.New("unsupported agent platform")
	}
	origin, err := Origin(origin)
	if err != nil || !token(grant, 32) {
		return State{}, errors.New("invalid server or enrollment grant")
	}
	body, _ := json.Marshal(map[string]string{"grant": grant, "platform": platform})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", origin+"/api/v1/enrollment/exchange", bytes.NewReader(body))
	if err != nil {
		return State{}, errors.New("invalid enrollment request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client(base).Do(req)
	if err != nil {
		return State{}, errors.New("enrollment connection failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 201 {
		return State{}, fmt.Errorf("enrollment rejected (HTTP %d)", res.StatusCode)
	}
	var result struct {
		ID         string `json:"id"`
		Credential string `json:"credential"`
		Platform   string `json:"platform"`
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 4097))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF {
		return State{}, errors.New("invalid enrollment response")
	}
	s := State{Origin: origin, ID: result.ID, Credential: result.Credential}
	if result.Platform != platform || !s.Valid() {
		return State{}, errors.New("invalid enrollment identity")
	}
	return s, nil
}

type message struct {
	Version       int               `json:"version"`
	Type          string            `json:"type"`
	ID            string            `json:"id"`
	CorrelationID string            `json:"correlation_id,omitempty"`
	Payload       *telemetry.Sample `json:"payload,omitempty"`
	Offer         *media.Offer      `json:"offer,omitempty"`
	TerminalOffer *terminal.Offer   `json:"terminal_offer,omitempty"`
}

func exchange(ctx context.Context, conn *websocket.Conn, kind string, sample *telemetry.Sample) error {
	_, err := exchangeOffer(ctx, conn, kind, sample, false)
	return err
}

func exchangeOffer(ctx context.Context, conn *websocket.Conn, kind string, sample *telemetry.Sample, negotiated bool) (*media.Offer, error) {
	ack, err := exchangeInteractive(ctx, conn, kind, sample, negotiated, false)
	return ack.Offer, err
}

func exchangeInteractive(ctx context.Context, conn *websocket.Conn, kind string, sample *telemetry.Sample, mediaNegotiated, terminalNegotiated bool) (message, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return message{}, errors.New("message ID unavailable")
	}
	id := base64.RawURLEncoding.EncodeToString(raw[:])
	body, _ := json.Marshal(message{Version: 1, Type: kind, ID: id, Payload: sample})
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, body); err != nil {
		return message{}, errors.New("channel write failed")
	}
	typ, data, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		return message{}, errors.New("channel acknowledgement missing")
	}
	var ack message
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&ack) != nil || dec.Decode(new(any)) != io.EOF || ack.Version != 1 || ack.Type != kind+"_ack" || ack.ID != id || ack.CorrelationID != id || ack.Payload != nil {
		return message{}, errors.New("invalid channel acknowledgement")
	}
	if ack.Offer != nil && (!mediaNegotiated || kind != "heartbeat" || !token(ack.Offer.Session, 32) || !token(ack.Offer.ConnectionKey, 32)) {
		return message{}, errors.New("invalid media offer")
	}
	if ack.TerminalOffer != nil {
		o := ack.TerminalOffer
		if !terminalNegotiated || kind != "heartbeat" || ack.Offer != nil ||
			!o.Mode.StandardOnly() || !token(o.Session, 32) || !token(o.ConnectionKey, 32) || !token(o.SessionSecret, terminal.SecretSize) {
			return message{}, errors.New("invalid terminal offer")
		}
	}
	return ack, nil
}

func session(ctx context.Context, s State, base *http.Client, online func(), collect func() telemetry.Metrics) error {
	return sessionMedia(ctx, s, base, online, collect, nil)
}

func sessionMedia(ctx context.Context, s State, base *http.Client, online func(), collect func() telemetry.Metrics, handle ViewHandler) error {
	return sessionInteractive(ctx, s, base, online, collect, handle, nil)
}

func sessionInteractive(ctx context.Context, s State, base *http.Client, online func(), collect func() telemetry.Metrics, handle ViewHandler, handleTerminal TerminalHandler) error {
	headers := http.Header{"Authorization": {"Bearer " + s.Credential}}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	var localIP string
	var ipMu sync.Mutex
	var protocols []string
	if collect != nil {
		protocols = []string{telemetry.Protocol}
		dialCtx = httptrace.WithClientTrace(dialCtx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			if addr, ok := info.Conn.LocalAddr().(*net.TCPAddr); ok {
				ipMu.Lock()
				localIP = telemetry.Address(addr.IP.String())
				ipMu.Unlock()
			}
		}})
	}
	if handle != nil {
		mediaProtocols := []string{media.AutomaticControlProtocol}
		if media.IsolatedOrigin(s.Origin) {
			mediaProtocols = append(mediaProtocols, media.SecureControlProtocol, media.ControlProtocol)
		}
		protocols = append(mediaProtocols, protocols...)
	}
	if handleTerminal != nil {
		terminalProtocols := []string{terminal.ControlProtocol}
		if handle != nil {
			terminalProtocols = append([]string{terminal.CombinedControlProtocol}, terminalProtocols...)
		}
		protocols = append(terminalProtocols, protocols...)
	}
	conn, response, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(s.Origin, "https")+"/api/v1/device/channel", &websocket.DialOptions{
		HTTPClient: client(base), HTTPHeader: headers, Subprotocols: protocols,
	})
	cancel()
	if err != nil {
		if response != nil && (response.StatusCode == 401 || response.StatusCode == 403 || response.StatusCode/100 == 3) {
			return ErrDenied
		}
		return errors.New("channel connection failed")
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 << 10)
	if err := exchange(ctx, conn, "hello", nil); err != nil {
		return err
	}
	online()
	combined := conn.Subprotocol() == terminal.CombinedControlProtocol
	terminalNegotiated := handleTerminal != nil && (combined || conn.Subprotocol() == terminal.ControlProtocol)
	automatic := combined || conn.Subprotocol() == media.AutomaticControlProtocol
	secureControl := automatic || conn.Subprotocol() == media.SecureControlProtocol
	mediaNegotiated := handle != nil && (secureControl || (media.IsolatedOrigin(s.Origin) && conn.Subprotocol() == media.ControlProtocol))
	negotiated := collect != nil && (conn.Subprotocol() == telemetry.Protocol || mediaNegotiated || terminalNegotiated)
	controlCtx, cancelControl := context.WithCancel(ctx)
	var remoteWorkers sync.WaitGroup
	defer func() {
		cancelControl()
		remoteWorkers.Wait()
	}()
	busy := make(chan struct{}, 1)
	if negotiated {
		_ = collect() // Establish the CPU counter baseline.
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			var sample *telemetry.Sample
			if negotiated {
				ipMu.Lock()
				address := localIP
				ipMu.Unlock()
				sample = &telemetry.Sample{Metrics: collect(), InternalIP: address}
			}
			ack, err := exchangeInteractive(ctx, conn, "heartbeat", sample, mediaNegotiated, terminalNegotiated)
			if err != nil {
				return err
			}
			if offer := ack.Offer; offer != nil {
				if (automatic && !token(offer.SessionSecret, 16)) || (!automatic && offer.SessionSecret != "") {
					return errors.New("invalid automatic media offer")
				}
				if secureControl && !offer.Secure {
					return errors.New("plaintext media offer denied")
				}
				select {
				case busy <- struct{}{}:
					request := ViewRequest{state: s, offer: *offer, client: base}
					remoteWorkers.Add(1)
					go func() {
						defer remoteWorkers.Done()
						defer func() { <-busy }()
						handle(controlCtx, request)
						if controlCtx.Err() == nil {
							request.stop(controlCtx)
						}
					}()
				default:
					// Older media-only callers retain their existing behavior.
					// An interactive worker may still be draining a terminal.
					if handleTerminal == nil {
						return errors.New("overlapping media offer")
					}
					ViewRequest{state: s, offer: *offer, client: base}.stop(controlCtx)
				}
			}
			if offer := ack.TerminalOffer; offer != nil {
				request := TerminalRequest{state: s, offer: *offer, client: base, used: new(atomic.Bool)}
				select {
				case busy <- struct{}{}:
					remoteWorkers.Add(1)
					go func() {
						defer remoteWorkers.Done()
						defer func() { <-busy }()
						handleTerminal(controlCtx, request)
						if controlCtx.Err() == nil {
							request.stop(controlCtx)
						}
					}()
				default:
					// A closing desktop or terminal still owns the worker.
					// Deny the new offer without killing the existing session.
					request.stop(controlCtx)
				}
			}
		}
	}
}

// Run never executes inbound commands. It accepts only acknowledgements to its own messages.
func Run(ctx context.Context, s State, base *http.Client, report func(string)) error {
	return RunWithTelemetry(ctx, s, base, report, nil)
}

// RunWithTelemetry sends measurements only when the server negotiates support.
func RunWithTelemetry(ctx context.Context, s State, base *http.Client, report func(string), collect func() telemetry.Metrics) error {
	return runWithRetry(ctx, s, base, report, collect, waitRetry)
}

func waitRetry(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

// RunWithMedia preserves the legacy heartbeat protocol unless the HTTPS
// peer explicitly negotiates media offers. Public origins require v2. The callback must
// return on control-context cancellation, including while consent is pending.
func RunWithMedia(ctx context.Context, s State, base *http.Client, report func(string), collect func() telemetry.Metrics, handle ViewHandler) error {
	return runWithRetryMedia(ctx, s, base, report, collect, waitRetry, handle)
}

func runWithRetry(ctx context.Context, s State, base *http.Client, report func(string), collect func() telemetry.Metrics, wait func(context.Context, time.Duration) bool) error {
	return runWithRetryMedia(ctx, s, base, report, collect, wait, nil)
}

func runWithRetryMedia(ctx context.Context, s State, base *http.Client, report func(string), collect func() telemetry.Metrics, wait func(context.Context, time.Duration) bool, handle ViewHandler) error {
	return runWithRetryInteractive(ctx, s, base, report, collect, wait, handle, nil)
}

// RunWithInteractive advertises terminal only when an explicitly enabled
// native caller supplies a terminal handler. Changing the opt-in must cancel
// the old control connection and start a new one with the new capability.
func RunWithInteractive(ctx context.Context, s State, base *http.Client, report func(string), collect func() telemetry.Metrics, view ViewHandler, terminalHandler TerminalHandler) error {
	return runWithRetryInteractive(ctx, s, base, report, collect, waitRetry, view, terminalHandler)
}

func runWithRetryInteractive(ctx context.Context, s State, base *http.Client, report func(string), collect func() telemetry.Metrics, wait func(context.Context, time.Duration) bool, handle ViewHandler, handleTerminal TerminalHandler) error {
	if !s.Valid() {
		return errors.New("invalid saved enrollment")
	}
	delay := time.Second
	deniedDelay := time.Minute
	for ctx.Err() == nil {
		err := sessionInteractive(ctx, s, base, func() {
			delay = time.Second
			deniedDelay = time.Minute
			report("Connected; heartbeat only.")
		}, collect, handle, handleTerminal)
		if ctx.Err() != nil {
			break
		}
		// A denial may be transient (for example a proxy starting up).
		// Never re-enroll, follow redirects or weaken TLS. The server
		// remains the authority on whether this credential is accepted.
		interval := delay
		if errors.Is(err, ErrDenied) {
			report("access denied; retrying slowly.")
			interval = deniedDelay
			deniedDelay = min(5*time.Minute, 2*deniedDelay)
		} else {
			report("Disconnected; retrying.")
		}
		delay = min(60*time.Second, 2*delay)
		jittered := interval/2 + time.Duration(randv2Int(int64(interval/2)+1))
		if !wait(ctx, jittered) {
			return nil
		}
	}
	return nil
}

func randv2Int(n int64) int64 { return randv2.Int64N(n) }
