package terminal

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/driver"
)

func openShell(t *testing.T, ctx context.Context) driver.PTYSession {
	t.Helper()
	shell := HostShell([]string{"/bin/sh"})
	s, err := Start(ctx, exec.Command(shell[0], shell[1:]...), 30, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// startShell runs sh in a terminal and collects what it prints until it ends.
func startShell(t *testing.T, ctx context.Context) (driver.PTYSession, <-chan string) {
	t.Helper()
	s := openShell(t, ctx)
	return s, collect(s)
}

func collect(s io.Reader) <-chan string {
	out := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(s)
		out <- string(b)
	}()
	return out
}

func waitOutput(t *testing.T, out <-chan string) string {
	t.Helper()
	select {
	case got := <-out:
		return got
	case <-time.After(20 * time.Second):
		t.Fatal("the terminal's output did not end")
		return ""
	}
}

// readUntil reads from s until the output has want. Shells can take seconds to start.
func readUntil(t *testing.T, s io.Reader, want string) string {
	t.Helper()
	found := make(chan string, 1)
	go func() {
		var got strings.Builder
		buf := make([]byte, 4096)
		for !strings.Contains(got.String(), want) {
			n, err := s.Read(buf)
			got.Write(buf[:n])
			if err != nil {
				break
			}
		}
		found <- got.String()
	}()
	select {
	case got := <-found:
		return got
	case <-time.After(30 * time.Second):
		t.Fatalf("output has no %q", want)
		return ""
	}
}

func TestTerminalRunsResizesAndEnds(t *testing.T) {
	s := openShell(t, context.Background())
	send := func(line string) {
		t.Helper()
		if _, err := s.Write([]byte(line + "\r")); err != nil {
			t.Fatal(err)
		}
	}
	send(`echo "sum=$((40+2))"; echo "before=$(stty size)"`)
	got := readUntil(t, s, "before=30 100")
	// While it draws a prompt, an old readline can set the size back to the one it read before.
	time.Sleep(time.Second)
	if err := s.Resize(41, 121); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	send("")
	time.Sleep(300 * time.Millisecond)
	send(`  echo "after=$(stty size)"; exit 3`)

	got += readUntil(t, s, "after=41 121")
	out := collect(s)
	got += waitOutput(t, out)
	for _, want := range []string{"sum=42", "before=30 100", "after=41 121"} {
		if !strings.Contains(got, want) {
			t.Errorf("output has no %q:\n%q", want, got)
		}
	}
	if err := s.Wait(); err == nil || err.Error() != "exit status 3" {
		t.Errorf("Wait() = %v, want exit status 3", err)
	}
}

func TestTerminalStops(t *testing.T) {
	t.Run("close", func(t *testing.T) {
		s, out := startShell(t, context.Background())
		_ = s.Close()
		waitOutput(t, out)
		_ = s.Wait()
	})
	t.Run("context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		s, out := startShell(t, ctx)
		cancel()
		waitOutput(t, out)
		_ = s.Wait()
	})
}

func TestStartMissingProgram(t *testing.T) {
	if _, err := Start(context.Background(), exec.Command("urumi-no-such-program"), 0, 0); err == nil {
		t.Fatal("expected an error")
	}
}
