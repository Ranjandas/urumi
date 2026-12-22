package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/server"
	"github.com/Ranjandas/urumi/internal/store"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/spf13/cobra"
)

const uiShutdownTimeout = 30 * time.Second

func newUICmd() *cobra.Command {
	var port int
	var packDirs []string
	var dbPath string
	var noOpen bool

	cmd := &cobra.Command{
		Use:   "ui",
		Short: "Start the local Urumi web server and open the workbench UI",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dbPath == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return fmt.Errorf("resolve home directory: %w", err)
				}
				dbPath = filepath.Join(home, ".urumi", "urumi.db")
			}

			st, err := store.Open(dbPath)
			if err != nil {
				return fmt.Errorf("open store: %w", err)
			}
			defer st.Close()

			sandbox.HideData(dbPath)
			baseDir := filepath.Dir(dbPath)
			stateDir := filepath.Join(baseDir, "sessions")
			_ = engine.RepairStateTreePermissions(stateDir)
			_ = engine.RepairStateTreePermissions(filepath.Join(baseDir, "terraform-state"))

			reg, closeDrivers, err := newDefaultDriverRegistry(baseDir, baseDir)
			if err != nil {
				return err
			}
			defer closeDrivers()

			srv, err := server.New(server.Config{
				Addr:     fmt.Sprintf("127.0.0.1:%d", port),
				Store:    st,
				Drivers:  reg,
				PackDirs: packDirs,
				StateDir: stateDir,
				// New installs get the official catalog once. URUMI_NO_DEFAULT_CATALOG=1 turns that off, for tests
				// and CI.
				DefaultCatalogURL: defaultCatalogURL(),
				CatalogAutoSync:   true,
			})
			if err != nil {
				return err
			}

			sigCh := make(chan os.Signal, 2)
			signal.Notify(sigCh, shutdownSignals()...)
			defer signal.Stop(sigCh)

			if _, err := srv.Start(context.Background()); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			authURL := srv.AuthURL()
			fmt.Fprintf(out, "Urumi UI listening on %s\n", srv.BaseURL())
			fmt.Fprintf(out, "Open browser: %s\n", authURL)
			fmt.Fprintln(out, "Closed the browser tab? Open this link again to get back to your lab. It works until Urumi stops.")
			if w := sandbox.Warning(); w != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "\n%s\n\n", w)
			}

			if warnErr := reportUnfinishedSessions(context.Background(), st, out); warnErr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not check unfinished sessions: %v\n", warnErr)
			}

			if !noOpen {
				// Never the link above: its key works until Urumi stops, and a program's arguments are no secret.
				openURL, err := srv.MintAutoOpenURL()
				if err != nil {
					return err
				}
				go func() {
					start := time.Now()
					// Later, it is the browser that ended, on systems where the command waits for it.
					if err := browserCommand(runtime.GOOS, openURL).Run(); err != nil && time.Since(start) < 10*time.Second {
						fmt.Fprintln(cmd.ErrOrStderr(), "The browser didn't open. Open the link above yourself.")
					}
				}()
			}

			return runUIServer(srv, sigCh, out, uiShutdownTimeout)
		},
	}

	cmd.Flags().IntVar(&port, "port", 0, "TCP port on 127.0.0.1 to listen on (0 picks an ephemeral port)")
	cmd.Flags().StringSliceVar(&packDirs, "pack-dir", nil, "Folders to search for scenarios")
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "Do not automatically open the browser")
	return cmd
}

func reportUnfinishedSessions(ctx context.Context, st *store.Store, out io.Writer) error {
	if st == nil || out == nil {
		return nil
	}
	sessions, err := st.ListActiveOrOrphanedSessions(ctx)
	if err != nil {
		return err
	}
	var unfinished, kept, inUse []store.SessionRecord
	for _, rec := range sessions {
		if engine.OwnedElsewhere(&rec) {
			inUse = append(inUse, rec)
		} else if engine.SessionState(rec.State) == engine.StateKept {
			kept = append(kept, rec)
		} else {
			unfinished = append(unfinished, rec)
		}
	}

	if len(kept) > 0 {
		fmt.Fprintf(out, "\nNotice: %d lab(s) you chose to keep may still be running:\n", len(kept))
		for _, rec := range kept {
			fmt.Fprintf(out, "  - %s (scenario=%s, driver=%s)\n", rec.ID, scenarioLabel(rec.PackID, rec.ScenarioID), rec.Driver)
		}
		fmt.Fprintln(out, "Select Stop lab in the Library to remove them, or run:")
		fmt.Fprintln(out, "  urumi cleanup --include-kept")
	}
	if len(inUse) > 0 {
		fmt.Fprintf(out, "\nNotice: %d session(s) are in progress in another Urumi window:\n", len(inUse))
		for _, rec := range inUse {
			fmt.Fprintf(out, "  - %s (scenario=%s, state=%s, process=%d)\n", rec.ID, scenarioLabel(rec.PackID, rec.ScenarioID), rec.State, rec.OwnerPID)
		}
	}
	if len(unfinished) == 0 {
		return nil
	}

	fmt.Fprintf(out, "\nNotice: found %d unfinished session(s) in the database (left untouched):\n", len(unfinished))
	for _, rec := range unfinished {
		fmt.Fprintf(out, "  - %s (scenario=%s, driver=%s, state=%s)\n", rec.ID, scenarioLabel(rec.PackID, rec.ScenarioID), rec.Driver, rec.State)
	}
	fmt.Fprintln(out, "Submit them or remove their labs in the Library, or clean them up with:")
	fmt.Fprintln(out, "  urumi cleanup --dry-run")
	fmt.Fprintln(out, "  urumi cleanup")
	return nil
}

