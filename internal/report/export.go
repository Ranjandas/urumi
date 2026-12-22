package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"codeberg.org/go-pdf/fpdf"
	"github.com/Ranjandas/urumi/internal/grader"
)

// UnverifiedPracticeNotice clarifies in exports that local grading is unverified self-study.
const UnverifiedPracticeNotice = "Self-study practice result. Not verified."

// PDFScriptLimitationNotice warns when a PDF report contains characters outside the built-in Latin-1 font.
const PDFScriptLimitationNotice = "Some characters in this report are outside the PDF's Western European font and appear as '?'. Export Markdown or JSON for the full text."

// ExportJSON formats the canonical report.v1 Report as indented JSON.
func ExportJSON(rep *grader.Report) ([]byte, error) {
	if rep == nil {
		return nil, errors.New("report is nil")
	}
	return json.MarshalIndent(rep, "", "  ")
}

// ExportMarkdown formats the Report as a Markdown score report.
func ExportMarkdown(rep *grader.Report) ([]byte, error) {
	if rep == nil {
		return nil, errors.New("report is nil")
	}

	var b strings.Builder
	incomplete := rep.IsIncomplete()
	errCount := rep.EffectiveErrorCount()
	verdict := "DID NOT PASS"
	if incomplete {
		verdict = "INCOMPLETE"
	} else if rep.Passed {
		verdict = "PASSED"
	}

	fmt.Fprintf(&b, "# Urumi Score Report — %s\n\n", rep.ScenarioTitle)
	fmt.Fprintf(&b, "**Verdict:** %s (%.1f%% · %.1f / %.1f points · Pass threshold %.1f%%)\n\n",
		verdict, rep.Percentage, rep.Score, rep.MaxScore, rep.PassingScore)
	if incomplete {
		fmt.Fprintf(&b, "> **Incomplete grading:** %d check(s) could not run due to errors, so this score may be lower than your actual progress.\n\n", errCount)
	}

	b.WriteString("| Field | Value |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| Schema | `%s` |\n", rep.SchemaVersion)
	if rep.SessionID != "" {
		fmt.Fprintf(&b, "| Session ID | `%s` |\n", rep.SessionID)
	}
	fmt.Fprintf(&b, "| Pack | `%s` |\n", rep.PackID)
	fmt.Fprintf(&b, "| Scenario | `%s` |\n", rep.ScenarioID)
	if rep.ScenarioVersion != "" {
		fmt.Fprintf(&b, "| Scenario version | `%s` |\n", rep.ScenarioVersion)
	}
	if rep.Mode != "" {
		fmt.Fprintf(&b, "| Mode | `%s` |\n", rep.Mode)
	}
	if t := timeTakenLabel(rep); t != "" {
		fmt.Fprintf(&b, "| Time taken | %s |\n", t)
	}
	fmt.Fprintf(&b, "| Generated At | `%s` |\n\n", rep.GeneratedAt.UTC().Format("2006-01-02 15:04:05 UTC"))

	b.WriteString("## Where the points went\n\n")
	b.WriteString("| Domain | Earned | Max | Percentage |\n| --- | ---: | ---: | ---: |\n")
	for _, d := range rep.Domains {
		title := d.Title
		if title == "" {
			title = d.DomainID
		}
		fmt.Fprintf(&b, "| %s | %.1f | %.1f | %.1f%% |\n", title, d.Score, d.MaxScore, d.Percentage)
	}
	b.WriteString("\n## Question by question\n\n")

	for i, q := range rep.Questions {
		qStatus := "FAIL"
		switch q.EffectiveStatus() {
		case grader.CheckStatusPassed:
			qStatus = "PASS"
		case grader.CheckStatusError:
			qStatus = "ERROR"
		}
		fmt.Fprintf(&b, "### Q%d. %s [%s — %.1f / %.1f pts]\n\n", i+1, q.Title, qStatus, q.Score, q.MaxScore)
		fmt.Fprintf(&b, "- **Domain:** `%s` · **Type:** `%s` · **Time:** %s",
			q.Domain, q.Type, formatMMSS(q.TimeSpentSec))
		if q.SuggestedTimeSec > 0 {
			fmt.Fprintf(&b, " / %s suggested", formatMMSS(q.SuggestedTimeSec))
		}
		b.WriteString("\n")
		if q.Explanation != "" {
			fmt.Fprintf(&b, "- **Explanation:** %s\n", q.Explanation)
		}
		b.WriteString("\n")

		for _, chk := range q.Checks {
			cStatus := "FAIL"
			switch chk.EffectiveStatus() {
			case grader.CheckStatusPassed:
				cStatus = "PASS"
			case grader.CheckStatusError:
				cStatus = "ERROR"
			}
			label := chk.Description
			if label == "" {
				label = chk.CheckID
			}
			fmt.Fprintf(&b, "#### [%s] %s (%.1f / %.1f pts · %dms)\n\n", cStatus, label, chk.Score, chk.MaxScore, chk.DurationMs)
			var block strings.Builder
			if chk.Ran != "" {
				fmt.Fprintf(&block, "Ran:      %s\n", chk.Ran)
			}
			if chk.Expected != "" {
				fmt.Fprintf(&block, "Expected: %s\n", chk.Expected)
			}
			if chk.Got != "" {
				fmt.Fprintf(&block, "Got:      %s\n", chk.Got)
			}
			if chk.Error != "" {
				fmt.Fprintf(&block, "Error:    %s\n", chk.Error)
			}
			blockText := block.String()
			fence := markdownFence(blockText)
			fmt.Fprintf(&b, "%stext\n%s%s\n\n", fence, blockText, fence)
		}
	}

	b.WriteString("---\n\n*")
	b.WriteString(UnverifiedPracticeNotice)
	b.WriteString("*\n")

	return []byte(b.String()), nil
}

