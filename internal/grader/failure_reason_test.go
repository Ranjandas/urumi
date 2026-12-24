package grader

import (
	"context"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestCommandFailureReason(t *testing.T) {
	scrubber := NewScrubber()
	scrubber.Add("super-secret-value")

	t.Run("prefers stderr and keeps tail of noisy stdout", func(t *testing.T) {
		noisy := strings.Repeat("line\n", 150) + "STDOUT-END"
		data := map[string]any{
			"raw_stdout": noisy,
			"stderr":     "REAL-REASON\n",
		}
		got := commandFailureReason(data, "exit_code=1", scrubber)
		if !strings.HasPrefix(got, "REAL-REASON") {
			t.Fatalf("expected stderr first, got %q", got)
		}
		if !strings.Contains(got, "STDOUT-END") {
			t.Fatalf("expected tail of stdout to be kept, got %q", got)
		}
	})

	t.Run("strips ANSI codes before scrubbing secrets", func(t *testing.T) {
		data := map[string]any{
			"raw_stdout": "\x1b[31mfail: super-\x1b[0msecret-value\x1b[0m\n",
			"stderr":     "",
		}
		got := commandFailureReason(data, "exit_code=1", scrubber)
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("expected ANSI codes to be stripped, got %q", got)
		}
		if strings.Contains(got, "secret-value") || !strings.Contains(got, RedactedPlaceholder) {
			t.Fatalf("expected secret split by ANSI code to be redacted, got %q", got)
		}
	})

	t.Run("omits stdout only when parsed succeeded", func(t *testing.T) {
		parsed := map[string]any{
			"raw_stdout": `{"resources":[]}`,
			"parsed":     map[string]any{"resources": []any{}},
			"stderr":     "",
		}
		if got := commandFailureReason(parsed, "false", scrubber); got != "" {
			t.Fatalf("expected empty reason when parsed succeeded without stderr, got %q", got)
		}

		unparsed := map[string]any{
			"raw_stdout": "fail: not found\n",
			"parsed":     nil,
			"stderr":     "",
		}
		if got := commandFailureReason(unparsed, "exit_code=1", scrubber); got != "fail: not found" {
			t.Fatalf("expected stdout when parse failed, got %q", got)
		}
	})

	t.Run("omits stream already shown by assertion", func(t *testing.T) {
		data := map[string]any{
			"raw_stdout": "29\n",
			"stderr":     "err detail\n",
		}
		got := commandFailureReason(data, "stdout=29", scrubber)
		if strings.Contains(got, "29") {
			t.Fatalf("expected stdout already in assertion result to be omitted, got %q", got)
		}
		if got != "err detail" {
			t.Fatalf("expected stderr to remain, got %q", got)
		}
	})
}

func TestRunCheckIncludesCommandFailureReason(t *testing.T) {
	scrubber := NewScrubber()
	chk := schema.CheckSpec{
		ID:     "noisy-fail",
		Probe:  "command",
		Cmd:    "seq 1 300; echo REAL-REASON >&2; exit 1",
		Assert: map[string]any{"exit_code": 0},
	}
	res := runCheck(context.Background(), "", "", 0, chk, engine.RuntimeContext{}, nil, nil, false, nil, nil, scrubber)
	if res.Passed {
		t.Fatalf("expected check to fail")
	}
	if !strings.Contains(res.Got, "exit_code=1") {
		t.Fatalf("expected exit_code=1 in Got, got %q", res.Got)
	}
	if !strings.Contains(res.Got, "REAL-REASON") {
		t.Fatalf("expected stderr reason REAL-REASON in Got, got %q", res.Got)
	}

	dupChk := schema.CheckSpec{
		ID:     "stdout-dup",
		Probe:  "command",
		Cmd:    "echo 29",
		Assert: map[string]any{"stdout": map[string]any{"eq": "31"}},
	}
	dupRes := runCheck(context.Background(), "", "", 0, dupChk, engine.RuntimeContext{}, nil, nil, false, nil, nil, scrubber)
	if dupRes.Passed {
		t.Fatalf("expected check to fail")
	}
	if !strings.Contains(dupRes.Got, "stdout=29") {
		t.Fatalf("expected assertion Got to contain stdout=29, got %q", dupRes.Got)
	}
	if strings.Contains(dupRes.Got, " — ") {
		t.Fatalf("expected stdout not to be duplicated in Got, got %q", dupRes.Got)
	}

	bothChk := schema.CheckSpec{
		ID:     "exit-and-stdout",
		Probe:  "command",
		Cmd:    "echo 'fail: no tag'; exit 1",
		Assert: map[string]any{"exit_code": 0, "stdout": map[string]any{"contains": "ok"}},
	}
	bothRes := runCheck(context.Background(), "", "", 0, bothChk, engine.RuntimeContext{}, nil, nil, false, nil, nil, scrubber)
	if bothRes.Passed {
		t.Fatalf("expected check to fail")
	}
	if !strings.Contains(bothRes.Got, "exit_code=1") || !strings.Contains(bothRes.Got, "fail: no tag") {
		t.Fatalf("expected exit_code=1 and failure reason in Got when exit_code fails before stdout, got %q", bothRes.Got)
	}
}
