//go:build !windows

package cli

import (
	"os"
	"os/signal"
	"syscall"
)

// shutdownSignals lists the signals that stop the UI and tear its labs down. Closing a terminal
// window sends SIGHUP. Under nohup that signal is ignored, and listening for it would undo that.
func shutdownSignals() []os.Signal {
	sigs := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		sigs = append(sigs, syscall.SIGHUP)
	}
	return sigs
}