// pdfColor is a colour in the PDF report.
type pdfColor struct{ r, g, b int }

func (c pdfColor) fill(pdf *fpdf.Fpdf) { pdf.SetFillColor(c.r, c.g, c.b) }
func (c pdfColor) text(pdf *fpdf.Fpdf) { pdf.SetTextColor(c.r, c.g, c.b) }
func (c pdfColor) draw(pdf *fpdf.Fpdf) { pdf.SetDrawColor(c.r, c.g, c.b) }

// The PDF uses the light version of the default theme, Vilakku. The values match packages/tokens/tokens.css.
var (
	pdfGround   = pdfColor{0xF5, 0xF6, 0xF8}
	pdfWell     = pdfColor{0xE9, 0xEB, 0xF0}
	pdfInk      = pdfColor{0x16, 0x1B, 0x29}
	pdfInk2     = pdfColor{0x43, 0x4A, 0x5C}
	pdfInk3     = pdfColor{0x5F, 0x67, 0x7A}
	pdfPass     = pdfColor{0x1B, 0x6B, 0x40}
	pdfFail     = pdfColor{0xB3, 0x26, 0x1A}
	pdfFlag     = pdfColor{0x6F, 0x46, 0x00}
	pdfFlagTint = pdfColor{0xFB, 0xEB, 0xC8}
	pdfHero     = pdfColor{0x18, 0x22, 0x3F}
	pdfHeroInk  = pdfColor{0xE1, 0xE7, 0xF5}
	pdfBrass    = pdfColor{0xED, 0xAE, 0x2F}
	pdfWhite    = pdfColor{0xFF, 0xFF, 0xFF}
)

