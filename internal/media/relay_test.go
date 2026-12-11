package media

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type fixture struct {
	h       *Hub
	s       Session
	tickets Tickets
	server  *httptest.Server
	origin  string
}

// The only HTTP media endpoints in this increment live in this test fixture.
// Fixed synthetic identities are never derived from client payloads. This is
// not the application's cookie/registry/control authentication integration.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{h: NewHub()}
	var err error
	f.s, err = f.h.Request(Binding{"synthetic-login", "synthetic-device", 1})
	if err != nil {
		t.Fatal(err)
	}
	f.tickets, err = f.h.Approve(f.s.ID, f.s.Binding.Device, f.s.Binding.Generation)
	if err != nil {
		t.Fatal(err)
	}
	f.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent := r.URL.Path == "/agent"
		viewer := r.URL.Path == "/viewer"
		auth := r.Header.Values("Authorization")
		origin := r.Header.Values("Origin")
		ticket := r.Header.Values("X-Test-Ticket")
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || len(auth) != 1 || len(ticket) != 1 ||
			(!agent && !viewer) ||
			(agent && (auth[0] != "Bearer synthetic-agent" || len(origin) != 0)) ||
			(viewer && (auth[0] != "Bearer synthetic-viewer" || len(origin) != 1 || origin[0] != f.origin)) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:    []string{Protocol},
			CompressionMode: websocket.CompressionDisabled,
		})
		if err != nil {
			return
		}
		if agent {
			_, err = f.h.AttachAgent(f.s.ID, f.s.Binding.Device, f.s.Binding.Generation, ticket[0], conn)
		} else {
			_, err = f.h.AttachViewer(f.s.ID, f.s.Binding.Operator, ticket[0], conn)
		}
		if err != nil {
			_ = conn.CloseNow()
		}
	}))
	f.origin = "https://" + f.server.Listener.Addr().String()
	f.server.StartTLS()
	t.Cleanup(func() {
		f.h.Close()
		f.server.Close()
	})
	return f
}

func (f *fixture) dial(t *testing.T, role, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	header := http.Header{
		"Authorization": {"Bearer synthetic-" + role},
		"X-Test-Ticket": {token},
	}
	if role == "viewer" {
		header.Set("Origin", f.origin)
	}
	c, _, err := websocket.Dial(ctx, strings.Replace(f.server.URL, "https://", "wss://", 1)+"/"+role, &websocket.DialOptions{
		HTTPClient:      f.server.Client(),
		HTTPHeader:      header,
		Subprotocols:    []string{Protocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		t.Fatal("fixture dial failed")
	}
	c.SetReadLimit(MaxMessageSize)
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func waitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(8 * time.Second):
		t.Fatal("session signal timed out")
	}
}

func (f *fixture) connect(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	agent := f.dial(t, "agent", f.tickets.Agent)
	viewer := f.dial(t, "viewer", f.tickets.Viewer)
	waitSignal(t, f.s.Ready)
	start := StartMessage()
	if !bytes.Equal(readBinary(t, agent), start[:]) {
		t.Fatal("missing activation message")
	}
	return agent, viewer
}

func makeMessage(t *testing.T, n uint64, payload []byte) []byte {
	t.Helper()
	h, err := MarshalHeader(Header{Sequence: n, Width: 1280, Height: 720, Length: uint32(len(payload))})
	if err != nil {
		t.Fatal(err)
	}
	return append(h[:], payload...)
}

func writeBinary(t *testing.T, c *websocket.Conn, msg []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, msg); err != nil {
		t.Fatal("binary write failed")
	}
}

func readBinary(t *testing.T, c *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	kind, data, err := c.Read(ctx)
	if err != nil || kind != websocket.MessageBinary {
		t.Fatal("binary read failed")
	}
	return data
}

func acknowledge(t *testing.T, c *websocket.Conn, seq uint64) {
	t.Helper()
	ack, err := MarshalAck(seq)
	if err != nil {
		t.Fatal(err)
	}
	writeBinary(t, c, ack[:])
}

func TestFrameQueueLatestAndClear(t *testing.T) {
	q := newFrameQueue()
	for i := uint64(1); i <= 100; i++ {
		buf := <-q.free
		buf[0] = byte(i)
		q.publish(packet{buf[:1], i})
		if len(q.pending) != 1 || len(q.free) != FrameBuffers-1 {
			t.Fatal("queue exceeded its fixed capacity")
		}
	}
	p := <-q.pending
	if p.seq != 100 || p.data[0] != 100 {
		t.Fatal("latest frame was not preserved")
	}
	q.release(p)
	if len(q.free) != FrameBuffers {
		t.Fatal("buffer not returned")
	}
	for _, buf := range q.buffers {
		buf[MaxMessageSize-1] = 255
	}
	owned := q.buffers
	q.clear()
	for _, buf := range owned {
		for _, b := range buf {
			if b != 0 {
				t.Fatal("owned buffer not cleared")
			}
		}
	}
}

