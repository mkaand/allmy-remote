//go:build windows

package agent

import (
	"context"
	"net/http"
	"strconv"

	"github.com/mkaand/allmy-remote/internal/media"
	"golang.org/x/sys/windows"
)

// The launcher retains a pinned process handle and must independently
// verify its installed image. No PID from a pipe frame, command-line
// argument or ordinary preference can select the GUI. No task/CLI entry
// invokes this isolated composition yet.
func runWindowsBoundIsolatedHelper(ctx context.Context, base *http.Client, guiProcess windows.Handle) error {
	a, err := openHelperLocalAuthorization()
	if err != nil || !media.IsolatedOrigin(a.state.Origin) || base == nil || ctx.Err() != nil || guiProcess == 0 {
		return ErrDenied
	}
	session, err := strconv.ParseUint(a.session, 10, 32)
	if err != nil || session == 0 {
		return ErrDenied
	}
	return runBoundNativeIsolatedHelper(ctx, base, a, func(work context.Context, control *HelperLocalControl) error {
		h, err := newWindowsHelperPipe()
		if err != nil {
			return err
		}
		return serveWindowsHelperPipe(work, h, guiProcess, a.consent.Principal, uint32(session), control)
	})
}
