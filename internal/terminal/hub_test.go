package terminal

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/media"
)

func terminalSocket(t *testing.T, protocol string) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:    []string{protocol},
			CompressionMode: websocket.CompressionDisabled,
		})
		if err == nil {
			accepted <- c
		}
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{Subprotocols: []string{protocol}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.CloseNow() })
	select {
	case peer := <-accepted:
		t.Cleanup(func() { _ = peer.CloseNow() })
		return client, peer
	case <-ctx.Done():
		t.Fatal("socket acceptance timed out")
		return nil, nil
	}
}

func hubStreams(t *testing.T, id string, d Direction) (*Stream, *Stream) {
	t.Helper()
	secret := bytes.Repeat([]byte{0x33}, SecretSize)
	s, err := NewStream(secret, id, d, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewStream(secret, id, d, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	t.Cleanup(r.Close)
	return s, r
}

func relayExchange(t *testing.T, ctx context.Context, from, to *websocket.Conn, s, r *Stream, kind Kind, data []byte) {
	t.Helper()
	var p []byte
	var err error
	if kind == Ready {
		p, err = s.SealReady()
	} else {
		p, err = s.Seal(kind, data)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := from.Write(ctx, websocket.MessageBinary, p); err != nil {
		t.Fatal(err)
	}
	typ, got, err := to.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || !bytes.Equal(p, got) {
		t.Fatalf("relay changed packet: %v", err)
	}
	k, plain, err := r.Open(got)
	if err != nil || k != kind || !bytes.Equal(plain, data) {
		t.Fatalf("endpoint rejected packet: %v", err)
	}
}

func TestTerminalHubDuplex(t *testing.T) {
	h := NewHub()
	defer h.Close()
	b := media.Binding{Device: "device", Operator: "operator", Generation: 7}
	s, err := h.Request(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Request(b); err == nil {
		t.Fatal("second session accepted")
	}
	tickets, err := h.Approve(s.ID, b.Device, b.Generation)
	if err != nil {
		t.Fatal(err)
	}
	agent, agentPeer := terminalSocket(t, Protocol)
	viewer, viewerPeer := terminalSocket(t, Protocol)
	if _, err := h.AttachAgent(s.ID, b.Device, b.Generation+1, tickets.Agent, agentPeer); err == nil {
		t.Fatal("stale generation accepted")
	}
	if _, err := h.AttachAgent(s.ID, b.Device, b.Generation, tickets.Viewer, agentPeer); err == nil {
		t.Fatal("viewer ticket accepted as agent")
	}
	if _, err := h.AttachAgent(s.ID, b.Device, b.Generation, tickets.Agent, agentPeer); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AttachViewer(s.ID, "other", tickets.Viewer, viewerPeer); err == nil {
		t.Fatal("wrong operator accepted")
	}
	if _, err := h.AttachViewer(s.ID, b.Operator, tickets.Viewer, viewerPeer); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bs, ar := hubStreams(t, s.ID, BrowserToAgent)
	as, br := hubStreams(t, s.ID, AgentToBrowser)
	relayExchange(t, ctx, viewer, agent, bs, ar, Ready, nil)
	relayExchange(t, ctx, agent, viewer, as, br, Ready, nil)
	relayExchange(t, ctx, viewer, agent, bs, ar, Input, []byte("test input"))
	relayExchange(t, ctx, agent, viewer, as, br, Output, []byte("test output"))
	dims, _ := EncodeResize(80, 24)
	relayExchange(t, ctx, viewer, agent, bs, ar, Resize, dims[:])
	relayExchange(t, ctx, agent, viewer, as, br, Exit, []byte{0, 0, 0, 7})
	select {
	case <-s.Done:
	case <-ctx.Done():
		t.Fatal("exit did not end session")
	}
}

func TestTerminalHubPurposeIsolation(t *testing.T) {
	h := NewHub()
	defer h.Close()
	desktop := media.NewManager()
	defer desktop.Close()
	b := media.Binding{Device: "device", Operator: "operator", Generation: 1}
	d, err := desktop.Request(b)
	if err != nil {
		t.Fatal(err)
	}
	dt, err := desktop.Approve(d.ID, b.Device, b.Generation)
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.Request(b)
	if err != nil {
		t.Fatal(err)
	}
	tt, err := h.Approve(s.ID, b.Device, b.Generation)
	if err != nil {
		t.Fatal(err)
	}
	_, peer := terminalSocket(t, Protocol)
	if _, err := h.AttachAgent(d.ID, b.Device, b.Generation, dt.Agent, peer); err == nil {
		t.Fatal("desktop session accepted")
	}
	if _, err := h.AttachAgent(s.ID, b.Device, b.Generation, dt.Agent, peer); err == nil {
		t.Fatal("desktop ticket accepted")
	}
	_, wrong := terminalSocket(t, media.SecureProtocol)
	if _, err := h.AttachAgent(s.ID, b.Device, b.Generation, tt.Agent, wrong); err == nil {
		t.Fatal("desktop subprotocol accepted")
	}
	if _, err := h.AttachAgent(s.ID, b.Device, b.Generation, tt.Agent, peer); err != nil {
		t.Fatal(err)
	}
	h.StopConnection(b.Device, b.Generation)
	select {
	case <-s.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("connection loss did not end session")
	}
}

func TestTerminalRelayRejectsInvalidFirstPacket(t *testing.T) {
	agent, agentPeer := terminalSocket(t, Protocol)
	viewer, viewerPeer := terminalSocket(t, Protocol)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runRelay(ctx, agentPeer, viewerPeer)
	}()
	id := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	as, _ := hubStreams(t, id, AgentToBrowser)
	p, err := as.SealReady()
	if err != nil {
		t.Fatal(err)
	}
	if err := viewer.Write(ctx, websocket.MessageBinary, p); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("wrong direction did not terminate relay")
	}
	_ = agent.CloseNow()
}
