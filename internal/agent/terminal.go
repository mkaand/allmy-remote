package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/terminal"
)

// TerminalProcess owns a native PTY and its process lifetime. Close must
// unblock concurrent Read, Write and Wait. The native implementation, not
// the remote peer, chooses the shell, arguments, user and working directory.
type TerminalProcess interface {
	io.ReadWriteCloser
	Resize(columns, rows uint16) error
	Wait() (int, error)
}

type TerminalStarter func(context.Context, uint16, uint16) (TerminalProcess, error)

type terminalInputPacket struct {
	kind terminal.Kind
	data []byte
}

const terminalIOTimeout = 5 * time.Second

func readTerminalPacket(ctx context.Context, conn *websocket.Conn, stream *terminal.Stream) (terminal.Kind, []byte, error) {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	kind, reader, err := conn.Reader(work)
	if err != nil {
		return 0, nil, err
	}
	timer := time.AfterFunc(terminalIOTimeout, cancel)
	defer timer.Stop()
	if kind != websocket.MessageBinary {
		return 0, nil, terminal.ErrProtocol
	}
	packet, err := io.ReadAll(io.LimitReader(reader, terminal.MaxPacketSize+1))
	if err != nil || len(packet) > terminal.MaxPacketSize {
		clear(packet)
		return 0, nil, terminal.ErrProtocol
	}
	defer clear(packet)
	return stream.Open(packet)
}

func writeTerminalPacket(ctx context.Context, conn *websocket.Conn, packet []byte) error {
	defer clear(packet)
	work, cancel := context.WithTimeout(ctx, terminalIOTimeout)
	defer cancel()
	return conn.Write(work, websocket.MessageBinary, packet)
}

func runTerminal(parent context.Context, conn *websocket.Conn, session string, secret []byte, allowed func() bool, start TerminalStarter) error {
	return runTerminalMode(parent, conn, session, secret, terminal.ModeStandard, allowed, start)
}

// The elevated mode is an isolated endpoint primitive, not a network entry
// point. Only a future independently authorized privileged helper may use it.
// The ordinary agent always calls runTerminal with standard mode.
func runTerminalMode(parent context.Context, conn *websocket.Conn, session string, secret []byte, mode terminal.Mode, allowed func() bool, start TerminalStarter) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if ctx.Err() != nil || !allowed() {
		return errors.New("terminal permission denied")
	}
	in, err := terminal.NewModeStream(secret, session, terminal.BrowserToAgent, false, mode)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := terminal.NewModeStream(secret, session, terminal.AgentToBrowser, true, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	conn.SetReadLimit(terminal.MaxPacketSize)
	readyCtx, finishReady := context.WithTimeout(ctx, 15*time.Second)
	kind, data, err := readTerminalPacket(readyCtx, conn, in)
	clear(data)
	finishReady()
	if err != nil || kind != terminal.Ready || ctx.Err() != nil || !allowed() {
		return errors.New("terminal proof or permission denied")
	}
	// Fixed initial geometry; subsequent encrypted Resize is bounded by
	// the protocol. No remote-selected executable or launch arguments.
	shell, err := start(ctx, 80, 24)
	if err != nil || shell == nil {
		return errors.New("terminal start failed")
	}
	closed := false
	defer func() {
		if !closed {
			_ = shell.Close()
		}
	}()
	if ctx.Err() != nil || !allowed() {
		return errors.New("terminal permission denied")
	}
	packet, err := out.SealReady()
	if err != nil || writeTerminalPacket(ctx, conn, packet) != nil {
		return errors.New("terminal ready failed")
	}
	// One network reader, one serialized input worker and one output writer.
	// Keep reading control frames while shell writes are blocked. At most
	// eight validated input packets can queue; timeout cancels the whole pair.
	inputs := make(chan terminalInputPacket, 8)
	results := make(chan error, 4)
	var workers sync.WaitGroup
	launch := func(work func() error) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			results <- work()
		}()
	}
	launch(func() error {
		for {
			kind, data, err := readTerminalPacket(ctx, conn, in)
			if err != nil {
				return err
			}
			timer := time.NewTimer(terminalIOTimeout)
			select {
			case inputs <- terminalInputPacket{kind: kind, data: data}:
				timer.Stop()
			case <-ctx.Done():
				timer.Stop()
				clear(data)
				return ctx.Err()
			case <-timer.C:
				clear(data)
				return errors.New("terminal input backpressure")
			}
		}
	})
	launch(func() error {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case p := <-inputs:
				if ctx.Err() != nil || !allowed() {
					clear(p.data)
					return errors.New("terminal permission denied")
				}
				var err error
				switch p.kind {
				case terminal.Input:
					var n int
					n, err = shell.Write(p.data)
					if err == nil && n != len(p.data) {
						err = io.ErrShortWrite
					}
				case terminal.Resize:
					var columns, rows uint16
					columns, rows, err = terminal.DecodeResize(p.data)
					if err == nil {
						err = shell.Resize(columns, rows)
					}
				default:
					err = terminal.ErrProtocol
				}
				clear(p.data)
				if err != nil {
					return err
				}
			}
		}
	})
	launch(func() error {
		buf := make([]byte, terminal.MaxData)
		defer clear(buf)
		for {
			n, err := shell.Read(buf)
			if ctx.Err() != nil || !allowed() {
				return errors.New("terminal permission denied")
			}
			if n > 0 {
				packet, sealErr := out.Seal(terminal.Output, buf[:n])
				clear(buf[:n])
				if sealErr != nil {
					return sealErr
				}
				if writeErr := writeTerminalPacket(ctx, conn, packet); writeErr != nil {
					return writeErr
				}
			}
			if err == io.EOF {
				code, waitErr := shell.Wait()
				if waitErr != nil || code < 0 || uint64(code) > uint64(^uint32(0)) {
					return errors.New("terminal exit status unavailable")
				}
				var status [4]byte
				binary.BigEndian.PutUint32(status[:], uint32(code))
				packet, err := out.Seal(terminal.Exit, status[:])
				if err != nil {
					return err
				}
				return writeTerminalPacket(ctx, conn, packet)
			}
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrNoProgress
			}
		}
	})
	launch(func() error {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				if !allowed() {
					return errors.New("terminal permission withdrawn")
				}
			}
		}
	})
	var result error
	select {
	case <-ctx.Done():
		result = ctx.Err()
	case result = <-results:
	}
	cancel()
	// Close the native process before joining workers, to unblock PTY I/O.
	closeErr := shell.Close()
	closed = true
	workers.Wait()
	for {
		select {
		case p := <-inputs:
			clear(p.data)
		default:
			if result != nil {
				return errors.New("terminal session ended")
			}
			return closeErr
		}
	}
}