// ExportPDF renders the score report as an A4 PDF.
func ExportPDF(rep *grader.Report) ([]byte, error) {
	if rep == nil {
		return nil, errors.New("report is nil")
	}

	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(15, 15, 15)
	pdf.SetAutoPageBreak(true, 18)
	pdf.AliasNbPages("")

	pdf.SetFooterFunc(func() {
		pdf.SetY(-14)
		pdf.SetFont("Helvetica", "", 8)
		pdfInk3.text(pdf)
		footer := sanitizePDFText(fmt.Sprintf("Urumi Score Report · %s/%s · %s", rep.PackID, rep.ScenarioID, rep.SchemaVersion))
		pdf.CellFormat(145, 4.5, footer, "", 0, "L", false, 0, "")
		pdf.CellFormat(35, 4.5, fmt.Sprintf("Page %d / {nb}", pdf.PageNo()), "", 1, "R", false, 0, "")
		pdf.SetXY(15, -9.5)
		pdf.SetFont("Helvetica", "I", 7.5)
		pdfInk3.text(pdf)
		pdf.CellFormat(180, 4, sanitizePDFText(UnverifiedPracticeNotice), "", 0, "L", false, 0, "")
	})

	pdf.AddPage()
	incomplete := rep.IsIncomplete()
	errCount := rep.EffectiveErrorCount()

	// Verdict band in the theme's main colour
	heroX, heroY := 15.0, 14.0
	heroW, heroH := 180.0, 44.0
	pdfHero.fill(pdf)
	pdf.Rect(heroX, heroY, heroW, heroH, "F")
	pdfBrass.fill(pdf)
	pdf.Rect(heroX, heroY+heroH, heroW, 1, "F")

	// Verdict pill
	if incomplete {
		pdfFlag.fill(pdf)
		pdfWhite.text(pdf)
		pdf.Rect(heroX+6, heroY+5, 28, 6, "F")
		pdf.SetXY(heroX+6, heroY+5.5)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.CellFormat(28, 5, "INCOMPLETE", "", 0, "C", false, 0, "")
	} else if rep.Passed {
		pdfPass.fill(pdf)
		pdfWhite.text(pdf)
		pdf.Rect(heroX+6, heroY+5, 24, 6, "F")
		pdf.SetXY(heroX+6, heroY+5.5)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.CellFormat(24, 5, "PASSED", "", 0, "C", false, 0, "")
	} else {
		pdfFail.fill(pdf)
		pdfWhite.text(pdf)
		pdf.Rect(heroX+6, heroY+5, 30, 6, "F")
		pdf.SetXY(heroX+6, heroY+5.5)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.CellFormat(30, 5, "DID NOT PASS", "", 0, "C", false, 0, "")
	}

	pdfHeroInk.text(pdf)
	pdf.SetFont("Helvetica", "", 8)
	metaRight := sanitizePDFText(fmt.Sprintf("%s | %s mode | %s",
		rep.SchemaVersion, nonEmpty(rep.Mode, "strict"), rep.GeneratedAt.UTC().Format("2006-01-02 15:04 UTC")))
	pdf.SetXY(heroX+40, heroY+5.5)
	pdf.CellFormat(heroW-46, 5, metaRight, "", 0, "R", false, 0, "")

	pdfWhite.text(pdf)
	pdf.SetFont("Helvetica", "B", 16)
	pdf.SetXY(heroX+6, heroY+14)
	pdf.CellFormat(heroW-56, 8, sanitizePDFText(rep.ScenarioTitle), "", 0, "L", false, 0, "")

	pdf.SetFont("Helvetica", "B", 22)
	pdf.SetXY(heroX+heroW-48, heroY+14)
	pdf.CellFormat(42, 9, fmt.Sprintf("%.1f%%", rep.Percentage), "", 0, "R", false, 0, "")

	pdf.SetFont("Helvetica", "", 10)
	pdfHeroInk.text(pdf)
	pdf.SetXY(heroX+6, heroY+25)
	subLine := sanitizePDFText(fmt.Sprintf("Score: %.1f / %.1f pts  |  Pass threshold: %.1f%%  |  Questions: %d",
		rep.Score, rep.MaxScore, rep.PassingScore, len(rep.Questions)))
	pdf.CellFormat(heroW-12, 6, subLine, "", 0, "L", false, 0, "")

	if rep.SessionID != "" {
		pdf.SetFont("Courier", "", 8)
		pdf.SetXY(heroX+6, heroY+33)
		pdf.CellFormat(heroW-12, 5, sanitizePDFText("Session: "+rep.SessionID), "", 0, "L", false, 0, "")
	}

	pdf.SetY(heroY + heroH + 8)
	if incomplete {
		pdfFlagTint.fill(pdf)
		pdfFlag.draw(pdf)
		pdfFlag.text(pdf)
		pdf.SetFont("Helvetica", "B", 9)
		notice := fmt.Sprintf("Incomplete grading: %d check(s) errored and could not run. Score is marked incomplete.", errCount)
		pdf.CellFormat(180, 7, sanitizePDFText(notice), "1", 1, "L", true, 0, "")
		pdf.Ln(4)
	}
	if ReportHasUnsupportedPDFText(rep) {
		pdfFlagTint.fill(pdf)
		pdfFlag.draw(pdf)
		pdfFlag.text(pdf)
		pdf.SetFont("Helvetica", "", 8.5)
		pdf.MultiCell(180, 5, sanitizePDFText(PDFScriptLimitationNotice), "1", "L", true)
		pdf.Ln(4)
	}

	// Where the points went
	pdfInk.text(pdf)
	pdf.SetFont("Helvetica", "B", 13)
	pdf.CellFormat(180, 7, "Where the points went", "", 1, "L", false, 0, "")
	pdf.Ln(1)

	for _, d := range rep.Domains {
		if pdf.GetY() > 260 {
			pdf.AddPage()
		}
		title := d.Title
		if title == "" {
			title = d.DomainID
		}
		pct := d.Percentage
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}

		pdf.SetFont("Helvetica", "B", 10)
		pdfInk.text(pdf)
		pdf.CellFormat(115, 5.5, sanitizePDFText(title), "", 0, "L", false, 0, "")

		pdf.SetFont("Courier", "", 9)
		pdfInk2.text(pdf)
		pdf.CellFormat(65, 5.5, fmt.Sprintf("%.1f / %.1f pts (%.1f%%)", d.Score, d.MaxScore, pct), "", 1, "R", false, 0, "")

		barX, barY := 15.0, pdf.GetY()+0.5
		barW, barH := 180.0, 2.8
		pdfWell.fill(pdf)
		pdf.Rect(barX, barY, barW, barH, "F")
		fillW := (pct / 100.0) * barW
		if fillW > 0 {
			if pct >= rep.PassingScore {
				pdfPass.fill(pdf)
			} else {
				pdfFail.fill(pdf)
			}
			pdf.Rect(barX, barY, fillW, barH, "F")
		}
		pdf.SetY(barY + barH + 3.5)
	}

	pdf.Ln(4)
	if pdf.GetY() > 250 {
		pdf.AddPage()
	}

	// Question by question
	pdfInk.text(pdf)
	pdf.SetFont("Helvetica", "B", 13)
	pdf.CellFormat(180, 7, "Question by question", "", 1, "L", false, 0, "")
	pdf.Ln(2)

	for idx, q := range rep.Questions {
		if pdf.GetY() > 245 {
			pdf.AddPage()
		}

		qY := pdf.GetY()
		pdfGround.fill(pdf)
		pdf.Rect(15, qY, 180, 8, "F")

		qBadge := "FAIL"
		switch q.EffectiveStatus() {
		case grader.CheckStatusPassed:
			pdfPass.text(pdf)
			qBadge = "PASS"
		case grader.CheckStatusError:
			pdfFlag.text(pdf)
			qBadge = "ERROR"
		default:
			pdfFail.text(pdf)
		}
		pdf.SetFont("Helvetica", "B", 9)
		pdf.SetXY(17, qY+1.5)
		pdf.CellFormat(16, 5, qBadge, "", 0, "L", false, 0, "")

		pdfInk.text(pdf)
		pdf.CellFormat(108, 5, sanitizePDFText(fmt.Sprintf("Q%d. %s", idx+1, q.Title)), "", 0, "L", false, 0, "")

		pdf.SetFont("Courier", "", 8.5)
		pdfInk2.text(pdf)
		rightMeta := fmt.Sprintf("%.1f/%.1f | %s", q.Score, q.MaxScore, formatMMSS(q.TimeSpentSec))
		if q.SuggestedTimeSec > 0 {
			rightMeta += "/" + formatMMSS(q.SuggestedTimeSec)
		}
		pdf.CellFormat(52, 5, rightMeta, "", 1, "R", false, 0, "")
		pdf.SetY(qY + 9.5)

		if q.Explanation != "" {
			pdfInk2.text(pdf)
			writeInlineMarkdown(pdf, 4.2, 8.5, "I", "Note: "+q.Explanation)
			pdf.Ln(5.2)
		}

		for _, chk := range q.Checks {
			if pdf.GetY() > 255 {
				pdf.AddPage()
			}
			label := chk.Description
			if label == "" {
				label = chk.CheckID
			}
			// Score on the right, then the label, which wraps before it reaches the score.
			rowY := pdf.GetY()
			pdf.SetXY(155, rowY)
			pdfInk3.text(pdf)
			pdf.SetFont("Courier", "", 8)
			pdf.CellFormat(40, 4.5, fmt.Sprintf("%.1f/%.1f (%dms)", chk.Score, chk.MaxScore, chk.DurationMs), "", 0, "R", false, 0, "")
			cTag := "[FAIL]"
			switch chk.EffectiveStatus() {
			case grader.CheckStatusPassed:
				cTag = "[PASS]"
				pdfPass.text(pdf)
			case grader.CheckStatusError:
				cTag = "[ERROR]"
				pdfFlag.text(pdf)
			default:
				pdfFail.text(pdf)
			}
			pdf.SetXY(15, rowY)
			pdf.SetRightMargin(55)
			writeInlineMarkdown(pdf, 4.5, 8.5, "B", cTag+" "+label)
			pdf.SetRightMargin(15)
			pdf.Ln(4.5)

			var diag []string
			if chk.Ran != "" {
				diag = append(diag, "Ran:      "+chk.Ran)
			}
			if chk.Expected != "" {
				diag = append(diag, "Expected: "+chk.Expected)
			}
			if chk.Got != "" {
				diag = append(diag, "Got:      "+chk.Got)
			}
			if chk.Error != "" {
				diag = append(diag, "Error:    "+chk.Error)
			}
			if len(diag) > 0 {
				pdfInk2.text(pdf)
				pdf.SetFont("Courier", "", 7.5)
				pdf.SetX(18)
				pdf.MultiCell(177, 3.8, sanitizePDFText(strings.Join(diag, "\n")), "", "L", false)
			}
			pdf.Ln(1)
		}
		pdf.Ln(2)
	}

	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, fmt.Errorf("render pdf: %w", err)
	}
	return out.Bytes(), nil
}

