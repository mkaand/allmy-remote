//go:build linux || windows

package agent

import (
	"context"
	"errors"
	"testing"
	"time"
)

type localControlResult struct {
	finish func(error)
	err    error
}

func beginLocalControl(t *testing.T, c *HelperLocalControl, ctx context.Context) (uint64, <-chan localControlResult) {
	t.Helper()
	result := make(chan localControlResult, 1)
	go func() {
		finish, err := c.Hooks().Begin(ctx)
		result <- localControlResult{finish, err}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s := c.Status(); s.Pending {
			return s.Generation, result
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("local reservation not published")
	return 0, nil
}

func awaitLocalControl(t *testing.T, result <-chan localControlResult) localControlResult {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("local reservation did not resolve")
		return localControlResult{}
	}
}

func TestHelperLocalControlStopAndDrain(t *testing.T) {
	c := &HelperLocalControl{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if c.Hooks().Available() || c.Busy() {
		t.Fatal("default local lease not disabled")
	}
	c.SetAvailable(true)
	id, result := beginLocalControl(t, c, ctx)
	if !c.Busy() || c.AcknowledgeIndicator(id+1) {
		t.Fatal("invalid reservation state")
	}
	if !c.AcknowledgeIndicator(id) || c.AcknowledgeIndicator(id) {
		t.Fatal("invalid indicator acknowledgment")
	}
	r := awaitLocalControl(t, result)
	if r.err != nil || r.finish == nil || !c.Status().Active {
		t.Fatal("valid local reservation rejected")
	}
	if _, err := c.Hooks().Begin(ctx); err == nil {
		t.Fatal("overlapping local reservation accepted")
	}
	c.Stop()
	c.SetAvailable(true)
	if c.Hooks().Available() || !c.Busy() || !c.Status().Stopping {
		t.Fatal("Stop released or revived draining reservation")
	}
	r.finish(nil)
	r.finish(errors.New("duplicate"))
	if c.Busy() || c.Hooks().Available() {
		t.Fatal("cleanup did not release stopped reservation")
	}
	c.SetAvailable(true)
	next, nextResult := beginLocalControl(t, c, ctx)
	if next == id || c.AcknowledgeIndicator(id) {
		t.Fatal("stale indicator accepted")
	}
	c.Stop()
	if r := awaitLocalControl(t, nextResult); r.err == nil || r.finish != nil || c.Busy() {
		t.Fatal("pending stop allowed a native launch")
	}
}

func TestHelperLocalControlLostTransportAndCleanupFailure(t *testing.T) {
	for _, lost := range []bool{false, true} {
		c := &HelperLocalControl{}
		c.SetAvailable(true)
		ctx, cancel := context.WithCancel(context.Background())
		id, result := beginLocalControl(t, c, ctx)
		if !c.AcknowledgeIndicator(id) {
			t.Fatal("indicator rejected")
		}
		r := awaitLocalControl(t, result)
		if r.err != nil || r.finish == nil {
			t.Fatal("reservation rejected")
		}
		if lost {
			c.TransportLost()
		} else {
			r.finish(errors.New("native cleanup failed"))
		}
		c.SetAvailable(true)
		if !c.Busy() || c.Hooks().Available() || !c.Status().Failed {
			t.Fatal("unconfirmed cleanup released reservation")
		}
		if c.ConfirmStopped(id+1) == nil {
			t.Fatal("wrong generation recovered")
		}
		if err := c.ConfirmStopped(id); err != nil || c.Busy() || c.Hooks().Available() {
			t.Fatal("verified cleanup did not release reservation")
		}
		cancel()
	}
}
