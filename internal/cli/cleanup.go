package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/toolcache"
	"github.com/spf13/cobra"
)

func newCleanupCmd() *cobra.Command {
	var dryRun bool
	var yes bool
	var includeKept bool
	var force bool
	var jsonOut bool
	var dbPath string
	var tools bool

	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Discover and clean up stranded lab sessions and orphan infrastructure",
		Long: `Find labs that were left running and remove them.

Labs you chose to keep after a practice run are listed separately and left alone,
unless you pass --include-kept. Scenarios that a running Urumi process is using are
also left alone, unless you pass --force, which destroys them.

Containers and clusters that look like labs, but that this installation has no record
of, are only listed. Remove them yourself if you recognise them.

If it can't look for some labs, for example because Docker isn't running, it says so and
exits with status 1.

With --tools, it removes the tools Urumi downloaded for labs instead, if no installed
pack and no session still needs them. A lab that needs one again downloads it again.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dbPath == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return fmt.Errorf("resolve home directory: %w", err)
				}
				dbPath = filepath.Join(home, ".urumi", "urumi.db")
			}

			sandbox.HideData(dbPath)
			baseDir := filepath.Dir(dbPath)
			stateDir := filepath.Join(baseDir, "sessions")
			if !dryRun {
				_ = engine.RepairStateTreePermissions(stateDir)
				_ = engine.RepairStateTreePermissions(filepath.Join(baseDir, "terraform-state"))
			}

			st, err := store.Open(dbPath)
			if err != nil {
				return fmt.Errorf("open store: %w", err)
			}
			defer st.Close()

			if tools {
				return cleanupTools(cmd, st, baseDir, dryRun, yes, jsonOut)
			}

			defer openLog(cmd, baseDir, false)()

			reg, closeDrivers, err := newDefaultDriverRegistry(baseDir, baseDir)
			if err != nil {
				return err
			}
			defer closeDrivers()

			ctx, stop := interruptContext(cmd.Context())
			defer stop()
			// A lab can outlive its session record, so ask every plugin.
			reg.LoadAll()
			reaper := engine.NewReaper(st, reg, stateDir)
			found, err := reaper.Discover(ctx)
			if err != nil {
				return err
			}
			unchecked := reaper.Unchecked()
			found, manual := engine.SplitManual(found)
			// labs is what this run removes; kept is what it leaves alone.
			candidates, inUse := engine.SplitInUse(found)
			if force {
				candidates, inUse = found, []engine.StrandedLab{}
			}
			labs, kept := engine.SplitKept(candidates)
			if includeKept {
				labs, kept = candidates, []engine.StrandedLab{}
			}
			out := cmd.OutOrStdout()
			if !jsonOut {
				printInUseLabs(out, inUse)
				printManualLabs(out, manual)
				printUnchecked(out, unchecked)
			}
			uncheckedErr := uncheckedError(unchecked)

			if len(labs) == 0 {
				if jsonOut {
					if err := json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{
						"dryRun":    dryRun,
						"labs":      []engine.StrandedLab{},
						"keptLabs":  kept,
						"inUse":     inUse,
						"manual":    manual,
						"unchecked": unchecked,
						"results":   []engine.CleanupResult{},
					}); err != nil {
						return err
					}
					return uncheckedErr
				}
				if uncheckedErr != nil {
					fmt.Fprintln(out, "Found nothing else to remove.")
				} else {
					fmt.Fprintln(out, "No stranded labs or orphan resources found.")
				}
				printKeptLabs(out, kept)
				return uncheckedErr
			}

			if dryRun {
				results, _ := reaper.Cleanup(ctx, labs, true, nil)
				if jsonOut {
					if err := json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{
						"dryRun":    true,
						"labs":      labs,
						"keptLabs":  kept,
						"inUse":     inUse,
						"manual":    manual,
						"unchecked": unchecked,
						"results":   results,
					}); err != nil {
						return err
					}
					return uncheckedErr
				}
				stranded, included := engine.SplitKept(labs)
				if len(stranded) > 0 {
					fmt.Fprintf(out, "Discovered %d stranded lab(s) (dry-run):\n", len(stranded))
					printLabs(out, stranded)
				}
				if len(included) > 0 {
					fmt.Fprintf(out, "%d lab(s) you chose to keep, which --include-kept also removes (dry-run):\n", len(included))
					printLabs(out, included)
				}
				printKeptLabs(out, kept)
				return uncheckedErr
			}

			if !yes {
				fmt.Fprintf(out, "Found %d lab(s) to remove:\n", len(labs))
				printLabs(out, labs)
				printKeptLabs(out, kept)
				fmt.Fprint(cmd.OutOrStdout(), "Proceed with cleanup? [y/N]: ")
				reader := bufio.NewReader(cmd.InOrStdin())
				line, _ := reader.ReadString('\n')
				ans := strings.ToLower(strings.TrimSpace(line))
				if ans != "y" && ans != "yes" {
					fmt.Fprintln(cmd.OutOrStdout(), "Cleanup aborted.")
					return nil
				}
			}

			logSink := func(line string) {
				if !jsonOut {
					fmt.Fprintln(cmd.ErrOrStderr(), line)
				}
			}
			results, cleanupErr := reaper.Cleanup(ctx, labs, false, logSink)

			if jsonOut {
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{
					"dryRun":    false,
					"labs":      labs,
					"keptLabs":  kept,
					"inUse":     inUse,
					"manual":    manual,
					"unchecked": unchecked,
					"results":   results,
				}); err != nil {
					return err
				}
				return errors.Join(cleanupErr, uncheckedErr)
			}

			for _, res := range results {
				if res.Cleaned {
					fmt.Fprintf(cmd.OutOrStdout(), "Cleaned %s (driver=%s)\n", res.SessionID, res.Driver)
				} else if res.Error != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "Failed %s (driver=%s): %s\n", res.SessionID, res.Driver, res.Error)
				}
			}
			return errors.Join(cleanupErr, uncheckedErr)
		},
	}

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "List stranded labs without tearing down resources")
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm cleanup without prompting")
	cmd.Flags().BoolVar(&includeKept, "include-kept", false, "Also remove labs you chose to keep after a practice run")
	cmd.Flags().BoolVar(&force, "force", false, "Also destroy sessions that a running Urumi process is using")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit machine-readable JSON output")
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	cmd.Flags().BoolVar(&tools, "tools", false, "Remove downloaded tools that no installed pack or session needs, instead of labs")
	return cmd
}

// cleanupTools removes the downloaded tools that no installed pack declares and no session uses.
func cleanupTools(cmd *cobra.Command, st *store.Store, baseDir string, dryRun, yes, jsonOut bool) error {
	packs, err := st.ListInstalledPacks(cmd.Context())
	if err != nil {
		return err
	}
	var dirs []string
	for _, p := range packs {
		if p.LocalPath != "" {
			dirs = append(dirs, p.LocalPath)
		}
	}
	cache := toolcache.New(filepath.Join(baseDir, "tools"))
	unused, used, err := engine.UnusedTools(cache, dirs, filepath.Join(baseDir, "sessions"))
	if err != nil {
		return err
	}
	var size, keptSize int64
	for _, e := range unused {
		size += e.Bytes
	}
	for _, e := range used {
		keptSize += e.Bytes
	}
	out := cmd.OutOrStdout()
	report := func(removed []string) error {
		return json.NewEncoder(out).Encode(map[string]any{
			"dryRun": dryRun, "unused": nonNilEntries(unused), "used": nonNilEntries(used), "removed": append([]string{}, removed...),
		})
	}
	if len(unused) == 0 {
		if jsonOut {
			return report(nil)
		}
		fmt.Fprintf(out, "No unused tools. %d downloaded %s still needed (%s).\n", len(used), plural(len(used), "tool is", "tools are"), toolcache.FormatSize(keptSize))
		return nil
	}
	if !jsonOut {
		fmt.Fprintf(out, "%d downloaded %s no installed pack or session needs (%s):\n", len(unused), plural(len(unused), "tool", "tools"), toolcache.FormatSize(size))
		for _, e := range unused {
			fmt.Fprintf(out, "  - %s (%s)\n", e.Dir, toolcache.FormatSize(e.Bytes))
		}
		if len(used) > 0 {
			fmt.Fprintf(out, "Keeping %d still needed (%s).\n", len(used), toolcache.FormatSize(keptSize))
		}
	}
	if dryRun {
		if jsonOut {
			return report(nil)
		}
		return nil
	}
	if !yes && !jsonOut {
		fmt.Fprint(out, "Remove them? [y/N]: ")
		line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
		if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
			fmt.Fprintln(out, "Cleanup aborted.")
			return nil
		}
	}
	if jsonOut && !yes {
		return fmt.Errorf("add --yes to remove tools with --json")
	}
	var removed []string
	var firstErr error
	for _, e := range unused {
		if err := cache.Remove(e.SHA256); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("remove %s: %w", e.Dir, err)
			}
			continue
		}
		removed = append(removed, e.SHA256)
	}
	if jsonOut {
		if err := report(removed); err != nil {
			return err
		}
		return firstErr
	}
	fmt.Fprintf(out, "Removed %d %s.\n", len(removed), plural(len(removed), "tool", "tools"))
	return firstErr
}

func nonNilEntries(e []toolcache.Entry) []toolcache.Entry {
	if e == nil {
		return []toolcache.Entry{}
	}
	return e
}

func printLabs(out io.Writer, labs []engine.StrandedLab) {
	for _, lab := range labs {
		fmt.Fprintf(out, "  - %s (driver=%s, state=%s, resources=%d)\n", lab.SessionID, lab.Driver, lab.State, len(lab.Resources))
	}
}

// printInUseLabs lists labs that cleanup leaves alone because a running Urumi process uses them.
func printInUseLabs(out io.Writer, inUse []engine.StrandedLab) {
	if len(inUse) == 0 {
		return
	}
	fmt.Fprintf(out, "Leaving %d session(s) in progress (close them in Urumi, or add --force to destroy them):\n", len(inUse))
	for _, lab := range inUse {
		fmt.Fprintf(out, "  - %s (driver=%s, state=%s, used by process %d)\n", lab.SessionID, lab.Driver, lab.State, lab.OwnerPID)
	}
}

// printManualLabs lists resources that cleanup never removes because they may not be Urumi's.
func printManualLabs(out io.Writer, manual []engine.StrandedLab) {
	if len(manual) == 0 {
		return
	}
	fmt.Fprintf(out, "Leaving %d item(s) that look like labs, but that this installation has no record of. If you recognise them, remove them with:\n", len(manual))
	for _, lab := range manual {
		switch lab.Driver {
		case "kind":
			fmt.Fprintf(out, "  kind delete cluster --name urumi-%s\n", lab.SessionID)
		case "minikube":
			fmt.Fprintf(out, "  MINIKUBE_HOME=~/.urumi/.minikube minikube delete --profile urumi-%s\n", lab.SessionID)
		default:
			fmt.Fprintf(out, "  docker compose -p urumi-%s down -v\n", lab.SessionID)
		}
	}
}

// printUnchecked lists the kinds of lab that cleanup couldn't look for.
func printUnchecked(out io.Writer, unchecked []engine.UncheckedDriver) {
	for _, u := range unchecked {
		fmt.Fprintf(out, "Couldn't check for %s labs: %s\n", driverTitle(u.Driver), u.Error)
	}
}

func uncheckedError(unchecked []engine.UncheckedDriver) error {
	if len(unchecked) == 0 {
		return nil
	}
	var names []string
	for _, u := range unchecked {
		names = append(names, driverTitle(u.Driver))
	}
	return fmt.Errorf("some labs may still be there, because Urumi couldn't check %s. Fix the problem above, then run urumi cleanup again", strings.Join(names, ", "))
}

func driverTitle(name string) string {
	switch name {
	case "docker-compose":
		return "Docker Compose"
	case "terraform":
		return "Terraform"
	}
	return name
}

// printKeptLabs lists labs that cleanup leaves alone because the candidate chose to keep them.
func printKeptLabs(out io.Writer, kept []engine.StrandedLab) {
	if len(kept) == 0 {
		return
	}
	fmt.Fprintf(out, "Leaving %d lab(s) you chose to keep (add --include-kept to remove them):\n", len(kept))
	printLabs(out, kept)
}
