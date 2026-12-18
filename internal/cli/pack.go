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

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/packmgr"
	"github.com/Ranjandas/urumi/internal/packtest"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/spf13/cobra"
)

func newPackCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pack",
		Short: "Install, update, list, validate, and test Urumi packs",
	}

	cmd.AddCommand(newPackValidateCmd())
	cmd.AddCommand(newPackTestCmd())
	cmd.AddCommand(newPackAddCmd())
	cmd.AddCommand(newPackListCmd())
	cmd.AddCommand(newPackUpdateCmd())
	cmd.AddCommand(newPackRemoveCmd())
	return cmd
}

func openPackManager(dbFlag string) (*packmgr.Manager, func(), error) {
	resolvedDB, err := defaultDBPath(dbFlag)
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(resolvedDB)
	if err != nil {
		return nil, nil, fmt.Errorf("open store: %w", err)
	}
	mgr := packmgr.New(packmgr.Config{
		Store:    st,
		PacksDir: filepath.Join(filepath.Dir(resolvedDB), "packs"),
	})
	return mgr, func() { _ = st.Close() }, nil
}

func newPackValidateCmd() *cobra.Command {
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "validate <path>",
		Short: "Validate a scenario, or a pack with all its scenarios, against the urumi.dev/v1beta1 schema and semantic rules",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := pack.ValidatePath(args[0])
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				if err := enc.Encode(report); err != nil {
					return err
				}
			} else if report.Valid {
				fmt.Fprintf(out, "PASS %s (%s v%s)\n", report.PackDir, report.PackID, report.Version)
				writeScenarioResults(out, report)
				for _, w := range report.Warnings {
					fmt.Fprintf(out, "  ! WARNING [%s] %s\n", w.Path, w.Message)
				}
			} else {
				fmt.Fprintf(out, "FAIL %s (%d issue(s))\n", report.PackDir, len(report.Issues))
				writeScenarioResults(out, report)
				for _, iss := range report.Issues {
					fmt.Fprintf(out, "  - [%s] %s\n", iss.Path, iss.Message)
				}
				for _, w := range report.Warnings {
					fmt.Fprintf(out, "  ! WARNING [%s] %s\n", w.Path, w.Message)
				}
			}

			if !report.Valid {
				return fmt.Errorf("validation failed with %d issue(s)", len(report.Issues))
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&asJSON, "json", false, "Output validation report as JSON")
	return cmd
}

