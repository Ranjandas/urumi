package cli

import (
	"context"
	"os/signal"
)

// interruptContext ends when the user asks Urumi to stop, so that labs are removed first. A
// second Ctrl+C then stops Urumi at once. Lab tools run in their own process groups, so they do
// not see the terminal's Ctrl+C themselves.
func interruptContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, shutdownSignals()...)
	context.AfterFunc(ctx, stop)
	return ctx, stop
}
