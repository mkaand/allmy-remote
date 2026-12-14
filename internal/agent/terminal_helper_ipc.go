//go:build linux || windows

package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

const (
	helperIPCSize    = 24
	helperIPCTimeout = 2 * time.Second
	helperIPCPoll    = 1
	helperIPCAck     = 2
	helperIPCStop    = 3
	helperIPCStatus  = 4
)

var errHelperIPC = errors.New("invalid local helper control message")

type helperIPCFrame struct {
	kind       byte
	flags      byte
	sequence   uint64
	generation uint64
}

// Fixed-size binary control records carry no terminal input, command,
// executable path, network destination or credential. OS peer identity
// must be established separately before accepting any frame.
func readHelperIPC(r io.Reader) (helperIPCFrame, error) {
	var raw [helperIPCSize]byte
	if _, err := io.ReadFull(r, raw[:]); err != nil {
		return helperIPCFrame{}, err
	}
	if string(raw[:4]) != "AMLC" || raw[4] != 1 || raw[7] != 0 {
		return helperIPCFrame{}, errHelperIPC
	}
	f := helperIPCFrame{kind: raw[5], flags: raw[6],
		sequence: binary.BigEndian.Uint64(raw[8:16]), generation: binary.BigEndian.Uint64(raw[16:24])}
	if f.sequence == 0 {
		return helperIPCFrame{}, errHelperIPC
	}
	switch f.kind {
	case helperIPCPoll:
		if f.flags > 1 || f.generation != 0 {
			return helperIPCFrame{}, errHelperIPC
		}
	case helperIPCAck:
		if f.flags != 0 || f.generation == 0 {
			return helperIPCFrame{}, errHelperIPC
		}
	case helperIPCStop:
		if f.flags != 0 || f.generation != 0 {
			return helperIPCFrame{}, errHelperIPC
		}
	case helperIPCStatus:
		// Pending, active and stopping are mutually exclusive. Failure
		// requires a draining reservation; it cannot advertise idle.
		phase := f.flags & 7
		if f.flags&^byte(31) != 0 || (phase != 0 && phase != 1 && phase != 2 && phase != 4) ||
			(f.generation == 0) != (phase == 0) || (f.flags&8 != 0 && phase != 4) || (f.flags&16 != 0 && (phase == 1 || phase == 2)) {
			return helperIPCFrame{}, errHelperIPC
		}
	default:
		return helperIPCFrame{}, errHelperIPC
	}
	return f, nil
}

func writeHelperIPC(w io.Writer, f helperIPCFrame) error {
	var raw [helperIPCSize]byte
	copy(raw[:4], "AMLC")
	raw[4], raw[5], raw[6] = 1, f.kind, f.flags
	binary.BigEndian.PutUint64(raw[8:16], f.sequence)
	binary.BigEndian.PutUint64(raw[16:24], f.generation)
	n, err := w.Write(raw[:])
	if err != nil {
		return err
	}
	if n != len(raw) {
		return io.ErrShortWrite
	}
	return nil
}

func helperIPCStatusFrame(c *HelperLocalControl, sequence uint64) helperIPCFrame {
	s := c.Status()
	f := helperIPCFrame{kind: helperIPCStatus, sequence: sequence, generation: s.Generation}
	if s.Pending {
		f.flags |= 1
	}
	if s.Active {
		f.flags |= 2
	}
	if s.Stopping {
		f.flags |= 4
	}
	if s.Failed {
		f.flags |= 8
	}
	if s.Retired {
		f.flags |= 16
	}
	return f
}

// serveHelperLocalIPC is deliberately private and has no public listener.
// Its caller must supply an independently authenticated local connection
// and a fresh coordinator. Loss or invalid traffic withdraws the lease.
// Permission can be advertised only on the first poll; any later
// withdrawal/Stop is irreversible for this connection.
func serveHelperLocalIPC(ctx context.Context, conn net.Conn, c *HelperLocalControl) error {
	if conn == nil || c == nil {
		return errHelperIPC
	}
	defer conn.Close()
	defer c.TransportLost()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if ctx.Err() != nil || c.Busy() || c.Hooks().Available() {
		return ErrDenied
	}
	var previous uint64
	withdrawn := false
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := conn.SetDeadline(time.Now().Add(helperIPCTimeout)); err != nil {
			return err
		}
		f, err := readHelperIPC(conn)
		if err != nil {
			return err
		}
		if previous == ^uint64(0) || f.sequence != previous+1 ||
			(previous == 0 && f.kind != helperIPCPoll) || f.kind == helperIPCStatus {
			return errHelperIPC
		}
		switch f.kind {
		case helperIPCPoll:
			if f.flags == 0 {
				withdrawn = true
				c.Stop()
			} else if previous == 0 {
				c.SetAvailable(true)
			} else if withdrawn || !c.Hooks().Available() {
				if !c.Status().Retired {
					return ErrDenied
				}
			}
		case helperIPCAck:
			if withdrawn || !c.AcknowledgeIndicator(f.generation) {
				// Retirement may race an ACK already sent by the GUI.
				// Return the retired state without authorizing that lease.
				if !c.Status().Retired {
					return ErrDenied
				}
			}
		case helperIPCStop:
			withdrawn = true
			c.Stop()
		default:
			return errHelperIPC
		}
		previous = f.sequence
		status := helperIPCStatusFrame(c, previous)
		if err := writeHelperIPC(conn, status); err != nil {
			return err
		}
		if status.flags == 16 {
			// Retired and idle is a final cleanup observation. No
			// later message may enable this coordinator.
			return nil
		}
	}
}
