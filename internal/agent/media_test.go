package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/media"
)

func syntheticToken(n int) string {
	return base64.RawURLEncoding.EncodeToString(make([]byte, n))
}

type senderFixture struct {
	h       *media.Hub
	session media.Session
	tickets media.Tickets
	server  *httptest.Server
	state   State
}

func newSenderFixture(t *testing.T) *senderFixture {
	t.Helper()
	f := &senderFixture{h: media.NewHub()}
	t.Cleanup(f.h.Close)
	binding := media.Binding{Operator: "synthetic-login", Device: syntheticToken(16), Generation: 1}
	var err error
	f.session, err = f.h.Request(binding)
	if err != nil {
		t.Fatal(err)
	}
	f.tickets, err = f.h.Approve(f.session.ID, binding.Device, binding.Generation)
	if err != nil {
		t.Fatal(err)
	}
	f.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		agent := r.URL.Path == "/api/v1/media/agent"
		viewer := r.URL.Path == "/viewer"
		if (!agent && !viewer) ||
			(agent && (r.Header.Get("Authorization") != "Bearer "+syntheticToken(32) || len(r.Header.Values("Origin")) != 0 || r.Header.Get("X-AllMy-Media-Session") != f.session.ID)) ||
			(viewer && r.Header.Get("Authorization") != "Bearer synthetic-viewer") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{media.Protocol}, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		if agent {
			_, err = f.h.AttachAgent(f.session.ID, binding.Device, binding.Generation, r.Header.Get("X-AllMy-Media-Ticket"), conn)
		} else {
			_, err = f.h.AttachViewer(f.session.ID, binding.Operator, r.Header.Get("X-AllMy-Media-Ticket"), conn)
		}
		if err != nil {
			_ = conn.CloseNow()
		}
	}))
	f.state = State{Origin: f.server.URL, ID: binding.Device, Credential: syntheticToken(32)}
	t.Cleanup(func() {
		f.h.Close()
		f.server.Close()
	})
	return f
}

func (f *senderFixture) grant() MediaGrant {
	return MediaGrant{Session: f.session.ID, Ticket: f.tickets.Agent}
}

func (f *senderFixture) viewer(t *testing.T) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, strings.Replace(f.server.URL, "https://", "wss://", 1)+"/viewer", &websocket.DialOptions{
		HTTPClient: f.server.Client(),
		HTTPHeader: http.Header{
			"Authorization":        {"Bearer synthetic-viewer"},
			"X-AllMy-Media-Ticket": {f.tickets.Viewer},
		},
		Subprotocols: []string{media.Protocol},
	})
	if err != nil {
		t.Fatal("viewer dial failed")
	}
	c.SetReadLimit(media.MaxMessageSize)
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func awaitSender(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(8 * time.Second):
		t.Fatal("sender did not terminate")
		return nil
	}
}

