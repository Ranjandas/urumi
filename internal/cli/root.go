package cli

import (
	"github.com/spf13/cobra"
)

// NewRootCmd constructs the root urumi CLI command.
func NewRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "urumi",
		Short:         "Real labs, real problems, checked automatically",
		Long:          "Urumi is a local-first, driver-extensible runner for hands-on labs, technical challenges and mock exams.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	cmd.AddCommand(newVersionCmd())
	cmd.AddCommand(newPackCmd())
	cmd.AddCommand(newCatalogCmd())
	cmd.AddCommand(newReportCmd())
	cmd.AddCommand(newSessionsCmd())
	cmd.AddCommand(newUICmd())
	cmd.AddCommand(newCleanupCmd())
	cmd.AddCommand(newInternalSuperviseCmd())

	return cmd
}

// Execute runs the root urumi CLI command.
func Execute() error {
	return NewRootCmd().Execute()
}
