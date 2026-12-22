package report

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/grader"
	"github.com/Ranjandas/urumi/pkg/version"
)

func sampleReport(questionCount int) *grader.Report {
	qs := make([]grader.QuestionResult, 0, questionCount)
	for i := 1; i <= questionCount; i++ {
		passed := i%2 == 1
		qs = append(qs, grader.QuestionResult{
			QuestionID:       fmt.Sprintf("q%02d", i),
			Title:            fmt.Sprintf("Configure audit policy #%d — [REDACTED]", i),
			Type:             "lab",
			Domain:           "core",
			Passed:           passed,
			Score:            boolScore(passed, 10),
			MaxScore:         10,
			SuggestedTimeSec: 120,
			TimeSpentSec:     95 + i*5,
			Explanation:      "Audit secret [REDACTED] remained scrubbed.",
			Checks: []grader.CheckResult{
				{
					CheckID:     fmt.Sprintf("chk-%d", i),
					Description: "Verify vault audit device",
					Passed:      passed,
					Score:       boolScore(passed, 10),
					MaxScore:    10,
					Ran:         `vault audit list -format=json | env=[REDACTED]`,
					Expected:    `exit_code == 0`,
					Got:         `exit_code=0 token=[REDACTED]`,
					DurationMs:  14,
				},
			},
		})
	}

	return &grader.Report{
		SchemaVersion: version.ReportSchema,
		SessionID:     "sess-report-test-01",
		PackID:        "vault-practice",
		PackTitle:     "Vault — Practice",
		Mode:          "practice",
		PassingScore:  70,
		Passed:        true,
		Score:         80,
		MaxScore:      100,
		Percentage:    80,
		Domains: []grader.DomainScore{
			{DomainID: "core", Title: "Audit &Policies", Score: 80, MaxScore: 100, Percentage: 80},
		},
		Questions:   qs,
		GeneratedAt: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
	}
}

func boolScore(ok bool, v float64) float64 {
	if ok {
		return v
	}
	return 0
}

func TestExportJSONAndMarkdown(t *testing.T) {
	rep := sampleReport(3)

	jsonBytes, err := ExportJSON(rep)
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}
	var decoded grader.Report
	if err := json.Unmarshal(jsonBytes, &decoded); err != nil {
		t.Fatalf("decode ExportJSON: %v", err)
	}
	if decoded.SchemaVersion != version.ReportSchema || decoded.Score != 80 {
		t.Fatalf("unexpected decoded JSON: %+v", decoded)
	}

	mdBytes, err := ExportMarkdown(rep)
	if err != nil {
		t.Fatalf("ExportMarkdown failed: %v", err)
	}
	md := string(mdBytes)
	for _, want := range []string{
		"# Urumi Score Report",
		"PASSED",
		"Where the points went",
		"Question by question",
		"Ran:",
		"Expected:",
		"[REDACTED]",
		UnverifiedPracticeNotice,
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
}

func TestExportPDFMultiPageAndValidStructure(t *testing.T) {
	rep := sampleReport(14)
	pdfBytes, err := ExportPDF(rep)
	if err != nil {
		t.Fatalf("ExportPDF failed: %v", err)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("expected %%PDF- header, got %q", string(pdfBytes[:min(16, len(pdfBytes))]))
	}
	if !bytes.Contains(pdfBytes, []byte("%%EOF")) {
		t.Fatalf("expected %%%%EOF marker in generated PDF")
	}
	if len(pdfBytes) < 2500 {
		t.Fatalf("unexpectedly small multi-page PDF (%d bytes)", len(pdfBytes))
	}

	pdfText := extractPDFText(t, pdfBytes)
	if !strings.Contains(pdfText, UnverifiedPracticeNotice) {
		t.Fatalf("expected inflated PDF content to include %q", UnverifiedPracticeNotice)
	}
	if !strings.Contains(pdfText, "[REDACTED]") {
		t.Fatalf("expected inflated PDF content to preserve [REDACTED]")
	}
}

func TestExportIncompleteReport(t *testing.T) {
	rep := sampleReport(2)
	rep.Passed = false
	rep.Incomplete = true
	rep.ErrorCount = 1
	rep.Questions[1].Incomplete = true
	rep.Questions[1].ErrorCount = 1
	rep.Questions[1].Status = grader.CheckStatusError
	rep.Questions[1].Checks[0].Status = grader.CheckStatusError
	rep.Questions[1].Checks[0].Error = "target exec timed out"

	mdBytes, err := ExportMarkdown(rep)
	if err != nil {
		t.Fatalf("ExportMarkdown incomplete: %v", err)
	}
	md := string(mdBytes)
	for _, want := range []string{"INCOMPLETE", "Incomplete grading:", "[ERROR", UnverifiedPracticeNotice} {
		if !strings.Contains(md, want) {
			t.Fatalf("incomplete markdown missing %q:\n%s", want, md)
		}
	}

	pdfBytes, err := ExportPDF(rep)
	if err != nil {
		t.Fatalf("ExportPDF incomplete: %v", err)
	}
	pdfText := extractPDFText(t, pdfBytes)
	for _, want := range []string{"INCOMPLETE", "ERROR", UnverifiedPracticeNotice} {
		if !strings.Contains(pdfText, want) {
			t.Fatalf("incomplete PDF missing %q", want)
		}
	}
}

