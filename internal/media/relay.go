package media

import (
	"context"
	"encoding/binary"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	WriteTimeout = 3 * time.Second
	PingInterval = 5 * time.Second
	PongTimeout  = 10 * time.Second
	AckTimeout   = 3 * time.Second
	AckSize      = 12
	FrameBuffers = 3
)

// Viewer ACK is a separate binary message: AM, version 1, type 1, uint64
// sequence. The viewer sends it only after processing/discarding the frame.
// It bounds application-level in-flight frames even if TCP accepts writes.
func MarshalAck(sequence uint64) ([AckSize]byte, error) {
	var b [AckSize]byte
	if sequence == 0 {
		return b, ErrFrame
	}
	b[0], b[1], b[2], b[3] = 'A', 'M', Version, 1
	binary.BigEndian.PutUint64(b[4:], sequence)
	return b, nil
}

func parseAck(b []byte) (uint64, bool) {
	if len(b) != AckSize || b[0] != 'A' || b[1] != 'M' || b[2] != Version || b[3] != 1 {
		return 0, false
	}
	n := binary.BigEndian.Uint64(b[4:])
	return n, n != 0
}

type packet struct {
	data []byte
	seq  uint64
}

type frameQueue struct {
	buffers [FrameBuffers][]byte
	free    chan []byte
	pending chan packet
}

func newFrameQueue() *frameQueue { return newFrameQueueSize(MaxMessageSize) }

func newFrameQueueSize(size int) *frameQueue {
	q := &frameQueue{free: make(chan []byte, FrameBuffers), pending: make(chan packet, 1)}
	for i := range q.buffers {
		q.buffers[i] = make([]byte, size)
		q.free <- q.buffers[i]
	}
	return q
}

func (q *frameQueue) release(p packet) {
	clear(p.data)
	q.free <- p.data[:cap(p.data)]
}

// Single producer and single consumer. A displaced packet is never in flight.
func (q *frameQueue) publish(p packet) {
	select {
	case q.pending <- p:
		return
	default:
	}
	select {
	case old := <-q.pending:
		q.release(old)
	default:
	}
	q.pending <- p
}

func (q *frameQueue) clear() {
	for i := range q.buffers {
		clear(q.buffers[i])
		q.buffers[i] = nil
	}
}

// A burst allowance of two accommodates network jitter. Sustained admission
// is 10 frames/s; over-budget senders are disconnected, not queued.
type frameRate struct {
	last   time.Time
	credit float64
}

func (r *frameRate) allow(now time.Time) bool {
	if r.last.IsZero() {
		r.credit = 2
	} else {
		r.credit = min(2, r.credit+now.Sub(r.last).Seconds()*MaxFPS)
	}
	r.last = now
	if r.credit < 1 {
		return false
	}
	r.credit--
	return true
}

// Read a complete binary message into caller-owned bounded storage. The
// idle wait for a new message may be indefinite; ping enforces liveness.
// Once a message begins, cancellation bounds fragmented-message reads.
func readMessage(ctx context.Context, conn *websocket.Conn, buf []byte, headerSize int, secure bool) (int, error) {
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	kind, reader, err := conn.Reader(readCtx)
	if err != nil {
		return 0, err
	}
	timer := time.AfterFunc(WriteTimeout, cancel)
	defer timer.Stop()
	if kind != websocket.MessageBinary {
		return 0, ErrFrame
	}
	if _, err := io.ReadFull(reader, buf[:headerSize]); err != nil {
		return 0, err
	}
	n := headerSize
	if headerSize == HeaderSize {
		parse := ParseHeader
		if secure {
			parse = ParseSecureHeader
		}
		h, err := parse(buf[:HeaderSize])
		if err != nil {
			return 0, err
		}
		n += int(h.Length)
		if secure {
			n += TagSize
		}
		if n > len(buf) {
			return 0, ErrFrame
		}
		if _, err := io.ReadFull(reader, buf[HeaderSize:n]); err != nil {
			return 0, err
		}
	}
	var extra [1]byte
	if _, err := io.ReadFull(reader, extra[:]); err != io.EOF {
		return 0, ErrFrame
	}
	return n, nil
}

func readAgent(ctx context.Context, agent *websocket.Conn, q *frameQueue, secure bool) {
	var sequence Sequence
	var rate frameRate
	for {
		var buf []byte
		select {
		case <-ctx.Done():
			return
		case buf = <-q.free:
		}
		n, err := readMessage(ctx, agent, buf, HeaderSize, secure)
		if err != nil || ctx.Err() != nil || !rate.allow(time.Now()) {
			return
		}
		parse := ParseFrame
		if secure {
			parse = ParseSecureFrame
		}
		h, _, err := parse(buf[:n])
		if err != nil || !sequence.Accept(h.Sequence) {
			return
		}
		q.publish(packet{data: buf[:n], seq: h.Sequence})
	}
}

func readViewer(ctx context.Context, viewer *websocket.Conn, expected *atomic.Uint64, ack chan<- struct{}) {
	var buf [AckSize]byte
	for {
		if _, err := readMessage(ctx, viewer, buf[:], AckSize, false); err != nil {
			return
		}
		n, ok := parseAck(buf[:])
		if !ok || !expected.CompareAndSwap(n, 0) {
			return
		}
		select {
		case ack <- struct{}{}:
		case <-ctx.Done():
			return
		default:
			return
		}
	}
}

func writeViewer(ctx context.Context, viewer *websocket.Conn, q *frameQueue, expected *atomic.Uint64, ack <-chan struct{}) {
	for {
		var p packet
		select {
		case <-ctx.Done():
			return
		case p = <-q.pending:
		}
		if ctx.Err() != nil {
			q.release(p)
			return
		}
		expected.Store(p.seq)
		writeCtx, cancel := context.WithTimeout(ctx, WriteTimeout)
		err := viewer.Write(writeCtx, websocket.MessageBinary, p.data)
		cancel()
		q.release(p)
		if err != nil {
			return
		}
		timer := time.NewTimer(AckTimeout)
		select {
		case <-ack:
			timer.Stop()
		case <-timer.C:
			return
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
}

func keepAlive(ctx context.Context, conn *websocket.Conn) {
	ticker := time.NewTicker(PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, PongTimeout)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// Any worker exit cancels every other worker. No media history, decoding,
// transcoding or unbounded queue. CloseNow is owned by the Hub after joining.
func runPair(parent context.Context, agent, viewer *websocket.Conn, secure bool) {
	if parent.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	size := MaxMessageSize
	if secure {
		size = SecureMaxMessageSize
	}
	agent.SetReadLimit(int64(size))
	viewer.SetReadLimit(AckSize)
	q := newFrameQueueSize(size)
	defer q.clear()
	var expected atomic.Uint64
	ack := make(chan struct{}, 1)
	var workers sync.WaitGroup
	for _, work := range []func(){
		func() { readAgent(ctx, agent, q, secure) },
		func() { readViewer(ctx, viewer, &expected, ack) },
		func() { writeViewer(ctx, viewer, q, &expected, ack) },
		func() { keepAlive(ctx, agent) },
		func() { keepAlive(ctx, viewer) },
	} {
		workers.Add(1)
		go func(work func()) {
			defer workers.Done()
			defer cancel()
			work()
		}(work)
	}
	workers.Wait()
}

// StartSize is the size of the one server-to-agent activation message.
// It is sent only after both role attachments have been accepted.
const StartSize = 4

func StartMessage() [StartSize]byte {
	return [StartSize]byte{'A', 'M', Version, 2}
}
