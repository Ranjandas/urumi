// Package runcmd runs helper commands so that a timeout also stops everything they started.
package runcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultGrace     = 2 * time.Second
	defaultMaxOutput = 32 << 20
)

// Options adjusts Run. The zero value suits short commands.
type Options struct {
	// Grace is how long a cancelled command may take to stop by itself. Default 2s.
	Grace time.Duration
	// Interrupt asks a cancelled command to stop with SIGINT instead of SIGTERM.
	Interrupt bool
	// MaxOutput limits how many bytes of each stream are kept. Default 32 MiB.
	MaxOutput int
	// Combined writes stderr into Result.Stdout, in order.
	Combined bool
	// OnLine receives each line of output, from both streams, as it arrives.
	OnLine func(string)
	// OnStderrLine is like OnLine for stderr only. Set one of the two.
	OnStderrLine func(string)
}

// Result holds what a command wrote.
type Result struct {
	Stdout string
	Stderr string
}

// Run runs cmd, which must come from exec.CommandContext with the same ctx, in a process group of
// its own. When ctx ends, the whole group is asked to stop, and killed after opts.Grace; Run then
// returns ctx.Err(). Processes that a command leaves behind after ending normally are not touched,
// because lab scripts start servers that way.
func Run(ctx context.Context, cmd *exec.Cmd, opts Options) (Result, error) {
	if opts.Grace <= 0 {
		opts.Grace = defaultGrace
	}
	if opts.MaxOutput <= 0 {
		opts.MaxOutput = defaultMaxOutput
	}

	stdout, stderr := &cappedBuffer{limit: opts.MaxOutput}, &cappedBuffer{limit: opts.MaxOutput}
	var lines []*lineWriter
	var mu sync.Mutex
	tee := func(buf *cappedBuffer, onLine func(string)) io.Writer {
		if onLine == nil {
			return buf
		}
		lw := &lineWriter{mu: &mu, emit: onLine}
		lines = append(lines, lw)
		return io.MultiWriter(buf, lw)
	}
	cmd.Stdout = tee(stdout, opts.OnLine)
	if opts.Combined {
		cmd.Stderr = cmd.Stdout
	} else {
		onErrLine := opts.OnStderrLine
		if onErrLine == nil {
			onErrLine = opts.OnLine
		}
		cmd.Stderr = tee(stderr, onErrLine)
	}

	grp := group{cmd: cmd}
	var killTimer *time.Timer
	cancelled := false
	// Wait stops reading output this long after the command ends or is cancelled, so a background
	// process that still holds the pipe cannot block it.
	cmd.WaitDelay = opts.Grace + 500*time.Millisecond
	cmd.Cancel = func() error {
		cancelled = true
		killTimer = time.AfterFunc(opts.Grace, grp.kill)
		if err := grp.askToStop(opts.Interrupt); err != nil {
			grp.kill()
		}
		return nil
	}

	started := time.Now()
	err := grp.start()
	if err == nil {
		err = cmd.Wait()
		if cancelled {
			killTimer.Stop()
			grp.kill()
			err = ctx.Err()
		}
		grp.release()
	}
	// The command itself ended well; only something it left running kept the pipe open.
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	for _, lw := range lines {
		lw.flush()
	}
	// Not the arguments, which can hold a secret.
	slog.Debug("command", "program", filepath.Base(cmd.Path), "took", time.Since(started).Round(time.Millisecond), "error", err)
	return Result{Stdout: stdout.String(), Stderr: stderr.String()}, err
}

// cappedBuffer keeps the first limit bytes written to it.
type cappedBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	limit   int
	dropped bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.limit - b.buf.Len(); len(p) > room {
		b.buf.Write(p[:room])
		b.dropped = true
	} else {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dropped {
		return b.buf.String() + fmt.Sprintf("\n[output cut after %d bytes]\n", b.limit)
	}
	return b.buf.String()
}

const maxLine = 16 << 10

// lineWriter calls emit for each line. A carriage return also ends a line, as in progress output.
type lineWriter struct {
	mu   *sync.Mutex
	emit func(string)
	rest []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rest = append(w.rest, p...)
	for {
		i := bytes.IndexAny(w.rest, "\r\n")
		if i < 0 && len(w.rest) > maxLine {
			i = maxLine
		}
		if i < 0 {
			return len(p), nil
		}
		w.send(w.rest[:i])
		if c := w.rest[i]; c == '\r' || c == '\n' {
			i++
		}
		w.rest = w.rest[i:]
	}
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.send(w.rest)
	w.rest = nil
}

func (w *lineWriter) send(line []byte) {
	if text := strings.TrimRight(string(line), " \t"); text != "" {
		w.emit(text)
	}
}

// Tail returns the last part of command output, for use in an error message.
func Tail(out string) string {
	const limit = 4 << 10
	out = strings.TrimSpace(out)
	if len(out) <= limit {
		return out
	}
	out = out[len(out)-limit:]
	if i := strings.IndexByte(out, '\n'); i >= 0 {
		out = out[i+1:]
	}
	return "… " + strings.ToValidUTF8(out, "")
}
