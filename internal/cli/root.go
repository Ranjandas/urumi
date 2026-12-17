package cli

import (
	"github.com/spf13/cobra"
)

// NewRootCmd constructs the root urumi CLI command.
func NewRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "urumi",
		Short:         "Local-first hands-on mock exam runner",
		Long:          "Urumi is a local-first, driver-extensible platform for hands-on exams in real labs.",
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