func newPackTestCmd() *cobra.Command {
	var profile string
	var keepOnFail bool
	var asJSON bool
	var trust bool
	var allowUnsandboxed bool
	var scenarioID string

	cmd := &cobra.Command{
		Use:   "test <path>",
		Short: "Run an automated baseline-fail and solve-all pass verification against a scenario",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := resolveScenarioDir(args[0], scenarioID)
			if err != nil {
				return err
			}
			args = []string{dir}
			baseDir, err := os.MkdirTemp("", "urumi-packtest-drivers-*")
			if err != nil {
				return err
			}
			defer os.RemoveAll(baseDir)
			driverDir := baseDir
			dbPath, err := defaultDBPath("")
			if err != nil {
				return err
			}
			dataDir := filepath.Dir(dbPath)
			if w := sandbox.Warning(); w != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), w)
			}
			solutions := pack.HostItem{Area: pack.AreaPrograms, Level: pack.LevelCaution, Text: "pack test also runs the pack's solution scripts as you."}
			if trust {
				// --trust skips the question, but the log still says what the pack does. A scenario that
				// turns the sandbox off also needs --allow-unsandboxed.
				p, err := pack.Load(args[0])
				if err != nil {
					return err
				}
				name := profile
				if name == "" {
					name = p.Infrastructure.DefaultProfile
				}
				rv := pack.Review(args[0], p, name, sandbox.Enabled())
				writeReview(cmd.ErrOrStderr(), rv, solutions)
				if rv.State == pack.StateUnsandboxed && rv.Why == pack.WhyPack && !allowUnsandboxed {
					return errors.New("this scenario turns the sandbox off. To run it anyway, add --allow-unsandboxed")
				}
				if rv.Why == pack.WhySandbox {
					if err := sandbox.CheckStart(); err != nil {
						return err
					}
				}
			}
			var st *store.Store
			if keepOnFail || !trust {
				opened, err := store.Open(dbPath)
				if err != nil {
					return fmt.Errorf("open store: %w", err)
				}
				defer opened.Close()
				if !trust {
					if err := confirmTrust(cmd, opened, filepath.Join(dataDir, "packs"), args[0], profile, solutions); err != nil {
						return err
					}
				}
				if keepOnFail {
					// A kept lab belongs to the normal data folder, so that urumi cleanup finds it.
					st, driverDir = opened, dataDir
				}
			}

			reg, closeDrivers, err := newDefaultDriverRegistry(driverDir, dataDir)
			if err != nil {
				return err
			}
			defer closeDrivers()

			ctx, stop := interruptContext(cmd.Context())
			defer stop()
			out := cmd.OutOrStdout()
			logFn := func(line string) {
				if !asJSON {
					fmt.Fprintln(out, line)
				}
			}

			rep, runErr := packtest.Run(ctx, packtest.Options{
				PackDir:    args[0],
				Profile:    profile,
				Registry:   reg,
				Store:      st,
				KeepOnFail: keepOnFail,
				Log:        logFn,
			})

			if asJSON && rep != nil {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				_ = enc.Encode(rep)
			} else if rep != nil {
				if rep.Passed {
					fmt.Fprintf(out, "PASS %s (profile=%s driver=%s score=%.1f/%.1f %.1f%% %dms)\n",
						rep.PackID, rep.Profile, rep.Driver, rep.SolvedReport.Score, rep.SolvedReport.MaxScore, rep.SolvedReport.Percentage, rep.DurationMs)
				} else {
					fmt.Fprintf(out, "FAIL %s: %s\n", args[0], rep.FailureReason)
					if len(rep.BaselinePassingChecks) > 0 && rep.SolvedReport == nil {
						fmt.Fprintln(out, "  baseline checks already passing:")
						for _, bc := range rep.BaselinePassingChecks {
							fmt.Fprintf(out, "    - [%s/%s] %s\n", bc.QuestionID, bc.CheckID, bc.Description)
						}
					}
					if rep.SolvedReport != nil {
						for _, q := range rep.SolvedReport.Questions {
							if q.Passed {
								continue
							}
							fmt.Fprintf(out, "  question %s (%s): %.1f/%.1f\n", q.QuestionID, q.Title, q.Score, q.MaxScore)
							for _, c := range q.Checks {
								if !c.Passed {
									fmt.Fprintf(out, "    - [%s:%s] expected=%q got=%q err=%q\n", c.CheckID, c.EffectiveStatus(), c.Expected, c.Got, c.Error)
								}
							}
						}
					}
				}
			}

			return runErr
		},
	}

	cmd.Flags().StringVar(&profile, "profile", "", "Infrastructure profile to test (defaults to the scenario's defaultProfile)")
	cmd.Flags().StringVar(&scenarioID, "scenario", "", "When <path> is a pack, the ID of the scenario to test")
	cmd.Flags().BoolVar(&trust, "trust", false, "Run the pack's commands on this computer without asking")
	cmd.Flags().BoolVar(&allowUnsandboxed, "allow-unsandboxed", false, "With --trust, run a scenario that turns the sandbox off")
	cmd.Flags().BoolVar(&keepOnFail, "keep-on-fail", false, "Preserve provisioned environment on failure for debugging")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output test report as JSON")
	return cmd
}

