package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

// A deterministic PTY substitute exercises the actual agent, TLS
// coordinator, role tickets, relay and encrypted endpoint. Native PTY
// behavior is tested separately on each supported operating system.
type integrationTerminal struct {
	reader *io.PipeReader
	writer *io.PipeWriter
	sizes  chan [2]uint16
	closed chan struct{}
	once   sync.Once
}

func (p *integrationTerminal) Read(b []byte) (int, error)  { return p.reader.Read(b) }
func (p *integrationTerminal) Write(b []byte) (int, error) { return p.writer.Write(b) }
func (p *integrationTerminal) Resize(columns, rows uint16) error {
	select {
	case p.sizes <- [2]uint16{columns, rows}:
		return nil
	case <-p.closed:
		return io.ErrClosedPipe
	}
}
func (p *integrationTerminal) Wait() (int, error) {
	<-p.closed
	return 0, nil
}
func (p *integrationTerminal) Close() error {
	p.once.Do(func() {
		_ = p.reader.Close()
		_ = p.writer.Close()
		close(p.closed)
	})
	return nil
}

func TestAuthenticatedTerminalEndToEnd(t *testing.T) {
	f := newInteractiveFixture(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	online := make(chan struct{})
	started := make(chan struct{})
	result := make(chan error, 1)
	done := make(chan error, 1)
	reader, writer := io.Pipe()
	pty := &integrationTerminal{reader: reader, writer: writer, sizes: make(chan [2]uint16, 1), closed: make(chan struct{})}
	defer pty.Close()
	go func() {
		done <- agent.RunWithInteractive(ctx, f.state, f.server.Client(), func(message string) {
			if strings.HasPrefix(message, "Connected") {
				select {
				case <-online:
				default:
					close(online)
				}
			}
		}, nil, nil, func(control context.Context, request agent.TerminalRequest) {
			result <- request.Run(control, func() bool { return true }, func(_ context.Context, columns, rows uint16) (agent.TerminalProcess, error) {
				close(started)
				return pty, nil
			})
		})
	}()
	mediaAwait(t, online)
	var response map[string]string
	f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID}, 201, &response)
	id := response["session"]
	secret, err := base64.RawURLEncoding.Strict().DecodeString(response["session_secret"])
	if err != nil || len(secret) != terminal.SecretSize {
		t.Fatal("invalid terminal secret")
	}
	defer clear(secret)
	var ticket string
	deadline := time.Now().Add(25 * time.Second)
	for ticket == "" && time.Now().Before(deadline) {
		var status map[string]string
		f.post(t, "/api/v1/terminal/status", terminalInput{Session: id}, 200, &status)
		ticket = status["ticket"]
		if ticket == "" {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if len(ticket) != 43 {
		t.Fatal("agent did not approve terminal")
	}
	select {
	case <-started:
		t.Fatal("shell started before browser attached")
	default:
	}
	work, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	viewer, _, err := websocket.Dial(work, "wss"+strings.TrimPrefix(f.server.URL, "https")+"/api/v1/terminal/viewer", &websocket.DialOptions{
		HTTPClient: f.server.Client(),
		HTTPHeader: http.Header{
			"Origin": {f.server.URL},
			"Cookie": {f.cookie.Name + "=" + f.cookie.Value},
		},
		Subprotocols:    []string{terminal.Protocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.CloseNow()
	viewer.SetReadLimit(terminal.MaxPacketSize)
	attach, _ := json.Marshal(map[string]string{"session": id, "ticket": ticket})
	if err := viewer.Write(work, websocket.MessageText, attach); err != nil {
		t.Fatal(err)
	}
	out, err := terminal.NewStream(secret, id, terminal.BrowserToAgent, true)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	in, err := terminal.NewStream(secret, id, terminal.AgentToBrowser, false)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	select {
	case <-started:
		t.Fatal("shell started before authenticated Ready")
	default:
	}
	send := func(kind terminal.Kind, data []byte) {
		t.Helper()
		var packet []byte
		var err error
		if kind == terminal.Ready {
			packet, err = out.SealReady()
		} else {
			packet, err = out.Seal(kind, data)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := viewer.Write(work, websocket.MessageBinary, packet); err != nil {
			t.Fatal(err)
		}
	}
	receive := func(want terminal.Kind) []byte {
		t.Helper()
		typ, packet, err := viewer.Read(work)
		if err != nil || typ != websocket.MessageBinary {
			t.Fatalf("terminal packet unavailable: %v", err)
		}
		kind, data, err := in.Open(packet)
		if err != nil || kind != want {
			t.Fatalf("terminal response mismatch: %v", err)
		}
		return data
	}
	send(terminal.Ready, nil)
	receive(terminal.Ready)
	mediaAwait(t, started)
	size, err := terminal.EncodeResize(120, 40)
	if err != nil {
		t.Fatal(err)
	}
	send(terminal.Resize, size[:])
	select {
	case got := <-pty.sizes:
		if got != [2]uint16{120, 40} {
			t.Fatal("terminal resize mismatch")
		}
	case <-work.Done():
		t.Fatal("terminal resize unavailable")
	}
	payload := []byte("allmy-integration")
	send(terminal.Input, payload)
	if got := receive(terminal.Output); !bytes.Equal(got, payload) {
		t.Fatal("terminal echo mismatch")
	}
	// Device revocation must invalidate the active endpoint and join its
	// worker. No new request may be admitted using this enrollment.
	f.post(t, "/api/v1/devices/"+f.state.ID+"/revoke", struct{}{}, 200, nil)
	mediaAwait(t, pty.closed)
	select {
	case <-result:
	case <-time.After(8 * time.Second):
		t.Fatal("terminal worker did not release")
	}
	f.post(t, "/api/v1/terminal/status", terminalInput{Session: id}, 403, nil)
	f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID}, 409, nil)
	cancel()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("agent control worker did not release")
	}
}

func TestIsolatedElevatedHelperEndToEnd(t *testing.T) {
	f := newHelperFixture(t)
	terminalControl(t, f, terminal.ControlProtocol)
	var enrollment struct {
		Grant string `json:"grant"`
	}
	f.post(t, "/api/v1/terminal/helper/grant", map[string]string{"device": f.state.ID}, 201, &enrollment)
	helper, err := agent.EnrollTerminalHelper(context.Background(), f.server.URL, enrollment.Grant, "windows", f.server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	online := make(chan struct{})
	started := make(chan struct{})
	done := make(chan error, 1)
	reader, writer := io.Pipe()
	pty := &integrationTerminal{reader: reader, writer: writer, sizes: make(chan [2]uint16, 1), closed: make(chan struct{})}
	defer pty.Close()
	go func() {
		done <- agent.RunIsolatedTerminalHelper(ctx, helper, f.server.Client(), func() bool { return true }, func(_ context.Context, columns, rows uint16) (agent.TerminalProcess, error) {
			close(started)
			return pty, nil
		}, func() { close(online) })
	}()
	mediaAwait(t, online)
	var response map[string]string
	f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID, "mode": "elevated"}, 201, &response)
	if response["mode"] != "elevated" {
		t.Fatal("wrong elevated mode")
	}
	id := response["session"]
	secret, err := base64.RawURLEncoding.Strict().DecodeString(response["session_secret"])
	if err != nil || len(secret) != terminal.SecretSize {
		t.Fatal("invalid terminal secret")
	}
	defer clear(secret)
	var ticket string
	deadline := time.Now().Add(25 * time.Second)
	for ticket == "" && time.Now().Before(deadline) {
		var status map[string]string
		f.post(t, "/api/v1/terminal/status", terminalInput{Session: id}, 200, &status)
		ticket = status["ticket"]
		if ticket == "" {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if len(ticket) != 43 {
		t.Fatal("agent did not approve terminal")
	}
	select {
	case <-started:
		t.Fatal("shell started before browser attached")
	default:
	}
	work, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	viewer, _, err := websocket.Dial(work, "wss"+strings.TrimPrefix(f.server.URL, "https")+"/api/v1/terminal/viewer", &websocket.DialOptions{
		HTTPClient: f.server.Client(),
		HTTPHeader: http.Header{
			"Origin": {f.server.URL},
			"Cookie": {f.cookie.Name + "=" + f.cookie.Value},
		},
		Subprotocols:    []string{terminal.Protocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.CloseNow()
	viewer.SetReadLimit(terminal.MaxPacketSize)
	attach, _ := json.Marshal(map[string]string{"session": id, "ticket": ticket})
	if err := viewer.Write(work, websocket.MessageText, attach); err != nil {
		t.Fatal(err)
	}
	out, err := terminal.NewModeStream(secret, id, terminal.BrowserToAgent, true, terminal.ModeElevated)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	in, err := terminal.NewModeStream(secret, id, terminal.AgentToBrowser, false, terminal.ModeElevated)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	select {
	case <-started:
		t.Fatal("shell started before authenticated Ready")
	default:
	}
	send := func(kind terminal.Kind, data []byte) {
		t.Helper()
		var packet []byte
		var err error
		if kind == terminal.Ready {
			packet, err = out.SealReady()
		} else {
			packet, err = out.Seal(kind, data)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := viewer.Write(work, websocket.MessageBinary, packet); err != nil {
			t.Fatal(err)
		}
	}
	receive := func(want terminal.Kind) []byte {
		t.Helper()
		typ, packet, err := viewer.Read(work)
		if err != nil || typ != websocket.MessageBinary {
			t.Fatalf("terminal packet unavailable: %v", err)
		}
		kind, data, err := in.Open(packet)
		if err != nil || kind != want {
			t.Fatalf("terminal response mismatch: %v", err)
		}
		return data
	}
	send(terminal.Ready, nil)
	receive(terminal.Ready)
	mediaAwait(t, started)
	size, err := terminal.EncodeResize(120, 40)
	if err != nil {
		t.Fatal(err)
	}
	send(terminal.Resize, size[:])
	select {
	case got := <-pty.sizes:
		if got != [2]uint16{120, 40} {
			t.Fatal("terminal resize mismatch")
		}
	case <-work.Done():
		t.Fatal("terminal resize unavailable")
	}
	payload := []byte("allmy-integration")
	send(terminal.Input, payload)
	if got := receive(terminal.Output); !bytes.Equal(got, payload) {
		t.Fatal("terminal echo mismatch")
	}
	// Revoking only the helper must end its session without revoking the
	// standard device. The helper worker must join process cleanup.
	f.post(t, "/api/v1/terminal/helper/revoke", map[string]string{"device": f.state.ID}, 200, nil)
	mediaAwait(t, pty.closed)
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("helper runtime did not release")
	}
	f.post(t, "/api/v1/terminal/status", terminalInput{Session: id}, 403, nil)
	f.post(t, "/api/v1/terminal/request", map[string]string{"device": f.state.ID, "mode": "elevated"}, 409, nil)
	if err := helper.Verify(ctx, f.server.Client()); err == nil {
		t.Fatal("revoked helper authenticated")
	}
}
