// Package terminal runs programs in a pseudo-terminal on the host: a pty on Unix, and a
// pseudoconsole (ConPTY) on Windows.
package terminal

import (
	"context"
	"os/exec"

	"github.com/Ranjandas/urumi/pkg/driver"
)

const (
	defaultRows = 24
	defaultCols = 80
)

// Start runs cmd in a new terminal and stops it when ctx ends. Build cmd with exec.Command, and
// leave its Stdin, Stdout and Stderr unset. Rows and cols of 0 mean 24 by 80.
func Start(ctx context.Context, cmd *exec.Cmd, rows, cols uint16) (driver.PTYSession, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	if rows == 0 {
		rows = defaultRows
	}
	if cols == 0 {
		cols = defaultCols
	}
	s, err := start(cmd, rows, cols)
	if err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() { _ = s.Close() })
	return s, nil
}