// writeScenarioResults lists, for a pack, each scenario that was validated with it.
func writeScenarioResults(out io.Writer, report *pack.ValidationReport) {
	for _, sc := range report.Scenarios {
		mark := "ok  "
		if !sc.Valid {
			mark = "FAIL"
		}
		fmt.Fprintf(out, "  %s %s (%s v%s)\n", mark, sc.Path, sc.ID, sc.Version)
	}
}

// resolveScenarioDir returns the folder of the scenario to test. path is a scenario, or a pack, and then scenarioID
// picks one of its scenarios.
func resolveScenarioDir(path, scenarioID string) (string, error) {
	if !pack.IsPack(path) {
		if scenarioID != "" {
			p, err := pack.Load(path)
			if err != nil {
				return "", err
			}
			if p.Metadata.ID != scenarioID {
				return "", fmt.Errorf("%s is the scenario %q, not %q", path, p.Metadata.ID, scenarioID)
			}
		}
		return path, nil
	}
	found := pack.FindScenarios(path)
	var choices []string
	for _, sub := range found.Scenarios {
		dir := filepath.Join(path, sub)
		h, err := pack.ReadHeader(dir)
		if err != nil {
			continue
		}
		if scenarioID != "" && h.Metadata.ID == scenarioID {
			return dir, nil
		}
		choices = append(choices, fmt.Sprintf("  %s (%s)", h.Metadata.ID, filepath.ToSlash(sub)))
	}
	if len(choices) == 0 {
		return "", fmt.Errorf("%s is a pack with no scenarios to test", path)
	}
	if scenarioID != "" {
		return "", fmt.Errorf("the pack in %s has no scenario %q. Its scenarios are:\n%s", path, scenarioID, strings.Join(choices, "\n"))
	}
	return "", fmt.Errorf("%s is a pack. Choose a scenario to test with --scenario <id>:\n%s", path, strings.Join(choices, "\n"))
}

func newPackAddCmd() *cobra.Command {
	var ref, subpath, commit, dbPath string
	var replace, all bool

	cmd := &cobra.Command{
		Use:   "add <source>",
		Short: "Install a pack from a local path, Git URL (optional #ref), or catalog pack ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			rec, err := mgr.Add(cmd.Context(), packmgr.AddOptions{
				Source:  args[0],
				Ref:     ref,
				Subpath: subpath,
				Commit:  commit,
				Replace: replace,
			})
			var conflict *packmgr.SourceConflictError
			if errors.As(err, &conflict) {
				return fmt.Errorf("%w. Add --replace if you want that", err)
			}
			var several *packmgr.SeveralPacksError
			if errors.As(err, &several) {
				if all {
					return addAllPacks(cmd, mgr, several)
				}
				printFoundPacks(cmd.OutOrStdout(), several)
				return errors.New("choose one with --subpath <folder>, or add them all with --all")
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Installed %s v%s (%s) -> %s\n", rec.ID, rec.Version, rec.SourceType, rec.LocalPath)
			return nil
		},
	}

	cmd.Flags().StringVar(&ref, "ref", "", "Git branch, tag, or commit to check out")
	cmd.Flags().StringVar(&commit, "commit", "", "Install exactly this commit (full ID)")
	cmd.Flags().BoolVar(&all, "all", false, "Add every pack and scenario in the source's subfolders")
	cmd.Flags().BoolVar(&replace, "replace", false, "Replace a pack with the same ID from another source")
	cmd.Flags().StringVar(&subpath, "subpath", "", "Subdirectory containing urumi.yaml inside repository")
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}

func printFoundPacks(out io.Writer, several *packmgr.SeveralPacksError) {
	fmt.Fprintf(out, "Packs and scenarios in %s:\n\n", several.Source)
	for _, p := range several.Packs {
		title := p.Title
		if p.Version != "" {
			title += " v" + p.Version
		}
		if p.Kind == pack.KindPack {
			title += fmt.Sprintf(" (pack, %d %s)", p.Scenarios, plural(p.Scenarios, "scenario", "scenarios"))
		}
		fmt.Fprintf(out, "  %s\n      %s\n", p.Subpath, title)
		if p.Installed {
			fmt.Fprintln(out, "      Already installed")
		}
		if p.Problem != "" {
			fmt.Fprintf(out, "      Can't be added: %s\n", p.Problem)
		}
	}
	if several.Incomplete {
		fmt.Fprintln(out, "\nThis source is very large, so the list may be incomplete.")
	}
	fmt.Fprintln(out)
}

