package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

type fakeTerminal struct {
	reader     *io.PipeReader
	writer     *io.PipeWriter
	input      chan []byte
	resize     chan [2]uint16
	done       chan struct{}
	closeOnce  sync.Once
	closeCount atomic.Int32
	block      bool
}

func newFakeTerminal(block bool) *fakeTerminal {
	r, w := io.Pipe()
	return &fakeTerminal{
		reader: r, writer: w, input: make(chan []byte, 1),
		resize: make(chan [2]uint16, 1), done: make(chan struct{}), block: block,
	}
}

func (f *fakeTerminal) Read(p []byte) (int, error) {
	return f.reader.Read(p)
}

func (f *fakeTerminal) Write(p []byte) (int, error) {
	select {
	case f.input <- bytes.Clone(p):
	case <-f.done:
		return 0, io.ErrClosedPipe
	}
	if f.block {
		<-f.done
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func (f *fakeTerminal) Resize(columns, rows uint16) error {
	select {
	case f.resize <- [2]uint16{columns, rows}:
		return nil
	case <-f.done:
		return io.ErrClosedPipe
	}
}

func (f *fakeTerminal) Wait() (int, error) { return 7, nil }

func (f *fakeTerminal) Close() error {
	f.closeCount.Add(1)
	f.closeOnce.Do(func() {
		close(f.done)
		_ = f.reader.Close()
		_ = f.writer.Close()
	})
	return nil
}

func endpointSocket(t *testing.T, ctx context.Context, secret []byte, allowed func() bool, start TerminalStarter) (*websocket.Conn, <-chan error) {
	t.Helper()
	return endpointModeSocket(t, ctx, secret, terminal.ModeStandard, allowed, start)
}

func endpointModeSocket(t *testing.T, ctx context.Context, secret []byte, mode terminal.Mode, allowed func() bool, start TerminalStarter) (*websocket.Conn, <-chan error) {
	t.Helper()
	result := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:    []string{terminal.Protocol},
			CompressionMode: websocket.CompressionDisabled,
		})
		if err != nil {
			result <- err
			return
		}
		defer conn.CloseNow()
		result <- runTerminalMode(ctx, conn, testToken(32), secret, mode, allowed, start)
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		Subprotocols: []string{terminal.Protocol},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	conn.SetReadLimit(terminal.MaxPacketSize)
	return conn, result
}

func endpointStreams(t *testing.T, secret []byte) (*terminal.Stream, *terminal.Stream) {
	t.Helper()
	send, err := terminal.NewStream(secret, testToken(32), terminal.BrowserToAgent, true)
	if err != nil {
		t.Fatal(err)
	}
	recv, err := terminal.NewStream(secret, testToken(32), terminal.AgentToBrowser, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(send.Close)
	t.Cleanup(recv.Close)
	return send, recv
}

func endpointSend(t *testing.T, ctx context.Context, c *websocket.Conn, s *terminal.Stream, kind terminal.Kind, data []byte) {
	t.Helper()
	var p []byte
	var err error
	if kind == terminal.Ready {
		p, err = s.SealReady()
	} else {
		p, err = s.Seal(kind, data)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageBinary, p); err != nil {
		t.Fatal(err)
	}
}

func endpointReceive(t *testing.T, ctx context.Context, c *websocket.Conn, s *terminal.Stream, expected terminal.Kind) []byte {
	t.Helper()
	kind, packet, err := c.Read(ctx)
	if err != nil || kind != websocket.MessageBinary {
		t.Fatalf("terminal packet read: %v", err)
	}
	k, data, err := s.Open(packet)
	if err != nil || k != expected {
		t.Fatalf("unexpected terminal message %d: %v", k, err)
	}
	return data
}

func TestTerminalEndpointDuplex(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	secret := bytes.Repeat([]byte{0x12}, terminal.SecretSize)
	f := newFakeTerminal(false)
	started := make(chan [2]uint16, 1)
	conn, result := endpointSocket(t, ctx, secret, func() bool { return true }, func(_ context.Context, columns, rows uint16) (TerminalProcess, error) {
		started <- [2]uint16{columns, rows}
		return f, nil
	})
	send, recv := endpointStreams(t, secret)
	select {
	case <-started:
		t.Fatal("shell started before proof")
	default:
	}
	endpointSend(t, ctx, conn, send, terminal.Ready, nil)
	endpointReceive(t, ctx, conn, recv, terminal.Ready)
	select {
	case dims := <-started:
		if dims != [2]uint16{80, 24} {
			t.Fatal("unexpected initial size")
		}
	case <-ctx.Done():
		t.Fatal("shell not started")
	}
	endpointSend(t, ctx, conn, send, terminal.Input, []byte("test input"))
	select {
	case got := <-f.input:
		if string(got) != "test input" {
			t.Fatal("input changed")
		}
	case <-ctx.Done():
		t.Fatal("input not delivered")
	}
	dims, _ := terminal.EncodeResize(120, 40)
	endpointSend(t, ctx, conn, send, terminal.Resize, dims[:])
	select {
	case got := <-f.resize:
		if got != [2]uint16{120, 40} {
			t.Fatal("resize changed")
		}
	case <-ctx.Done():
		t.Fatal("resize not delivered")
	}
	go func() {
		_, _ = f.writer.Write([]byte("test output"))
		_ = f.writer.Close()
	}()
	if got := endpointReceive(t, ctx, conn, recv, terminal.Output); string(got) != "test output" {
		t.Fatal("output changed")
	}
	if got := endpointReceive(t, ctx, conn, recv, terminal.Exit); len(got) != 4 || binary.BigEndian.Uint32(got) != 7 {
		t.Fatal("exit status changed")
	}
	select {
	case err := <-result:
		if err != nil || f.closeCount.Load() != 1 {
			t.Fatalf("terminal cleanup: %v, closes=%d", err, f.closeCount.Load())
		}
	case <-ctx.Done():
		t.Fatal("endpoint did not exit")
	}
}

func TestTerminalEndpointWrongProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var started atomic.Bool
	conn, result := endpointSocket(t, ctx, bytes.Repeat([]byte{1}, terminal.SecretSize), func() bool { return true }, func(context.Context, uint16, uint16) (TerminalProcess, error) {
		started.Store(true)
		return newFakeTerminal(false), nil
	})
	send, _ := endpointStreams(t, bytes.Repeat([]byte{2}, terminal.SecretSize))
	endpointSend(t, ctx, conn, send, terminal.Ready, nil)
	select {
	case err := <-result:
		if err == nil || started.Load() {
			t.Fatal("invalid proof launched a shell")
		}
	case <-ctx.Done():
		t.Fatal("invalid proof was not rejected")
	}
}

