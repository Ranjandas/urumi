package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/grader"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/version"
)

func seedCLITestReportDB(t *testing.T) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "urumi.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	sid := "sess-cli-rep-1"
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:              sid,
		PackID:          "smoke-local",
		PackVersion:     "1.0.0",
		PackDir:         tmp,
		Profile:         "exec",
		Driver:          "exec",
		Mode:            "strict",
		State:           "completed",
		DurationSeconds: 900,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	rep := grader.ExamReport{
		SchemaVersion: version.ReportSchema,
		SessionID:     sid,
		PackID:        "smoke-local",
		PackTitle:     "Smoke Local",
		Mode:          "strict",
		PassingScore:  70,
		Passed:        true,
		Score:         100,
		MaxScore:      100,
		Percentage:    100,
		Domains:       []grader.DomainScore{{DomainID: "core", Title: "Core", Score: 100, MaxScore: 100, Percentage: 100}},
		Questions:     []grader.QuestionResult{{QuestionID: "q01", Title: "Smoke Task", Type: "lab", Domain: "core", Passed: true, Score: 100, MaxScore: 100}},
		GeneratedAt:   time.Now().UTC(),
	}
	raw, _ := json.Marshal(rep)
	if err := st.SaveReport(ctx, &store.ReportRecord{
		SessionID:     sid,
		SchemaVersion: rep.SchemaVersion,
		Passed:        true,
		Score:         100,
		MaxScore:      100,
		Percentage:    100,
		ReportJSON:    string(raw),
	}); err != nil {
		t.Fatalf("save report: %v", err)
	}
	return dbPath, sid
}

func TestReportCLIListAndExport(t *testing.T) {
	dbPath, sid := seedCLITestReportDB(t)
	tmpOut := t.TempDir()

	// list --json
	cmd := NewRootCmd()
	var listOut bytes.Buffer
	cmd.SetOut(&listOut)
	cmd.SetArgs([]string{"report", "list", "--db", dbPath, "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("report list failed: %v", err)
	}
	if !strings.Contains(listOut.String(), sid) {
		t.Fatalf("expected session id in report list: %s", listOut.String())
	}

	// export pdf/json/md
	for _, tc := range []struct {
		fmt    string
		prefix string
	}{
		{"pdf", "%PDF-"},
		{"json", "{"},
		{"md", "# Urumi Score Report"},
	} {
		outFile := filepath.Join(tmpOut, "out."+tc.fmt)
		expCmd := NewRootCmd()
		expCmd.SetArgs([]string{"report", "export", sid, "--db", dbPath, "--format", tc.fmt, "--output", outFile})
		if err := expCmd.Execute(); err != nil {
			t.Fatalf("report export %s failed: %v", tc.fmt, err)
		}
		got, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read exported %s: %v", tc.fmt, err)
		}
		if !strings.Contains(string(got), tc.prefix) {
			t.Fatalf("exported %s missing prefix %q", tc.fmt, tc.prefix)
		}
	}

	// Incomplete report appears as INCOMPLETE in table and incomplete=true in JSON.
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	incSID := "sess-cli-incomplete"
	_ = st.CreateSession(context.Background(), &store.SessionRecord{
		ID: incSID, PackID: "smoke-local", PackVersion: "1.0.0", PackDir: tmpOut,
		Profile: "exec", Driver: "exec", Mode: "strict", State: "completed", DurationSeconds: 900,
	})
	incRep := grader.ExamReport{
		SchemaVersion: version.ReportSchema, SessionID: incSID, PackID: "smoke-local",
		PackTitle: "Smoke Local", Mode: "strict", PassingScore: 70, Passed: false, Incomplete: true, ErrorCount: 1,
		Score: 80, MaxScore: 100, Percentage: 80, GeneratedAt: time.Now().UTC(),
	}
	incRaw, _ := json.Marshal(incRep)
	_ = st.SaveReport(context.Background(), &store.ReportRecord{
		SessionID: incSID, SchemaVersion: incRep.SchemaVersion, Passed: false,
		Score: 80, MaxScore: 100, Percentage: 80, ReportJSON: string(incRaw),
	})
	_ = st.Close()

	tableCmd := NewRootCmd()
	var tableOut bytes.Buffer
	tableCmd.SetOut(&tableOut)
	tableCmd.SetArgs([]string{"report", "list", "--db", dbPath})
	if err := tableCmd.Execute(); err != nil {
		t.Fatalf("report list table failed: %v", err)
	}
	if !strings.Contains(tableOut.String(), "INCOMPLETE") {
		t.Fatalf("expected INCOMPLETE in report list output:\n%s", tableOut.String())
	}
}
