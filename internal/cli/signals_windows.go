package cli

import (
	"os"
	"syscall"
)

// shutdownSignals lists the signals that stop the UI and tear its labs down.
func shutdownSignals() []os.Signal {
	return []os.Signal{syscall.SIGINT, syscall.SIGTERM}
}