func TestTerminalEndpointPermissionWithdrawal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	secret := bytes.Repeat([]byte{3}, terminal.SecretSize)
	var allowed atomic.Bool
	allowed.Store(true)
	f := newFakeTerminal(true)
	conn, result := endpointSocket(t, ctx, secret, allowed.Load, func(context.Context, uint16, uint16) (TerminalProcess, error) {
		return f, nil
	})
	send, recv := endpointStreams(t, secret)
	endpointSend(t, ctx, conn, send, terminal.Ready, nil)
	endpointReceive(t, ctx, conn, recv, terminal.Ready)
	endpointSend(t, ctx, conn, send, terminal.Input, []byte("blocked write"))
	select {
	case <-f.input:
	case <-ctx.Done():
		t.Fatal("write did not begin")
	}
	allowed.Store(false)
	select {
	case err := <-result:
		if err == nil || f.closeCount.Load() != 1 {
			t.Fatalf("permission withdrawal cleanup: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("blocked input prevented cleanup")
	}
}

func TestElevatedEndpointRejectsStandardProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	secret := bytes.Repeat([]byte{4}, terminal.SecretSize)
	var started atomic.Bool
	conn, result := endpointModeSocket(t, ctx, secret, terminal.ModeElevated, func() bool { return true }, func(context.Context, uint16, uint16) (TerminalProcess, error) {
		started.Store(true)
		return newFakeTerminal(false), nil
	})
	send, _ := endpointStreams(t, secret)
	endpointSend(t, ctx, conn, send, terminal.Ready, nil)
	select {
	case err := <-result:
		if err == nil || started.Load() {
			t.Fatal("standard proof launched an elevated endpoint")
		}
	case <-ctx.Done():
		t.Fatal("cross-mode proof was not rejected")
	}
}

func TestElevatedEndpointProofAndCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	secret := bytes.Repeat([]byte{5}, terminal.SecretSize)
	var allowed atomic.Bool
	allowed.Store(true)
	p := newFakeTerminal(true)
	var started atomic.Bool
	conn, result := endpointModeSocket(t, ctx, secret, terminal.ModeElevated, allowed.Load, func(context.Context, uint16, uint16) (TerminalProcess, error) {
		started.Store(true)
		return p, nil
	})
	send, err := terminal.NewModeStream(secret, testToken(32), terminal.BrowserToAgent, true, terminal.ModeElevated)
	if err != nil {
		t.Fatal(err)
	}
	defer send.Close()
	recv, err := terminal.NewModeStream(secret, testToken(32), terminal.AgentToBrowser, false, terminal.ModeElevated)
	if err != nil {
		t.Fatal(err)
	}
	defer recv.Close()
	if started.Load() {
		t.Fatal("endpoint started before proof")
	}
	endpointSend(t, ctx, conn, send, terminal.Ready, nil)
	endpointReceive(t, ctx, conn, recv, terminal.Ready)
	if !started.Load() {
		t.Fatal("matching proof did not start fixture")
	}
	endpointSend(t, ctx, conn, send, terminal.Input, []byte("fixture input"))
	select {
	case <-p.input:
	case <-ctx.Done():
		t.Fatal("input not delivered")
	}
	allowed.Store(false)
	select {
	case err := <-result:
		if err == nil || p.closeCount.Load() != 1 {
			t.Fatalf("elevated fixture cleanup: %v, closes=%d", err, p.closeCount.Load())
		}
	case <-ctx.Done():
		t.Fatal("elevated fixture did not stop")
	}
}
