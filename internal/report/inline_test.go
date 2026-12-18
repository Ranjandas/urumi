package report

import (
	"reflect"
	"testing"
)

func TestParseInlineMarkdown(t *testing.T) {
	plain := func(s string) inlineSpan { return inlineSpan{text: s} }
	code := func(s string) inlineSpan { return inlineSpan{text: s, code: true} }
	for in, want := range map[string][]inlineSpan{
		"Create `a*b*.txt` now":        {plain("Create "), code("a*b*.txt"), plain(" now")},
		"``a`b``":                      {code("a`b")},
		"**use `x`**":                  {{text: "use ", bold: true}, {text: "x", bold: true, code: true}},
		"*one* and _two_":              {{text: "one", italic: true}, plain(" and "), {text: "two", italic: true}},
		"[docs](https://example.com)!": {plain("docs"), plain("!")},
		"snake_case_name, 2 * 3 * 4":   {plain("snake_case_name, 2 * 3 * 4")},
		"`urumi.yaml`, `solutions/`":   {code("urumi.yaml"), plain(", "), code("solutions/")},
		"unclosed `tick and **star":    {plain("unclosed `tick and **star")},
	} {
		if got := parseInlineMarkdown(in); !reflect.DeepEqual(got, want) {
			t.Errorf("parseInlineMarkdown(%q) = %+v, want %+v", in, got, want)
		}
	}
}
