package agentupdate

import (
	"context"
	"math/rand/v2"
	"time"
)

// StartupDelay spreads requests from agents starting at the same time.
func StartupDelay() time.Duration {
	return time.Duration(rand.IntN(30)+1) * time.Second
}

// RunChecks performs one check at a time while its context is active.
// Start this loop only when Auto Update is enabled and cancel the context
// when disabled or the application exits. The check must honor cancellation
// and the installer must separately guard its final commit boundary.
func RunChecks(ctx context.Context, firstDelay time.Duration, check func(context.Context)) {
	runChecks(ctx, firstDelay, CheckInterval, check)
}

func runChecks(ctx context.Context, firstDelay, interval time.Duration, check func(context.Context)) {
	timer := time.NewTimer(firstDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if ctx.Err() != nil {
				return
			}
			check(ctx)
			if ctx.Err() != nil {
				return
			}
			timer.Reset(interval)
		}
	}
}