func formatMMSS(sec int) string {
	if sec < 0 {
		sec = 0
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

func nonEmpty(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}

var pdfPunctReplacer = strings.NewReplacer(
	"—", "-",
	"–", "-",
	"•", "*",
	"·", "|",
	"→", "->",
	"←", "<-",
	"‘", "'",
	"’", "'",
	"“", `"`,
	"”", `"`,
	"…", "...",
)

// markdownFence returns a backtick fence longer than any consecutive run of backticks in content.
func markdownFence(content string) string {
	maxRun, cur := 0, 0
	for i := 0; i < len(content); i++ {
		if content[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	if maxRun < 3 {
		return "```"
	}
	return strings.Repeat("`", maxRun+1)
}

func isPDFSupportedRune(r rune) bool {
	return r == '\n' || r == '\t' || (r >= 0x20 && r <= 0xFF)
}

func hasUnsupportedPDFChars(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range pdfPunctReplacer.Replace(s) {
		if !isPDFSupportedRune(r) {
			return true
		}
	}
	return false
}

// ReportHasUnsupportedPDFText reports whether any rendered text in rep contains characters outside
// the PDF's built-in Western European font.
func ReportHasUnsupportedPDFText(rep *grader.Report) bool {
	if rep == nil {
		return false
	}
	for _, s := range []string{rep.PackID, rep.ScenarioID, rep.ScenarioTitle, rep.SessionID, rep.Mode} {
		if hasUnsupportedPDFChars(s) {
			return true
		}
	}
	for _, d := range rep.Domains {
		title := d.Title
		if title == "" {
			title = d.DomainID
		}
		if hasUnsupportedPDFChars(title) {
			return true
		}
	}
	for _, q := range rep.Questions {
		if hasUnsupportedPDFChars(q.Title) || hasUnsupportedPDFChars(q.Explanation) {
			return true
		}
		for _, chk := range q.Checks {
			label := chk.Description
			if label == "" {
				label = chk.CheckID
			}
			for _, s := range []string{label, chk.Ran, chk.Expected, chk.Got, chk.Error} {
				if hasUnsupportedPDFChars(s) {
					return true
				}
			}
		}
	}
	return false
}

// sanitizePDFText maps common Unicode punctuation into Latin-1/ASCII equivalents compatible with built-in PDF fonts.
func sanitizePDFText(s string) string {
	s = pdfPunctReplacer.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isPDFSupportedRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

// timeTakenLabel describes the time spent against the time limit, such as "34:12 of 30:00 (4:12 over)".
func timeTakenLabel(rep *grader.Report) string {
	if rep.DurationSec <= 0 || rep.TimeTakenSec <= 0 {
		return ""
	}
	label := fmt.Sprintf("%s of %s", formatMMSS(rep.TimeTakenSec), formatMMSS(rep.DurationSec))
	if over := rep.TimeTakenSec - rep.DurationSec; over > 0 {
		label += fmt.Sprintf(" (%s over)", formatMMSS(over))
	}
	return label
}
