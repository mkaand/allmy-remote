//go:build linux || windows

package agent

import (
	"context"
	"errors"
	"sync"
)

// HelperLocalControl coordinates the local UI reservation and native cleanup.
// The future authenticated IPC transport must own exactly one instance per
// protected helper connection. It grants no OS privileges and accepts no
// executable, credential, filesystem path or remote terminal input.
//
// The native UI thread must call AcknowledgeIndicator only after reserving
// its interactive slot and establishing a visible Stop action. Stop or
// Disconnect withdraws the lease without releasing the busy reservation.
// A lost IPC connection cannot be treated as confirmed native cleanup.
type HelperLocalControl struct {
	mu         sync.Mutex
	available  bool
	generation uint64
	active     *helperLocalLease
	failed     bool
	retired    bool
}

type helperLocalLease struct {
	id       uint64
	ready    chan struct{}
	acked    bool
	stopping bool
}

type HelperLocalStatus struct {
	Generation uint64
	Pending    bool
	Active     bool
	Stopping   bool
	Failed     bool
	Retired    bool
}

// SetAvailable is driven only by the matching live local UI and standard
// terminal permission, not by a remote capability or an ordinary config
// file that claims elevated consent. A stopped runtime cannot be revived
// by reasserting availability while its reservation is outstanding.
func (c *HelperLocalControl) SetAvailable(available bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !available {
		c.stopLocked()
	}
	c.available = available && !c.failed && !c.retired && (c.active == nil || !c.active.stopping)
}

func (c *HelperLocalControl) stopLocked() {
	c.available = false
	if lease := c.active; lease != nil && !lease.stopping {
		lease.stopping = true
		if !lease.acked {
			close(lease.ready)
		}
	}
}

// Retire permanently withdraws this runtime. A late first poll cannot
// rearm a retired coordinator, even before any lease was created.
func (c *HelperLocalControl) Retire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retired = true
	c.stopLocked()
}

func (c *HelperLocalControl) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
}

// TransportLost must be used on an unconfirmed IPC failure. Preserve an
// active reservation as draining/failed; never advertise idle merely
// because the peer disappeared.
func (c *HelperLocalControl) TransportLost() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
	if c.active != nil {
		c.failed = true
	}
}

func (c *HelperLocalControl) Status() HelperLocalStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := HelperLocalStatus{Failed: c.failed, Retired: c.retired}
	if l := c.active; l != nil {
		s.Generation = l.id
		s.Pending = !l.acked && !l.stopping
		s.Active = l.acked && !l.stopping
		s.Stopping = l.stopping
	}
	return s
}

func (c *HelperLocalControl) Busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active != nil || c.failed
}

func (c *HelperLocalControl) AcknowledgeIndicator(generation uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.active
	if !c.available || c.failed || l == nil || l.id != generation || l.acked || l.stopping {
		return false
	}
	l.acked = true
	close(l.ready)
	return true
}

func (c *HelperLocalControl) Hooks() NativeHelperLocalUI {
	return NativeHelperLocalUI{
		Available: func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.available && !c.failed
		},
		Begin: c.begin,
	}
}

func (c *HelperLocalControl) begin(ctx context.Context) (func(error), error) {
	c.mu.Lock()
	if ctx.Err() != nil || !c.available || c.failed || c.active != nil || c.generation == ^uint64(0) {
		c.mu.Unlock()
		return nil, ErrDenied
	}
	c.generation++
	l := &helperLocalLease{id: c.generation, ready: make(chan struct{})}
	c.active = l
	c.mu.Unlock()

	select {
	case <-ctx.Done():
	case <-l.ready:
	}

	c.mu.Lock()
	if ctx.Err() != nil || c.active != l || !c.available || c.failed || !l.acked || l.stopping {
		// No process was started. If the transport is lost, preserve the
		// failure marker until the trusted launcher establishes recovery.
		if c.active == l && !c.failed {
			c.active = nil
		}
		c.mu.Unlock()
		return nil, ErrDenied
	}
	c.mu.Unlock()

	var once sync.Once
	return func(cleanupErr error) {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.active != l {
				return
			}
			if cleanupErr != nil {
				c.failed = true
				c.stopLocked()
				return
			}
			// Transport loss remains unconfirmed at the UI boundary.
			// Keep the exact generation recoverable even if local Close
			// subsequently succeeds.
			if !c.failed {
				c.active = nil
			}
		})
	}, nil
}

// ConfirmStopped may only be called by the trusted local launcher after
// independent native process termination verification, not on receipt of
// an ordinary GUI message or a disconnected transport.
func (c *HelperLocalControl) ConfirmStopped(generation uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil || c.active.id != generation || !c.active.stopping || !c.failed {
		return errors.New("helper cleanup confirmation does not match draining lease")
	}
	c.active = nil
	c.failed = false
	c.available = false
	return nil
}
