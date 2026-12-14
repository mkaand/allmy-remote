//go:build linux || windows

package agent

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestBoundHelperLifecycleRetiresAfterRuntime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server, peer := net.Pipe()
	defer peer.Close()
	runtimeErr := errors.New("fixture remote runtime ended")
	active := make(chan struct{}, 1)
	idle := make(chan struct{}, 1)
	ended := make(chan error, 1)
	clientDone := make(chan error, 1)
	go func() {
		ended <- runBoundHelperLifecycle(ctx, func(work context.Context, c *HelperLocalControl) error {
			return serveHelperLocalIPC(work, server, c)
		}, func(work context.Context, ui NativeHelperLocalUI) error {
			finish, err := ui.Begin(work)
			if err != nil {
				return err
			}
			select {
			case <-active:
			case <-work.Done():
				finish(work.Err())
				return work.Err()
			}
			finish(nil)
			return runtimeErr
		})
	}()
	go func() {
		clientDone <- RunHelperLocalIPCClient(ctx, peer, func(_ context.Context, s HelperLocalStatus) HelperLocalAction {
			if s.Retired && s.Generation == 0 {
				idle <- struct{}{}
				return HelperLocalStop
			}
			if s.Pending {
				return HelperLocalAcknowledge
			}
			if s.Active {
				select {
				case active <- struct{}{}:
				default:
				}
			}
			return HelperLocalContinue
		})
	}()
	select {
	case err := <-ended:
		if !errors.Is(err, runtimeErr) {
			t.Fatalf("runtime result lost: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("bound runtime did not join")
	}
	select {
	case err := <-clientDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("client did not finish")
	}
	select {
	case <-idle:
	default:
		t.Fatal("final retired idle not observed")
	}
}

func TestBoundHelperLifecycleNeverStartsWithoutUI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	server, peer := net.Pipe()
	_ = peer.Close()
	err := runBoundHelperLifecycle(ctx, func(work context.Context, c *HelperLocalControl) error {
		return serveHelperLocalIPC(work, server, c)
	}, func(context.Context, NativeHelperLocalUI) error {
		t.Error("runtime started without authenticated UI")
		return nil
	})
	if err == nil {
		t.Fatal("unavailable UI accepted")
	}
}

func TestHelperRetirementCannotRearm(t *testing.T) {
	c := &HelperLocalControl{}
	c.Retire()
	c.SetAvailable(true)
	if c.Hooks().Available() || !c.Status().Retired {
		t.Fatal("retired coordinator rearmed")
	}
}
