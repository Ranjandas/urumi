package grader

import (
	"strings"
	"testing"
)

func TestCommandFailureReason(t *testing.T) {
	scrubber := NewScrubber()
	scrubber.Add("super-secret-value")

	t.Run("includes trimmed stdout and stderr when parse is empty", func(t *testing.T) {
		data := map[string]any{
			"raw_stdout": "  s3.txt doesn't have two bucket names\n",
			"stderr":     "token=super-secret-value\n",
		}
		got := commandFailureReason(data, "", scrubber)
		if !strings.Contains(got, "s3.txt doesn't have two bucket names") {
			t.Fatalf("expected stdout reason, got %q", got)
		}
		if strings.Contains(got, "super-secret-value") || !strings.Contains(got, RedactedPlaceholder) {
			t.Fatalf("expected secret to be redacted, got %q", got)
		}
	})

	t.Run("omits stdout when parse format is set", func(t *testing.T) {
		data := map[string]any{
			"raw_stdout": `{"resources":[]}`,
			"stderr":     "",
		}
		if got := commandFailureReason(data, "json", scrubber); got != "" {
			t.Fatalf("expected empty reason for json-parsed stdout without stderr, got %q", got)
		}
	})

	t.Run("includes stderr even when parse format is set", func(t *testing.T) {
		data := map[string]any{
			"raw_stdout": `{"resources":[]}`,
			"stderr":     "boom on line 3\n",
		}
		if got := commandFailureReason(data, "json", scrubber); got != "boom on line 3" {
			t.Fatalf("expected stderr reason, got %q", got)
		}
	})
}
