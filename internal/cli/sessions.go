package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/store"
	"github.com/spf13/cobra"
)

func newSessionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "Delete finished attempts with their answers, reports and files",
	}
	cmd.AddCommand(newSessionsDeleteCmd(), newSessionsPruneCmd())
	return cmd
}

func openSessions(dbFlag string) (*store.Store, string, error) {
	dbPath, err := defaultDBPath(dbFlag)
	if err != nil {
		return nil, "", err
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, "", fmt.Errorf("open store: %w", err)
	}
	return st, filepath.Join(filepath.Dir(dbPath), "sessions"), nil
}

func newSessionsDeleteCmd() *cobra.Command {
	var dbPath string
	cmd := &cobra.Command{
		Use:   "delete <session-id>...",
		Short: "Delete finished attempts. Attempts whose lab may still exist are refused",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, stateDir, err := openSessions(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			for _, id := range args {
				if err := st.DeleteSession(cmd.Context(), id); err != nil {
					return fmt.Errorf("%s: %w", id, err)
				}
				if err := os.RemoveAll(filepath.Join(stateDir, id)); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Deleted %s\n", id)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}

func newSessionsPruneCmd() *cobra.Command {
	var dbPath, olderThan string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "prune --older-than <days>d",
		Short: "Delete all finished attempts older than a number of days",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			days, err := strconv.Atoi(strings.TrimSuffix(olderThan, "d"))
			if err != nil || days < 0 || !strings.HasSuffix(olderThan, "d") {
				return fmt.Errorf("--older-than must be a number of days such as 90d, not %q", olderThan)
			}
			st, stateDir, err := openSessions(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			sessions, err := st.ListSessions(cmd.Context())
			if err != nil {
				return err
			}
			cutoff := time.Now().AddDate(0, 0, -days)
			verb, count := "Deleted", 0
			if dryRun {
				verb = "Would delete"
			}
			for _, rec := range sessions {
				finished := rec.State == "completed" || rec.State == "abandoned" || rec.State == "failed"
				if !finished || !rec.CreatedAt.Before(cutoff) {
					continue
				}
				if !dryRun {
					err := st.DeleteSession(cmd.Context(), rec.ID)
					if errors.Is(err, store.ErrSessionInUse) || errors.Is(err, store.ErrNotFound) {
						continue // It changed since it was listed.
					}
					if err != nil {
						return err
					}
					if err := os.RemoveAll(filepath.Join(stateDir, rec.ID)); err != nil {
						return err
					}
				}
				count++
				fmt.Fprintf(cmd.OutOrStdout(), "%s %s (%s, %s)\n", verb, rec.ID, scenarioLabel(rec.PackID, rec.ScenarioID), rec.CreatedAt.Local().Format(time.DateOnly))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %d attempt(s)\n", verb, count)
			return nil
		},
	}
	cmd.Flags().StringVar(&olderThan, "older-than", "", "Age in days, such as 90d")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "List the attempts without deleting them")
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	_ = cmd.MarkFlagRequired("older-than")
	return cmd
}
