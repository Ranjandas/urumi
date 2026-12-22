package cli

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"

	"github.com/Ranjandas/urumi/internal/applog"
	"github.com/Ranjandas/urumi/pkg/version"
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

// openLog starts the log next to the database. Urumi works without one, so a failure is only a warning.
func openLog(cmd *cobra.Command, baseDir string, debug bool) (closeLog func()) {
	l, err := applog.Open(filepath.Join(baseDir, "logs"), debug, cmd.ErrOrStderr())
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: Urumi can't write its log: %v\n", err)
		return func() {}
	}
	slog.Info("started", "command", cmd.Name(), "version", version.Version, "os", runtime.GOOS, "arch", runtime.GOARCH)
	if debug {
		fmt.Fprintf(cmd.ErrOrStderr(), "Log: %s\n", l.Path())
	}
	return func() {
		slog.Info("stopped")
		_ = l.Close()
	}
}

// Execute runs the root urumi CLI command.
func Execute() error {
	// Commands without a log file only print errors.
	slog.SetLogLoggerLevel(slog.LevelError)
	return NewRootCmd().Execute()
}
