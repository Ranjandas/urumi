package report

import (
	"regexp"
	"strings"

	"codeberg.org/go-pdf/fpdf"
)

// Alternatives: “code“, `code`, **bold**, __bold__, *italic*, _italic_, [label](url).
var inlineMarkdown = regexp.MustCompile(
	"``(.+?)``|`([^`]+)`" +
		`|\*\*(\S|\S.*?\S)\*\*|\b__(\S|\S.*?\S)__\b` +
		`|\*([^\s*]|[^\s*][^*]*[^\s*])\*|\b_([^\s_]|[^\s_][^_]*[^\s_])_\b` +
		`|\[([^\]]+)\]\([^)\s]+\)`)

type inlineSpan struct {
	text         string
	code         bool
	bold, italic bool
}

// parseInlineMarkdown splits a one-line field into styled spans, dropping the Markdown delimiters.
// Links keep only their label.
func parseInlineMarkdown(s string) []inlineSpan {
	var out []inlineSpan
	var walk func(s string, style inlineSpan)
	add := func(text string, style inlineSpan) {
		if text != "" {
			style.text = text
			out = append(out, style)
		}
	}
	walk = func(s string, style inlineSpan) {
		for s != "" {
			m := inlineMarkdown.FindStringSubmatchIndex(s)
			if m == nil {
				add(s, style)
				return
			}
			add(s[:m[0]], style)
			group := 1
			for m[2*group] < 0 {
				group++
			}
			inner, next := s[m[2*group]:m[2*group+1]], style
			switch group {
			case 1, 2:
				next.code = true
				add(inner, next)
			case 3, 4:
				next.bold = true
				walk(inner, next)
			case 5, 6:
				next.italic = true
				walk(inner, next)
			default:
				walk(inner, next)
			}
			s = s[m[1]:]
		}
	}
	walk(s, inlineSpan{})
	return out
}

// writeInlineMarkdown writes flowing text at the current position, with code spans in Courier.
// baseStyle is the fpdf style ("B", "I" or "") of text without markup.
func writeInlineMarkdown(pdf *fpdf.Fpdf, lineHeight, size float64, baseStyle, text string) {
	for _, span := range parseInlineMarkdown(text) {
		family, style := "Helvetica", baseStyle
		if span.code {
			family = "Courier"
		}
		if span.bold && !strings.Contains(style, "B") {
			style += "B"
		}
		if span.italic && !strings.Contains(style, "I") {
			style += "I"
		}
		pdf.SetFont(family, style, size)
		pdf.Write(lineHeight, sanitizePDFText(span.text))
	}
}
