package cli

import (
	"os"

	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/spf13/cobra"
)

func newInternalSuperviseCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "internal-supervise",
		Short:  "Internal per-session local process supervisor",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return supervisor.RunDaemon(os.Stdin, os.Stdout)
		},
	}
}