// addAllPacks installs every pack and scenario that a source offers, and skips those that are installed or can't be.
func addAllPacks(cmd *cobra.Command, mgr *packmgr.Manager, several *packmgr.SeveralPacksError) error {
	out := cmd.OutOrStdout()
	var subpaths []string
	failed := 0
	for _, p := range several.Packs {
		switch {
		case p.Problem != "":
			failed++
			fmt.Fprintf(out, "Skipped %s: %s\n", p.Subpath, p.Problem)
		case p.Installed:
			fmt.Fprintf(out, "Already installed: %s\n", p.Subpath)
		default:
			subpaths = append(subpaths, p.Subpath)
		}
	}
	if len(subpaths) > 0 {
		added, err := mgr.AddSeveral(cmd.Context(), several.Source, several.Commit, subpaths)
		if err != nil {
			return err
		}
		for _, a := range added {
			if a.Err != nil {
				failed++
				fmt.Fprintf(out, "Skipped %s: %v\n", a.Subpath, a.Err)
				continue
			}
			fmt.Fprintf(out, "Installed %s v%s (%s) -> %s\n", a.Record.ID, a.Record.Version, a.Record.SourceType, a.Record.LocalPath)
		}
	}
	if several.Incomplete {
		fmt.Fprintln(out, "This source is very large, so some scenarios may be missing.")
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d scenarios could not be added", failed, len(several.Packs))
	}
	return nil
}

func newPackListCmd() *cobra.Command {
	var dbPath string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List installed packs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			packs, err := mgr.List(cmd.Context())
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{"packs": packs})
			}
			if len(packs) == 0 {
				fmt.Fprintln(out, "No installed packs registered.")
				return nil
			}
			for _, p := range packs {
				commit := p.Commit
				if len(commit) > 12 {
					commit = commit[:12]
				}
				if commit == "" {
					commit = "-"
				}
				fmt.Fprintf(out, "%-20s %-10s %-8s %-12s %s\n", p.ID, p.Version, p.SourceType, commit, p.LocalPath)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output pack list as JSON")
	return cmd
}

func newPackUpdateCmd() *cobra.Command {
	var dbPath string
	var yes bool

	cmd := &cobra.Command{
		Use:   "update [pack-id]",
		Short: "Update one installed pack (or all installed packs)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			targetID := ""
			if len(args) > 0 {
				targetID = args[0]
			}
			input := bufio.NewReader(cmd.InOrStdin())
			updated, err := mgr.Update(cmd.Context(), packmgr.UpdateOptions{
				PackID: targetID,
				Approve: func(rec store.InstalledPackRecord, commit string, files []string) bool {
					out := cmd.ErrOrStderr()
					fmt.Fprintf(out, "Update %s to commit %s. These files can run commands on your computer and change:\n", rec.ID, commit)
					for _, name := range files {
						fmt.Fprintf(out, "  %s\n", name)
					}
					return yes || askYesNo(input, out, "Apply this update?")
				},
			})
			for _, rec := range updated {
				fmt.Fprintf(cmd.OutOrStdout(), "Updated %s v%s\n", rec.ID, rec.Version)
			}
			return err
		},
	}

	cmd.Flags().BoolVar(&yes, "yes", false, "Apply updates without asking")
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}

func newPackRemoveCmd() *cobra.Command {
	var dbPath string

	cmd := &cobra.Command{
		Use:   "remove <pack-id>",
		Short: "Remove an installed pack",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			if err := mgr.Remove(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s\n", args[0])
			return nil
		},
	}

	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}
