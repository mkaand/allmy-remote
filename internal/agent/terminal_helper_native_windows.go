//go:build windows

package agent

import (
	"context"

	"github.com/mkaand/allmy-remote/internal/terminal"
)

func startNativeHelperPTY(ctx context.Context, columns, rows uint16) (TerminalProcess, error) {
	return terminal.StartWindowsAdministratorPTY(ctx, columns, rows)
}
