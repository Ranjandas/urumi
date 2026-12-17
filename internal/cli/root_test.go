package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestRootHelp(t *testing.T) {
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--help"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected --help to exit cleanly, got: %v", err)
	}
	if !strings.Contains(strings.ToLower(out.String()), "urumi") {
		t.Fatalf("expected help output to mention urumi, got:\n%s", out.String())
	}
}
