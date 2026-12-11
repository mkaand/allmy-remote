package media

import (
	"context"
	"encoding/binary"
	"io"
	"log"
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

// The ingress abuse guard permits up to three seconds of accumulated
// frames after transport jitter. The sustained budget is unchanged at
// MaxFPS. The separate paced writer coalesces bursts into the existing
// one-packet pending queue, retaining the newest frame.
const (
	frameInterval = time.Second / MaxFPS
	frameBurst    = 3 * time.Second
)

type frameRate struct {
	last   time.Time
	credit time.Duration
}

func (r *frameRate) allow(now time.Time) bool {
	if r.last.IsZero() {
		r.credit = frameBurst
	} else {
		r.credit = min(frameBurst, r.credit+max(0, now.Sub(r.last)))
	}
	r.last = now
	if r.credit < frameInterval {
		return false
	}
	r.credit -= frameInterval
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

func readAgent(ctx context.Context, agent *websocket.Conn, q *frameQueue, secure bool) string {
	var sequence Sequence
	var rate frameRate
	for {
		var buf []byte
		select {
		case <-ctx.Done():
			return "context_" + DiagnosticError(ctx.Err())
		case buf = <-q.free:
		}
		n, err := readMessage(ctx, agent, buf, HeaderSize, secure)
		if err != nil {
			return "read_" + DiagnosticError(err)
		}
		if ctx.Err() != nil {
			return "context_" + DiagnosticError(ctx.Err())
		}
		if !rate.allow(time.Now()) {
			return "frame_rate_exceeded"
		}
		parse := ParseFrame
		if secure {
			parse = ParseSecureFrame
		}
		h, _, err := parse(buf[:n])
		if err != nil {
			return "frame_parse_" + DiagnosticError(err)
		}
		if !sequence.Accept(h.Sequence) {
			return "frame_sequence_rejected"
		}
		q.publish(packet{data: buf[:n], seq: h.Sequence})
	}
}

func readViewer(ctx context.Context, viewer *websocket.Conn, expected *atomic.Uint64, ack chan<- struct{}) string {
	var buf [AckSize]byte
	for {
		if _, err := readMessage(ctx, viewer, buf[:], AckSize, false); err != nil {
			return "ack_read_" + DiagnosticError(err)
		}
		n, ok := parseAck(buf[:])
		if !ok {
			return "ack_invalid"
		}
		if !expected.CompareAndSwap(n, 0) {
			return "ack_sequence_rejected"
		}
		select {
		case ack <- struct{}{}:
		case <-ctx.Done():
			return "context_" + DiagnosticError(ctx.Err())
		default:
			return "ack_queue_full"
		}
	}
}

func writeViewer(ctx context.Context, viewer *websocket.Conn, q *frameQueue, expected *atomic.Uint64, ack <-chan struct{}) string {
	var lastWrite time.Time
	for {
		// Wait before taking the pending packet so a burst can replace stale
		// frames even when no ACK is outstanding. Do not allocate more buffers.
		if remaining := frameInterval - time.Since(lastWrite); remaining > 0 {
			timer := time.NewTimer(remaining)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "context_" + DiagnosticError(ctx.Err())
			case <-timer.C:
			}
		}
		var p packet
		select {
		case <-ctx.Done():
			return "context_" + DiagnosticError(ctx.Err())
		case p = <-q.pending:
		}
		if ctx.Err() != nil {
			q.release(p)
			return "context_" + DiagnosticError(ctx.Err())
		}
		expected.Store(p.seq)
		lastWrite = time.Now()
		writeCtx, cancel := context.WithTimeout(ctx, WriteTimeout)
		err := viewer.Write(writeCtx, websocket.MessageBinary, p.data)
		cancel()
		q.release(p)
		if err != nil {
			return "write_" + DiagnosticError(err)
		}
		timer := time.NewTimer(AckTimeout)
		select {
		case <-ack:
			timer.Stop()
		case <-timer.C:
			return "ack_timeout"
		case <-ctx.Done():
			timer.Stop()
			return "context_" + DiagnosticError(ctx.Err())
		}
	}
}

func keepAlive(ctx context.Context, conn *websocket.Conn) string {
	ticker := time.NewTicker(PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "context_" + DiagnosticError(ctx.Err())
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, PongTimeout)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				return "ping_" + DiagnosticError(err)
			}
		}
	}
}

// Any worker exit cancels every other worker. No media history, decoding,
// transcoding or unbounded queue. CloseNow is owned by the Hub after joining.
func runPair(parent context.Context, agent, viewer *websocket.Conn, secure bool, ref string) {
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
	var first sync.Once
	for _, worker := range []struct {
		name string
		work func() string
	}{
		{"agent_read", func() string { return readAgent(ctx, agent, q, secure) }},
		{"viewer_read", func() string { return readViewer(ctx, viewer, &expected, ack) }},
		{"viewer_write", func() string { return writeViewer(ctx, viewer, q, &expected, ack) }},
		{"agent_ping", func() string { return keepAlive(ctx, agent) }},
		{"viewer_ping", func() string { return keepAlive(ctx, viewer) }},
	} {
		workers.Add(1)
		go func(name string, work func() string) {
			defer workers.Done()
			defer cancel()
			reason := work()
			first.Do(func() {
				log.Printf("media ref=%s stage=relay_first_exit worker=%s reason=%s parent=%s",
					ref, name, reason, DiagnosticError(parent.Err()))
			})
		}(worker.name, worker.work)
	}
	workers.Wait()
}

// StartSize is the size of the one server-to-agent activation message.
// It is sent only after both role attachments have been accepted.
const StartSize = 4

func StartMessage() [StartSize]byte {
	return [StartSize]byte{'A', 'M', Version, 2}
}
