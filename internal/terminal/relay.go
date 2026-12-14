package terminal

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	relayWriteTimeout = 5 * time.Second
	relayReadTimeout  = 5 * time.Second
	relayPingInterval = 5 * time.Second
	relayPongTimeout  = 10 * time.Second
	relayReadyTimeout = 15 * time.Second
)

// readRelayPacket bounds both message length and fragmented-message time.
// An idle terminal may wait indefinitely for the next message; ping and
// the authoritative session context enforce liveness and authorization.
func readRelayPacket(ctx context.Context, conn *websocket.Conn, buf []byte) (Header, int, error) {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	kind, reader, err := conn.Reader(work)
	if err != nil {
		return Header{}, 0, err
	}
	timer := time.AfterFunc(relayReadTimeout, cancel)
	defer timer.Stop()
	if kind != websocket.MessageBinary {
		return Header{}, 0, ErrProtocol
	}
	n, err := io.ReadFull(reader, buf)
	if err != io.EOF && err != io.ErrUnexpectedEOF && err != nil {
		return Header{}, 0, err
	}
	if err == nil {
		var extra [1]byte
		if _, err := io.ReadFull(reader, extra[:]); err != io.EOF {
			return Header{}, 0, ErrProtocol
		}
	}
	h, err := ParsePacket(buf[:n])
	return h, n, err
}

func forwardPacket(ctx context.Context, from, to *websocket.Conn, buf []byte, direction Direction, seq uint64) (Kind, error) {
	h, n, err := readRelayPacket(ctx, from, buf)
	if err != nil {
		return 0, err
	}
	defer clear(buf[:n])
	if h.Direction != direction || h.Sequence != seq || (seq == 1) != (h.Kind == Ready) {
		return 0, ErrProtocol
	}
	work, cancel := context.WithTimeout(ctx, relayWriteTimeout)
	defer cancel()
	if err := to.Write(work, websocket.MessageBinary, buf[:n]); err != nil {
		return 0, err
	}
	return h.Kind, nil
}

func forwardStream(ctx context.Context, from, to *websocket.Conn, buf []byte, direction Direction) error {
	for seq := uint64(2); seq != 0; seq++ {
		kind, err := forwardPacket(ctx, from, to, buf, direction, seq)
		if err != nil || kind == Exit {
			return err
		}
	}
	return ErrProtocol
}

func pingRelay(ctx context.Context, conn *websocket.Conn) error {
	ticker := time.NewTicker(relayPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			work, cancel := context.WithTimeout(ctx, relayPongTimeout)
			err := conn.Ping(work)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

// runRelay requires two already authenticated, purpose-bound attachments.
// The relay never sees plaintext or derives keys. Ready is only a structural
// check here; endpoints authenticate it before launching a shell or enabling
// input. There is one fixed buffer per direction and no application queue.
// Any failure, EOF, final Exit or authorization loss stops both directions.
func runRelay(parent context.Context, agent, viewer *websocket.Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	agent.SetReadLimit(MaxPacketSize)
	viewer.SetReadLimit(MaxPacketSize)
	in, out := make([]byte, MaxPacketSize), make([]byte, MaxPacketSize)
	defer clear(in)
	defer clear(out)
	readyCtx, finishReady := context.WithTimeout(ctx, relayReadyTimeout)
	_, err := forwardPacket(readyCtx, viewer, agent, in, BrowserToAgent, 1)
	if err == nil {
		_, err = forwardPacket(readyCtx, agent, viewer, out, AgentToBrowser, 1)
	}
	finishReady()
	if err != nil || ctx.Err() != nil {
		return
	}
	var workers sync.WaitGroup
	for _, work := range []func() error{
		func() error { return forwardStream(ctx, viewer, agent, in, BrowserToAgent) },
		func() error { return forwardStream(ctx, agent, viewer, out, AgentToBrowser) },
		func() error { return pingRelay(ctx, agent) },
		func() error { return pingRelay(ctx, viewer) },
	} {
		workers.Add(1)
		go func(work func() error) {
			defer workers.Done()
			defer cancel()
			// No peer-controlled error strings, terminal content or tokens
			// are logged. All failures end the pair.
			_ = work()
		}(work)
	}
	workers.Wait()
}
