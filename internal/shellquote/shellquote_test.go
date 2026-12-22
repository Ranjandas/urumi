package shellquote

import (
	"os/exec"
	"runtime"
	"testing"
)

func TestQuote(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: "''"},
		{name: "plain", in: "hello", want: "'hello'"},
		{name: "spaces", in: "hello world", want: "'hello world'"},
		{name: "single quote", in: "it's", want: `'it'\''s'`},
		{name: "multiple single quotes", in: "'a''b'", want: `''\''a'\'''\''b'\'''`},
		{name: "shell metacharacters", in: `$(rm -rf /) "$HOME" ` + "`id`; echo a|b&c", want: `'$(rm -rf /) "$HOME" ` + "`id`; echo a|b&c'"},
		{name: "newline", in: "line1\nline2", want: "'line1\nline2'"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Quote(tc.in)
			if got != tc.want {
				t.Fatalf("Quote(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestQuoteShellRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh round-trip test requires Unix")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}

	inputs := []string{
		"",
		"simple",
		"with spaces and\ttabs",
		"it's a 'quoted' string",
		`$(echo nope) $HOME "$PATH" \n \\`,
		"multi\nline\nvalue",
	}
	for _, in := range inputs {
		out, err := exec.Command(sh, "-c", "printf %s "+Quote(in)).Output()
		if err != nil {
			t.Fatalf("sh failed for %q: %v", in, err)
		}
		if string(out) != in {
			t.Fatalf("round-trip mismatch for %q: got %q", in, string(out))
		}
	}
}