func TestRateAdmission(t *testing.T) {
	var r frameRate
	now := time.Unix(1, 0)
	for i := 0; i < 3*MaxFPS; i++ {
		if !r.allow(now) {
			t.Fatal("bounded jitter burst rejected")
		}
	}
	if r.allow(now) || r.allow(now.Add(frameInterval/2)) || !r.allow(now.Add(frameInterval)) {
		t.Fatal("ingress abuse budget violated")
	}
	for i := 2; i <= 1000; i++ {
		if !r.allow(now.Add(time.Duration(i) * frameInterval)) {
			t.Fatal("sustainable rate rejected")
		}
	}
}

func TestRateSustainedExcessRejected(t *testing.T) {
	var r frameRate
	now := time.Unix(1, 0)
	for i := 0; i < 100; i++ {
		if !r.allow(now.Add(time.Duration(i) * frameInterval / 2)) {
			return
		}
	}
	t.Fatal("sustained excess was not rejected")
}

func TestRelayBurstRetainsLatest(t *testing.T) {
	f := newFixture(t)
	agent, viewer := f.connect(t)
	// An initial ACK plus a bounded network burst. No more frames follow,
	// so dropping the final frame would leave a permanently stale view.
	writeBinary(t, agent, makeMessage(t, 1, []byte{1}))
	_ = readBinary(t, viewer)
	acknowledge(t, viewer, 1)
	const latest = 13
	for n := uint64(2); n <= latest; n++ {
		writeBinary(t, agent, makeMessage(t, n, []byte{byte(n)}))
	}
	var previous uint64 = 1
	for previous < latest {
		h, payload, err := ParseFrame(readBinary(t, viewer))
		if err != nil || h.Sequence <= previous || h.Sequence > latest ||
			len(payload) != 1 || payload[0] != byte(h.Sequence) {
			t.Fatal("invalid coalesced frame")
		}
		previous = h.Sequence
		acknowledge(t, viewer, previous)
	}
	if signalClosed(f.s.Done) {
		t.Fatal("transient burst terminated session")
	}
	f.h.StopOperator(f.s.Binding.Operator)
	waitSignal(t, f.s.Done)
}

func TestRelayRoundTripAndStop(t *testing.T) {
	f := newFixture(t)
	agent, viewer := f.connect(t)
	for n := uint64(1); n <= 3; n++ {
		msg := makeMessage(t, n, bytes.Repeat([]byte{byte(n)}, 96<<10))
		writeBinary(t, agent, msg)
		if got := readBinary(t, viewer); !bytes.Equal(got, msg) {
			t.Fatal("relay changed opaque data")
		}
		acknowledge(t, viewer, n)
		time.Sleep(110 * time.Millisecond)
	}
	f.h.StopOperator(f.s.Binding.Operator)
	waitSignal(t, f.s.Done)
	f.h.Close()
	if len(f.h.pairs) != 0 {
		t.Fatal("relay workers not released")
	}
}

func TestRelayWrongRoleAndReplay(t *testing.T) {
	f := newFixture(t)
	wrong := f.dial(t, "viewer", f.tickets.Agent)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := wrong.Read(ctx); err == nil {
		t.Fatal("wrong role accepted")
	}
	if signalClosed(f.s.Ready) || signalClosed(f.s.Done) {
		t.Fatal("rejected attachment changed session state")
	}
	agent, viewer := f.connect(t)
	replay := f.dial(t, "viewer", f.tickets.Viewer)
	if _, _, err := replay.Read(ctx); err == nil {
		t.Fatal("replayed attachment accepted")
	}
	msg := makeMessage(t, 1, []byte{1, 2, 3})
	writeBinary(t, agent, msg)
	if !bytes.Equal(readBinary(t, viewer), msg) {
		t.Fatal("valid pair disrupted by rejected peer")
	}
	acknowledge(t, viewer, 1)
}

