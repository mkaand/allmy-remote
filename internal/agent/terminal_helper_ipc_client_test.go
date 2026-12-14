//go:build linux || windows

package agent

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestHelperIPCClientLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server, peer := net.Pipe()
	c := &HelperLocalControl{}
	serverDone := make(chan error, 1)
	go func() { serverDone <- serveHelperLocalIPC(ctx, server, c) }()
	clientDone := make(chan error, 1)
	stop := make(chan struct{})
	active := make(chan struct{}, 1)
	go func() {
		clientDone <- RunHelperLocalIPCClient(ctx, peer, func(_ context.Context, s HelperLocalStatus) HelperLocalAction {
			select {
			case <-stop:
				return HelperLocalStop
			default:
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
	for !c.Hooks().Available() {
		select {
		case <-ctx.Done():
			t.Fatal("client did not enable coordinator")
		case <-time.After(time.Millisecond):
		}
	}
	_, result := beginLocalControl(t, c, ctx)
	r := awaitLocalControl(t, result)
	if r.err != nil || r.finish == nil {
		t.Fatal("client failed to ACK pending generation")
	}
	select {
	case <-active:
	case <-ctx.Done():
		t.Fatal("client did not observe active state")
	}
	close(stop)
	for !c.Status().Stopping {
		select {
		case <-ctx.Done():
			t.Fatal("client did not withdraw")
		case <-time.After(time.Millisecond):
		}
	}
	if !c.Busy() {
		t.Fatal("Stop was treated as cleanup")
	}
	r.finish(nil)
	select {
	case err := <-clientDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("client did not drain")
	}
	select {
	case <-serverDone:
	case <-ctx.Done():
		t.Fatal("server did not exit")
	}
	if c.Busy() || c.Hooks().Available() {
		t.Fatal("clean withdrawal did not terminate coordinator")
	}
}

func TestHelperIPCClientRejectsUnacknowledgedActive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	server, peer := net.Pipe()
	defer server.Close()
	go func() {
		f, err := readHelperIPC(server)
		if err == nil {
			_ = writeHelperIPC(server, helperIPCFrame{kind: helperIPCStatus, sequence: f.sequence, generation: 1, flags: 2})
		}
	}()
	if err := RunHelperLocalIPCClient(ctx, peer, func(context.Context, HelperLocalStatus) HelperLocalAction {
		return HelperLocalContinue
	}); err == nil {
		t.Fatal("unacknowledged active state accepted")
	}
}
