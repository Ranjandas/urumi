package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ranjandas/urumi/internal/grader"
	"github.com/Ranjandas/urumi/internal/report"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/spf13/cobra"
)

func newReportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Inspect and export saved score reports (PDF, JSON, Markdown)",
	}
	cmd.AddCommand(newReportListCmd())
	cmd.AddCommand(newReportExportCmd())
	return cmd
}

func defaultDBPath(flagVal string) (string, error) {
	if strings.TrimSpace(flagVal) != "" {
		return flagVal, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".urumi", "urumi.db"), nil
}

func newReportListCmd() *cobra.Command {
	var dbPath string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List sessions with persisted scoring reports",
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolvedDB, err := defaultDBPath(dbPath)
			if err != nil {
				return err
			}
			st, err := store.Open(resolvedDB)
			if err != nil {
				return fmt.Errorf("open store: %w", err)
			}
			defer st.Close()

			sessions, err := st.ListSessions(cmd.Context())
			if err != nil {
				return err
			}
			reports, err := st.ListReports(cmd.Context())
			if err != nil {
				return err
			}

			type reportListRow struct {
				SessionID  string  `json:"sessionId"`
				PackID     string  `json:"packId"`
				ScenarioID string  `json:"scenarioId"`
				Mode       string  `json:"mode"`
				Passed     bool    `json:"passed"`
				Incomplete bool    `json:"incomplete,omitempty"`
				ErrorCount int     `json:"errorCount,omitempty"`
				Score      float64 `json:"score"`
				MaxScore   float64 `json:"maxScore"`
				Percentage float64 `json:"percentage"`
				CreatedAt  string  `json:"createdAt"`
			}

			var rows []reportListRow
			for _, s := range sessions {
				rep, ok := reports[s.ID]
				if !ok {
					continue
				}
				row := reportListRow{
					SessionID:  s.ID,
					PackID:     s.PackID,
					ScenarioID: s.ScenarioID,
					Mode:       s.Mode,
					Passed:     rep.Passed,
					Score:      rep.Score,
					MaxScore:   rep.MaxScore,
					Percentage: rep.Percentage,
					CreatedAt:  rep.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
				}
				if decoded, decErr := grader.DecodeReport([]byte(rep.ReportJSON)); rep.ReportJSON != "" && decErr == nil {
					row.Incomplete = decoded.IsIncomplete()
					row.ErrorCount = decoded.EffectiveErrorCount()
					if row.Incomplete {
						row.Passed = false
					}
				}
				rows = append(rows, row)
			}

			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{"reports": rows})
			}
			if len(rows) == 0 {
				fmt.Fprintln(out, "No persisted reports found.")
				return nil
			}
			for _, r := range rows {
				verdict := "FAIL"
				if r.Incomplete {
					verdict = "INCOMPLETE"
				} else if r.Passed {
					verdict = "PASS"
				}
				fmt.Fprintf(out, "%-20s %-18s %-8s %-10s %.1f/%.1f (%.1f%%) %s\n",
					r.SessionID, scenarioLabel(r.PackID, r.ScenarioID), r.Mode, verdict, r.Score, r.MaxScore, r.Percentage, r.CreatedAt)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output report index as JSON")
	return cmd
}

func newReportExportCmd() *cobra.Command {
	var format string
	var outputPath string
	var dbPath string

	cmd := &cobra.Command{
		Use:   "export <session-id>",
		Short: "Export a score report to PDF, JSON (report.v1), or Markdown",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sessionID := args[0]
			resolvedDB, err := defaultDBPath(dbPath)
			if err != nil {
				return err
			}
			st, err := store.Open(resolvedDB)
			if err != nil {
				return fmt.Errorf("open store: %w", err)
			}
			defer st.Close()

			rec, err := st.GetReport(cmd.Context(), sessionID)
			if err != nil {
				return fmt.Errorf("load report for %s: %w", sessionID, err)
			}

			rep, err := grader.DecodeReport([]byte(rec.ReportJSON))
			if err != nil {
				return fmt.Errorf("decode persisted report: %w", err)
			}

			normFmt := strings.ToLower(strings.TrimSpace(format))
			var data []byte
			var ext string
			switch normFmt {
			case "pdf", "":
				data, err = report.ExportPDF(&rep)
				ext = "pdf"
			case "json":
				data, err = report.ExportJSON(&rep)
				ext = "json"
			case "md", "markdown":
				data, err = report.ExportMarkdown(&rep)
				ext = "md"
			default:
				return fmt.Errorf("unsupported export format %q (use pdf, json, or md)", format)
			}
			if err != nil {
				return err
			}

			if outputPath == "-" {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}

			dest := strings.TrimSpace(outputPath)
			if dest == "" {
				dest = fmt.Sprintf("urumi-report-%s.%s", sessionID, ext)
			}
			if err := os.WriteFile(dest, data, 0o644); err != nil {
				return fmt.Errorf("write %s: %w", dest, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Exported %s (%d bytes)\n", dest, len(data))
			return nil
		},
	}

	cmd.Flags().StringVar(&format, "format", "pdf", "Export format: pdf, json, or md")
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Output file path (use '-' for stdout)")
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}
