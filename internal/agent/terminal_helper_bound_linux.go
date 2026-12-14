//go:build linux

package agent

import (
	"context"
	"net/http"

	"github.com/mkaand/allmy-remote/internal/media"
)

// The independently authenticated launcher supplies the already selected
// GUI PID, not a value obtained from an ordinary IPC request. No CLI or
// service entry invokes this isolated composition yet.
func runLinuxBoundIsolatedHelper(ctx context.Context, base *http.Client, guiPID int32) error {
	a, err := openHelperLocalAuthorization()
	if err != nil || !media.IsolatedOrigin(a.state.Origin) || base == nil || ctx.Err() != nil {
		return ErrDenied
	}
	endpoint, pin, err := newLinuxHelperEndpoint(guiPID)
	if err != nil {
		return err
	}
	defer endpoint.close()
	defer pin.close()
	return runBoundNativeIsolatedHelper(ctx, base, a, func(work context.Context, control *HelperLocalControl) error {
		return endpoint.serve(work, pin, control)
	})
}