func TestRelayInvalidMessages(t *testing.T) {
	for _, name := range []string{"malformed", "oversized", "duplicate", "wrong-ack", "text"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			agent, viewer := f.connect(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			switch name {
			case "malformed":
				writeBinary(t, agent, []byte{1})
			case "oversized":
				msg := makeMessage(t, 1, make([]byte, MaxPayload))
				_ = agent.Write(ctx, websocket.MessageBinary, append(msg, 1))
			case "duplicate":
				msg := makeMessage(t, 1, []byte{1})
				writeBinary(t, agent, msg)
				_ = readBinary(t, viewer)
				acknowledge(t, viewer, 1)
				writeBinary(t, agent, msg)
			case "wrong-ack":
				writeBinary(t, agent, makeMessage(t, 1, []byte{1}))
				_ = readBinary(t, viewer)
				acknowledge(t, viewer, 2)
			case "text":
				_ = agent.Write(ctx, websocket.MessageText, []byte("invalid"))
			}
			waitSignal(t, f.s.Done)
			f.h.Close()
		})
	}
}

func TestRelaySlowViewer(t *testing.T) {
	f := newFixture(t)
	agent, viewer := f.connect(t)
	writeBinary(t, agent, makeMessage(t, 1, []byte{1}))
	_ = readBinary(t, viewer)
	// No ACK: the relay cannot send another frame, even when the socket is
	// writable. New complete frames replace the pending frame.
	for n := uint64(2); n <= 5; n++ {
		time.Sleep(110 * time.Millisecond)
		writeBinary(t, agent, makeMessage(t, n, []byte{byte(n)}))
	}
	waitSignal(t, f.s.Done)
	f.h.Close()
	if len(f.h.pairs) != 0 {
		t.Fatal("blocked viewer retained workers")
	}
}

func TestRelayDisconnectAndHalfAttach(t *testing.T) {
	t.Run("active disconnect", func(t *testing.T) {
		f := newFixture(t)
		agent, _ := f.connect(t)
		_ = agent.CloseNow()
		waitSignal(t, f.s.Done)
		f.h.Close()
	})
	t.Run("half attached revoke", func(t *testing.T) {
		f := newFixture(t)
		_ = f.dial(t, "agent", f.tickets.Agent)
		f.h.StopDevice(f.s.Binding.Device)
		waitSignal(t, f.s.Done)
		f.h.Close()
		if signalClosed(f.s.Ready) {
			t.Fatal("half attached session became active")
		}
	})
}

func TestRelayViewerOrigin(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, response, err := websocket.Dial(ctx, strings.Replace(f.server.URL, "https://", "wss://", 1)+"/viewer", &websocket.DialOptions{
		HTTPClient: f.server.Client(),
		HTTPHeader: http.Header{
			"Authorization": {"Bearer synthetic-viewer"},
			"X-Test-Ticket": {f.tickets.Viewer},
			"Origin":        {"https://wrong.example"},
		},
		Subprotocols: []string{Protocol},
	})
	if c != nil {
		_ = c.CloseNow()
	}
	if err == nil || response == nil || response.StatusCode != http.StatusForbidden || signalClosed(f.s.Ready) {
		t.Fatal("wrong origin was not rejected by isolated fixture")
	}
}

func TestHubExpiryAndRepeatedAdmission(t *testing.T) {
	h := NewHub()
	t.Cleanup(h.Close)
	var clock atomic.Int64
	clock.Store(100)
	h.manager.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	b := Binding{"login", "device", 1}
	for i := 0; i < 8; i++ {
		s, err := h.Request(b)
		if err != nil {
			t.Fatal(err)
		}
		clock.Add(int64(ConsentTTL.Seconds()))
		if i != 0 {
			// The first iteration exercises the periodic expiry worker.
			h.manager.Sweep()
		}
		waitSignal(t, s.Done)
		deadline := time.Now().Add(5 * time.Second)
		for {
			h.mu.Lock()
			n := len(h.pairs)
			h.mu.Unlock()
			if n == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("expired slot was not released")
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestRelayRepeatedActiveSessions(t *testing.T) {
	for i := 0; i < 5; i++ {
		f := newFixture(t)
		agent, viewer := f.connect(t)
		msg := makeMessage(t, 1, []byte{1, 2, 3})
		writeBinary(t, agent, msg)
		if !bytes.Equal(readBinary(t, viewer), msg) {
			t.Fatal("repeated session transfer failed")
		}
		acknowledge(t, viewer, 1)
		f.h.StopConnection(f.s.Binding.Device, f.s.Binding.Generation)
		waitSignal(t, f.s.Done)
		f.h.Close()
		_ = agent.CloseNow()
		_ = viewer.CloseNow()
		f.server.Close()
		if len(f.h.pairs) != 0 {
			t.Fatal("repeated session leaked slot")
		}
	}
}
