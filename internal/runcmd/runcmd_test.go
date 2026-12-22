package runcmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func sh(t *testing.T, ctx context.Context, script string) *exec.Cmd {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh")
	}
	return exec.CommandContext(ctx, "sh", "-c", script)
}

func TestRunStopsBackgroundChildrenOnTimeout(t *testing.T) {
	for name, prefix := range map[string]string{"polite": "", "ignores the request to stop": "trap '' TERM; "} {
		t.Run(name, func(t *testing.T) {
			mark := filepath.ToSlash(filepath.Join(t.TempDir(), "alive"))
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second) // sh can start slowly on Windows
			defer cancel()
			start := time.Now()
			res, err := Run(ctx, sh(t, ctx, prefix+"(sleep 6; touch '"+mark+"') & echo started; sleep 12"), Options{Grace: time.Second})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("err = %v, want the deadline", err)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %s", took)
			}
			if strings.TrimSpace(res.Stdout) != "started" {
				t.Errorf("stdout = %q", res.Stdout)
			}
			time.Sleep(time.Until(start.Add(8 * time.Second)))
			if _, err := os.Stat(mark); err == nil {
				t.Error("a background child outlived the timeout")
			}
		})
	}
}

func TestRunLeavesBackgroundChildrenAfterNormalEnd(t *testing.T) {
	mark := filepath.ToSlash(filepath.Join(t.TempDir(), "alive"))
	start := time.Now()
	res, err := Run(t.Context(), sh(t, t.Context(), "(sleep 3; touch '"+mark+"') & echo ok"), Options{Grace: 500 * time.Millisecond})
	if err != nil || strings.TrimSpace(res.Stdout) != "ok" {
		t.Fatalf("got %q, %v", res.Stdout, err)
	}
	if took := time.Since(start); took > 2500*time.Millisecond {
		t.Errorf("waited %s for a background child", took)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(mark); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background child was stopped")
		}
	}
}

func TestRunLimitsOutput(t *testing.T) {
	res, err := Run(t.Context(), sh(t, t.Context(), "printf 1234567890; printf err >&2; exit 3"), Options{MaxOutput: 4})
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("err = %v, want exit code 3", err)
	}
	if !strings.HasPrefix(res.Stdout, "1234\n[output cut after 4 bytes]") || res.Stderr != "err" {
		t.Errorf("result = %+v", res)
	}
}

func TestRunStreamsLines(t *testing.T) {
	var mu sync.Mutex
	var got []string
	first := make(chan time.Time, 1)
	start := time.Now()
	res, err := Run(t.Context(), sh(t, t.Context(), `echo one; sleep 1; printf 'a\rb\n\nlast' >&2`), Options{
		Combined: true,
		OnLine: func(line string) {
			mu.Lock()
			defer mu.Unlock()
			if got = append(got, line); len(got) == 1 {
				first <- time.Now()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"one", "a", "b", "last"}; !reflect.DeepEqual(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if at := (<-first).Sub(start); at > 900*time.Millisecond {
		t.Errorf("the first line arrived after %s", at)
	}
	if res.Stdout != "one\na\rb\n\nlast" {
		t.Errorf("output = %q", res.Stdout)
	}
}

func TestRunReportsMissingProgram(t *testing.T) {
	if _, err := Run(t.Context(), exec.CommandContext(t.Context(), "urumi-no-such-program"), Options{}); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}
