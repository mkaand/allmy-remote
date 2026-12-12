package agentupdate

import (
	"context"
	"testing"
	"time"
)

func TestChecksCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runChecks(ctx, 0, time.Hour, func(ctx context.Context) {
			calls <- struct{}{}
			<-ctx.Done()
		})
	}()
	select {
	case <-calls:
	case <-time.After(5 * time.Second):
		t.Fatal("initial check did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("check did not stop")
	}
	select {
	case <-calls:
		t.Fatal("unexpected check after cancellation")
	default:
	}
}

func TestDisabledChecks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runChecks(ctx, 0, time.Millisecond, func(context.Context) {
		t.Fatal("disabled updater made a check")
	})
}

func TestStartupDelayBound(t *testing.T) {
	for i := 0; i < 100; i++ {
		delay := StartupDelay()
		if delay < time.Second || delay > 30*time.Second {
			t.Fatal("unexpected startup delay")
		}
	}
}
