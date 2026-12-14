//go:build linux || windows

package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mkaand/allmy-remote/internal/media"
)

type helperLocalTransport func(context.Context, *HelperLocalControl) error

// Run the local IPC transport and native runtime as one owned lifecycle.
// The runtime cannot start before authenticated UI availability. A remote
// shutdown retires the local lease and leaves IPC alive long enough to
// deliver final cleanup. A transport failure cancels and joins runtime;
// a lost or failed native cleanup is never converted to idle.
func runBoundHelperLifecycle(parent context.Context, serve helperLocalTransport, run func(context.Context, NativeHelperLocalUI) error) error {
	if parent.Err() != nil || serve == nil || run == nil {
		return ErrDenied
	}
	control := &HelperLocalControl{}
	runtimeCtx, cancelRuntime := context.WithCancel(parent)
	defer cancelRuntime()
	// Parent cancellation stops remote work immediately. The local pipe
	// gets a separate bounded drain window to report native cleanup.
	ipcCtx, cancelIPC := context.WithCancel(context.WithoutCancel(parent))
	defer cancelIPC()
	ipcDone := make(chan error, 1)
	go func() { ipcDone <- serve(ipcCtx, control) }()

	wait := time.NewTimer(8 * time.Second)
	defer wait.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for !control.Hooks().Available() {
		select {
		case err := <-ipcDone:
			control.Retire()
			return errors.Join(ErrDenied, err)
		case <-parent.Done():
			control.Retire()
			cancelIPC()
			return errors.Join(parent.Err(), <-ipcDone)
		case <-wait.C:
			control.Retire()
			cancelIPC()
			return errors.Join(ErrDenied, <-ipcDone)
		case <-tick.C:
		}
	}
	runtimeDone := make(chan error, 1)
	go func() { runtimeDone <- run(runtimeCtx, control.Hooks()) }()

	var runtimeErr error
	select {
	case runtimeErr = <-runtimeDone:
		control.Retire()
	case ipcErr := <-ipcDone:
		control.TransportLost()
		control.Retire()
		cancelRuntime()
		return errors.Join(ipcErr, <-runtimeDone)
	case <-parent.Done():
		control.Retire()
		cancelRuntime()
		runtimeErr = errors.Join(parent.Err(), <-runtimeDone)
	}

	drain := time.NewTimer(3 * time.Second)
	defer drain.Stop()
	select {
	case err := <-ipcDone:
		if control.Busy() {
			return errors.Join(runtimeErr, err, ErrDenied)
		}
		return errors.Join(runtimeErr, err)
	case <-drain.C:
		cancelIPC()
		return errors.Join(runtimeErr, <-ipcDone, ErrDenied)
	}
}

// Compose the actual native PTY and protected authorization with a
// launcher-owned authenticated endpoint. The isolated-origin gate remains
// mandatory. The caller must verify signed installation and process/OS
// containment independently before invoking this internal integration.
func runBoundNativeIsolatedHelper(ctx context.Context, base *http.Client, a helperLocalAuthorization, serve helperLocalTransport) error {
	if base == nil || !media.IsolatedOrigin(a.state.Origin) || !a.allowed() {
		return ErrDenied
	}
	return runBoundHelperLifecycle(ctx, serve, func(work context.Context, ui NativeHelperLocalUI) error {
		return runNativeHelperLifecycle(work, a.state, base, ui, a.allowed, startNativeHelperPTY)
	})
}