func extractPDFText(t *testing.T, pdfBytes []byte) string {
	t.Helper()
	var out strings.Builder
	out.Write(pdfBytes)
	cur := pdfBytes
	for {
		idx := bytes.Index(cur, []byte("stream\n"))
		if idx < 0 {
			break
		}
		rest := cur[idx+len("stream\n"):]
		endIdx := bytes.Index(rest, []byte("endstream"))
		if endIdx < 0 {
			break
		}
		chunk := rest[:endIdx]
		if zr, err := zlib.NewReader(bytes.NewReader(chunk)); err == nil {
			if decoded, err := io.ReadAll(zr); err == nil {
				out.Write(decoded)
			}
			_ = zr.Close()
		}
		cur = rest[endIdx+len("endstream"):]
	}
	return out.String()
}

// The PDF has its own copy of the theme colours, so this checks that the two stay the same.
func TestPDFColorsMatchThemeTokens(t *testing.T) {
	css, err := os.ReadFile("../../packages/tokens/tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	// Vilakku light is the first block that sets each of these names.
	for name, c := range map[string]pdfColor{
		"ground": pdfGround, "well": pdfWell, "ink": pdfInk, "ink2": pdfInk2, "ink3": pdfInk3,
		"pass": pdfPass, "fail": pdfFail, "flag": pdfFlag, "flagt": pdfFlagTint,
		"hero": pdfHero, "heroink": pdfHeroInk, "herobrass": pdfBrass, "onhero": pdfWhite,
	} {
		m := regexp.MustCompile(`--` + name + `: (#[0-9A-Fa-f]{6});`).FindSubmatch(css)
		if m == nil {
			t.Errorf("--%s is not in tokens.css", name)
			continue
		}
		if got := fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b); !strings.EqualFold(got, string(m[1])) {
			t.Errorf("--%s is %s in tokens.css but %s in the PDF", name, m[1], got)
		}
	}
}

func TestExportMarkdownShowsTimeOver(t *testing.T) {
	rep := sampleReport(1)
	rep.DurationSec = 30 * 60
	rep.TimeTakenSec = 34*60 + 12
	md, err := ExportMarkdown(rep)
	if err != nil {
		t.Fatal(err)
	}
	if want := "| Time taken | 34:12 of 30:00 (04:12 over) |"; !strings.Contains(string(md), want) {
		t.Fatalf("markdown missing %q:\n%s", want, md)
	}
	rep.TimeTakenSec = 0
	md, _ = ExportMarkdown(rep)
	if strings.Contains(string(md), "Time taken") {
		t.Fatal("time taken shown for a report without it")
	}
}

func TestExportMarkdownEscapesBackticksInChecks(t *testing.T) {
	rep := sampleReport(1)
	rep.Questions[0].Checks[0].Got = "output:\n```yaml\nkey: value\n```\nand ````nested````"

	mdBytes, err := ExportMarkdown(rep)
	if err != nil {
		t.Fatalf("ExportMarkdown failed: %v", err)
	}
	md := string(mdBytes)
	if !strings.Contains(md, "`````text\n") || !strings.Contains(md, "\n`````\n") {
		t.Fatalf("expected 5-backtick fence around 4-backtick check output, got:\n%s", md)
	}
}

func TestExportPDFNoticeForNonLatinScripts(t *testing.T) {
	latin := sampleReport(1)
	latin.ScenarioTitle = "Café & Prüfung — résumé…"
	if ReportHasUnsupportedPDFText(latin) {
		t.Fatal("expected Latin-1 + smart punctuation report to be supported")
	}
	latinPDF, err := ExportPDF(latin)
	if err != nil {
		t.Fatalf("ExportPDF latin: %v", err)
	}
	if strings.Contains(extractPDFText(t, latinPDF), "outside the PDF") {
		t.Fatal("unexpected non-Latin notice in Western European PDF")
	}

	nonLatin := sampleReport(1)
	nonLatin.ScenarioTitle = "नमस्ते / வணக்கம் / Привет / こんにちは"
	if !ReportHasUnsupportedPDFText(nonLatin) {
		t.Fatal("expected non-Latin report to be flagged as having unsupported PDF chars")
	}
	nonLatinPDF, err := ExportPDF(nonLatin)
	if err != nil {
		t.Fatalf("ExportPDF non-Latin: %v", err)
	}
	if !strings.Contains(extractPDFText(t, nonLatinPDF), "outside the PDF") {
		t.Fatal("expected PDF with non-Latin text to include script limitation notice")
	}
}