func TestMediaSenderConsentAndActivation(t *testing.T) {
	f := newSenderFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var started atomic.Bool
	source := func(ctx context.Context, consume func(capture.Frame) error) error {
		started.Store(true)
		if err := consume(capture.Frame{Width: 32, Height: 16, Pixels: make([]byte, 32*16*4)}); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	if err := RunMediaSender(ctx, f.state, f.grant(), f.server.Client(), func() bool { return false }, source); err == nil || started.Load() {
		t.Fatal("denied local permission initiated capture")
	}
	done := make(chan error, 1)
	go func() {
		done <- RunMediaSender(ctx, f.state, f.grant(), f.server.Client(), func() bool { return true }, source)
	}()
	// With no viewer attached, even an approved agent must not capture.
	select {
	case err := <-done:
		t.Fatalf("sender ended before viewer attached: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if started.Load() {
		t.Fatal("capture started before both role attachments")
	}
	viewer := f.viewer(t)
	readCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	kind, data, err := viewer.Read(readCtx)
	if err != nil || kind != websocket.MessageBinary {
		t.Fatal("missing synthetic media frame")
	}
	h, payload, err := media.ParseFrame(data)
	if err != nil || h.Sequence != 1 || h.Width != 32 || h.Height != 16 {
		t.Fatal("unexpected frame metadata")
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(payload))
	if err != nil || config.Width != 32 || config.Height != 16 || !started.Load() {
		t.Fatal("invalid encoded frame")
	}
	ack, _ := media.MarshalAck(h.Sequence)
	if err := viewer.Write(readCtx, websocket.MessageBinary, ack[:]); err != nil {
		t.Fatal("viewer ACK failed")
	}
	f.h.StopDevice(f.session.Binding.Device)
	_ = awaitSender(t, done)
	f.h.Close()
}

func TestMediaSenderCanceledBeforeActivation(t *testing.T) {
	f := newSenderFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var started atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- RunMediaSender(ctx, f.state, f.grant(), f.server.Client(), func() bool { return true }, func(context.Context, func(capture.Frame) error) error {
			started.Store(true)
			return nil
		})
	}()
	cancel()
	_ = awaitSender(t, done)
	if started.Load() {
		t.Fatal("canceled sender captured a frame")
	}
}

func TestMediaSenderRejectsInvalidStart(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{media.Protocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Write(ctx, websocket.MessageBinary, []byte{'A', 'M', 1, 99})
	}))
	defer server.Close()
	state := State{Origin: server.URL, ID: syntheticToken(16), Credential: syntheticToken(32)}
	grant := MediaGrant{Session: syntheticToken(32), Ticket: syntheticToken(32)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	called := false
	err := RunMediaSender(ctx, state, grant, server.Client(), func() bool { return true }, func(context.Context, func(capture.Frame) error) error {
		called = true
		return nil
	})
	if err == nil || called {
		t.Fatal("invalid activation allowed capture")
	}
}

func TestSecureSenderRejectsWrongProof(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{media.SecureProtocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Write(ctx, websocket.MessageBinary, make([]byte, media.ProofSize))
	}))
	defer server.Close()
	state := State{Origin: server.URL, ID: syntheticToken(16), Credential: syntheticToken(32)}
	grant := MediaGrant{Session: syntheticToken(32), Ticket: syntheticToken(32)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	called := false
	err := RunSecureMediaSender(ctx, state, grant, server.Client(), func() bool { return true }, func(context.Context, func(capture.Frame) error) error {
		called = true
		return nil
	}, bytes.Repeat([]byte{7}, media.SecretSize))
	if err == nil || called {
		t.Fatal("invalid viewer proof allowed capture")
	}
}

func TestMediaSenderSkipsIdenticalFrames(t *testing.T) {
	f := newSenderFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	source := func(ctx context.Context, consume func(capture.Frame) error) error {
		pixels := make([]byte, 32*16*4)
		frame := capture.Frame{Width: 32, Height: 16, Pixels: pixels}
		for i := 0; i < 4; i++ {
			if i == 3 {
				for j := range pixels {
					pixels[j] = 255
				}
			}
			if err := consume(frame); err != nil {
				return err
			}
			timer := time.NewTimer(150 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
	go func() {
		done <- RunMediaSender(ctx, f.state, f.grant(), f.server.Client(), func() bool { return true }, source)
	}()
	viewer := f.viewer(t)
	readCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	for seq := uint64(1); seq <= 2; seq++ {
		kind, data, err := viewer.Read(readCtx)
		if err != nil || kind != websocket.MessageBinary {
			t.Fatal("missing changed frame")
		}
		h, payload, err := media.ParseFrame(data)
		if err != nil || h.Sequence != seq {
			t.Fatal("unexpected sequence")
		}
		img, err := jpeg.Decode(bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		red, _, _, _ := img.At(0, 0).RGBA()
		if (seq == 1 && red != 0) || (seq == 2 && red < 60000) {
			t.Fatal("identical frame sent or final changed frame lost")
		}
		ack, _ := media.MarshalAck(seq)
		if err := viewer.Write(readCtx, websocket.MessageBinary, ack[:]); err != nil {
			t.Fatal(err)
		}
	}
	f.h.StopDevice(f.session.Binding.Device)
	_ = awaitSender(t, done)
}