func runUIServer(srv *server.Server, sigCh <-chan os.Signal, out io.Writer, shutdownTimeout time.Duration) error {
	if out == nil {
		out = io.Discard
	}
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- srv.Wait()
	}()

	select {
	case err := <-waitCh:
		return err
	case <-sigCh:
	}

	active := srv.ActiveSessionCount(context.Background())
	if active == 0 {
		httpDone := make(chan error, 1)
		go func() {
			httpCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			httpDone <- srv.Shutdown(httpCtx)
		}()
		select {
		case <-httpDone:
			return <-waitCh
		case <-sigCh:
			fmt.Fprintln(out, "\nInterrupted again, exiting immediately.")
			return nil
		}
	}

	fmt.Fprintf(out, "\nStopping Urumi: tearing down %d active lab(s) (timeout %s). Press Ctrl+C again to exit immediately.\n", active, shutdownTimeout)

	tdCtx, tdCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer tdCancel()

	done := make(chan []server.AbandonResult, 1)
	go func() {
		httpCtx, httpCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(httpCtx)
		httpCancel()
		done <- srv.AbandonActiveSessions(tdCtx, func(line string) {
			fmt.Fprintln(out, line)
		})
	}()

	select {
	case results := <-done:
		orphaned := 0
		for _, res := range results {
			if res.State == engine.StateOrphaned {
				orphaned++
				fmt.Fprintf(out, "Failed to tear down session %s (%s): %s\n", res.SessionID, res.Driver, res.Error)
			}
		}
		if orphaned > 0 {
			fmt.Fprintln(out, "Some labs could not be torn down and were marked orphaned. Run 'urumi cleanup' to remove them.")
		} else if len(results) > 0 {
			fmt.Fprintf(out, "Tore down %d active lab(s) and marked session(s) abandoned.\n", len(results))
		}
		select {
		case err := <-waitCh:
			return err
		case <-time.After(2 * time.Second):
			return nil
		}
	case <-sigCh:
		tdCancel()
		markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
		srv.MarkActiveSessionsOrphaned(markCtx, "abandoned on shutdown: interrupted by second Ctrl+C")
		markCancel()
		fmt.Fprintln(out, "\nInterrupted during cleanup; exiting immediately. Run 'urumi cleanup' to remove remaining labs.")
		return nil
	}
}

// newDefaultDriverRegistry sets up the drivers. dataDir always holds the Terraform state, because
// losing it means that nothing can remove the lab.
func newDefaultDriverRegistry(baseDir, dataDir string) (*pkgdriver.Registry, func(), error) {
	reg := pkgdriver.NewRegistry()
	for _, drv := range []pkgdriver.Driver{
		driver.NewExecDriver(),
		driver.NewComposeDriver(baseDir),
		driver.NewTerraformDriver(filepath.Join(dataDir, "terraform-state")),
	} {
		if err := reg.Register(drv); err != nil {
			return nil, nil, fmt.Errorf("register driver: %w", err)
		}
	}
	closePlugins := driver.DiscoverPlugins(driver.DefaultPluginDirs(baseDir), reg, func(err error) {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
	})
	return reg, closePlugins, nil
}

// browserCommand returns the command that opens targetURL, which holds a sign-in code, in the browser.
func browserCommand(goos, targetURL string) *exec.Cmd {
	switch goos {
	case "darwin":
		// Other users can see a program's arguments, so the address goes through standard input.
		cmd := exec.Command("osascript", "-")
		cmd.Stdin = strings.NewReader(fmt.Sprintf("open location %q\n", targetURL))
		return cmd
	case "windows":
		return exec.Command("cmd", "/c", "start", targetURL)
	default:
		// The browser itself is started with the address as an argument, so the server checks that the one
		// who uses the code is the person who runs Urumi.
		return exec.Command("xdg-open", targetURL)
	}
}

// defaultCatalogURL is the catalog that `urumi ui` subscribes new installs to, unless URUMI_NO_DEFAULT_CATALOG is set.
func defaultCatalogURL() string {
	if v := strings.TrimSpace(os.Getenv("URUMI_NO_DEFAULT_CATALOG")); v != "" && v != "0" && !strings.EqualFold(v, "false") {
		return ""
	}
	return server.DefaultCatalogURL
}
