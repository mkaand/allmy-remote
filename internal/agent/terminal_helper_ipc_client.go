//go:build linux || windows

package agent

import (
	"context"
	"net"
	"time"
)

// HelperLocalAction is a local UI decision, never an elevation grant.
// Acknowledge requires an established native indicator for that generation.
type HelperLocalAction uint8

const (
	HelperLocalContinue HelperLocalAction = iota
	HelperLocalAcknowledge
	HelperLocalStop
)

// RunHelperLocalIPCClient consumes one independently authenticated stream
// supplied by the trusted launcher. The callback must honor its context.
// No endpoint discovery, credential, or launch operation is exposed.
// The UI retains a known reservation on loss until verified cleanup.
func RunHelperLocalIPCClient(ctx context.Context, conn net.Conn, handle func(context.Context, HelperLocalStatus) HelperLocalAction) error {
	if conn == nil {
		return ErrDenied
	}
	defer conn.Close()
	if handle == nil || ctx.Err() != nil {
		return ErrDenied
	}
	closeOnCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer closeOnCancel()

	var sequence, largest, current, acknowledged uint64
	var withdrawn bool
	status := HelperLocalStatus{}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		decisionCtx, cancel := context.WithTimeout(ctx, helperIPCTimeout/2)
		action := handle(decisionCtx, status)
		if decisionCtx.Err() != nil {
			action = HelperLocalStop
		}
		cancel()
		if status.Failed {
			return ErrDenied
		}
		if sequence == ^uint64(0) {
			return errHelperIPC
		}
		f := helperIPCFrame{kind: helperIPCPoll, sequence: sequence + 1}
		switch action {
		case HelperLocalContinue:
			if !withdrawn {
				f.flags = 1
			}
		case HelperLocalAcknowledge:
			if withdrawn || !status.Pending || status.Generation == 0 {
				return errHelperIPC
			}
			f.kind, f.generation = helperIPCAck, status.Generation
			acknowledged = status.Generation
		case HelperLocalStop:
			if !withdrawn && sequence != 0 {
				f.kind = helperIPCStop
			}
			withdrawn = true
		default:
			return errHelperIPC
		}
		if withdrawn && status.Generation == 0 && sequence != 0 && f.kind != helperIPCStop {
			return nil
		}
		if err := conn.SetDeadline(time.Now().Add(helperIPCTimeout)); err != nil {
			return err
		}
		if err := writeHelperIPC(conn, f); err != nil {
			return err
		}
		reply, err := readHelperIPC(conn)
		if err != nil {
			return err
		}
		if reply.kind != helperIPCStatus || reply.sequence != f.sequence {
			return errHelperIPC
		}
		sequence = f.sequence
		next := HelperLocalStatus{
			Generation: reply.generation,
			Pending:    reply.flags&1 != 0,
			Active:     reply.flags&2 != 0,
			Stopping:   reply.flags&4 != 0,
			Failed:     reply.flags&8 != 0,
			Retired:    reply.flags&16 != 0,
		}
		if status.Retired && !next.Retired {
			return errHelperIPC
		}
		if next.Retired {
			withdrawn = true
		}
		if next.Generation != 0 {
			if next.Generation < largest || (current == 0 && next.Generation == largest) ||
				(next.Active && next.Generation != acknowledged) ||
				(next.Pending && next.Generation == acknowledged) ||
				(withdrawn && (next.Pending || next.Active)) {
				return errHelperIPC
			}
			if next.Generation > largest {
				largest = next.Generation
			}
		}
		current = next.Generation
		changed := status != next
		status = next
		// Observe transitions immediately; do not spin on unchanged state.
		if f.kind == helperIPCPoll && !changed && !status.Failed && !(withdrawn && status.Generation == 0) {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
}
