// Package applog writes Urumi's log: files on this computer that only the person can read. They exist so that
// someone with a problem has something to look at, and to attach to a bug report, so secrets, answers and notes
// must stay out of them. Don't log values that a person typed or that a lab printed, except in an error message.
package applog

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// Each run of Urumi has its own file, plus one older part when it gets too large.
	maxFileSize = 2 << 20
	maxFiles    = 10
	maxValue    = 4 << 10
	maxStack    = 16 << 10

	stackKey = "stack"
	hidden   = "[REDACTED]"
)

// Log is an open log file.
type Log struct {
	file     *file
	previous *slog.Logger
}

// Open starts a log file in dir and sends slog's and log's messages to it. With debug, it logs more, and also
// writes everything to console.
func Open(dir string, debugOn bool, console io.Writer) (*Log, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("urumi-%s-%d", time.Now().Format("20060102-150405"), os.Getpid())
	f := &file{path: filepath.Join(dir, name+".log"), older: filepath.Join(dir, name+".old.log")}
	if err := f.open(); err != nil {
		return nil, err
	}
	prune(dir)

	level, out := slog.LevelInfo, io.Writer(f)
	if debugOn {
		level, out = slog.LevelDebug, io.MultiWriter(f, console)
	}
	l := &Log{file: f, previous: slog.Default()}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level, ReplaceAttr: clean})))
	return l, nil
}

// Path is the file that the log is written to.
func (l *Log) Path() string { return l.file.path }

// Close ends the log. Later messages go where they went before Open.
func (l *Log) Close() error {
	slog.SetDefault(l.previous)
	return l.file.close()
}

// file is a log file that starts again when it is full, and keeps the part before.
type file struct {
	path, older string

	mu   sync.Mutex
	f    *os.File
	size int
}

func (w *file) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w.f, w.size = f, 0
	// A crash that nothing recovers from ends up here too, as well as in the terminal.
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	return nil
}

func (w *file) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.size > 0 && w.size+len(p) > maxFileSize {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		_ = w.f.Close()
		w.f = nil
		_ = os.Rename(w.path, w.older)
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += n
	return n, err
}

func (w *file) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	err := w.f.Close()
	w.f = nil
	return err
}

// prune removes the oldest log files. The names sort by time.
func prune(dir string) {
	files, err := filepath.Glob(filepath.Join(dir, "urumi-*.log"))
	if err != nil {
		return
	}
	slices.Sort(files)
	for len(files) > maxFiles {
		_ = os.Remove(files[0])
		files = files[1:]
	}
}

var secrets struct {
	sync.RWMutex
	values []string // longest first
}

// Hide keeps a value out of the log from now on. Very short values are ignored: hiding a value such as 1
// everywhere makes the log unreadable.
func Hide(value string) {
	for _, v := range []string{value, strings.TrimSpace(value)} {
		if len(v) < 4 {
			continue
		}
		secrets.Lock()
		if !slices.Contains(secrets.values, v) {
			i, _ := slices.BinarySearchFunc(secrets.values, v, func(have, v string) int { return len(v) - len(have) })
			secrets.values = slices.Insert(secrets.values, i, v)
		}
		secrets.Unlock()
	}
}

// HideAny is Hide for a value that a lab reports, with the text of everything in it.
func HideAny(value any) {
	switch v := value.(type) {
	case nil, bool:
	case string:
		Hide(v)
	case map[string]any:
		for _, item := range v {
			HideAny(item)
		}
	case []any:
		for _, item := range v {
			HideAny(item)
		}
	default:
		Hide(fmt.Sprint(v))
	}
}

// login matches a user name and password in a web address.
var login = regexp.MustCompile(`://[^/\s"'<>]*@`)

// urlQuery matches the query part of a web address, which may carry tokens or secrets.
var urlQuery = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s"'<>?#]+)\?[^\s"'<>#]+`)

func redact(s string) string {
	secrets.RLock()
	for _, v := range secrets.values {
		s = strings.ReplaceAll(s, v, hidden)
	}
	secrets.RUnlock()
	s = login.ReplaceAllString(s, "://"+hidden+"@")
	return urlQuery.ReplaceAllString(s, "$1?"+hidden)
}

// clean takes secrets out of every value, and shortens long ones, such as the output of a failed command.
func clean(_ []string, a slog.Attr) slog.Attr {
	var s string
	switch a.Value.Kind() {
	case slog.KindString:
		s = a.Value.String()
	case slog.KindAny:
		if _, ok := a.Value.Any().(*slog.Source); ok {
			return a
		}
		if err, ok := a.Value.Any().(error); ok {
			s = err.Error()
		} else {
			s = fmt.Sprint(a.Value.Any())
		}
	default:
		return a
	}
	s = redact(s)
	limit := maxValue
	if a.Key == stackKey {
		limit = maxStack
	}
	if len(s) > limit {
		// The end of a command's output usually says what went wrong, and the start what Urumi was doing.
		head, tail := s[:limit/4], s[len(s)-limit*3/4:]
		s = strings.ToValidUTF8(head, "") + " [...] " + strings.ToValidUTF8(tail, "")
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "?")
	}
	return slog.String(a.Key, s)
}

// Panic logs a value from recover, with where it came from, and returns it as an error.
func Panic(doing string, crash any, args ...any) error {
	err := fmt.Errorf("Urumi crashed: %v", crash)
	slog.Error("crash", append([]any{"doing", doing, "error", err, stackKey, string(debug.Stack())}, args...)...)
	return err
}

// Recover is for defer in background work, where a crash would otherwise stop Urumi and every lab.
func Recover(doing string, args ...any) {
	if crash := recover(); crash != nil {
		_ = Panic(doing, crash, args...)
	}
}

// Failed logs an error that nothing else reports. It does nothing without an error.
func Failed(doing string, err error, args ...any) {
	if err == nil || errors.Is(err, os.ErrProcessDone) {
		return
	}
	slog.Error("failed", append([]any{"doing", doing, "error", err}, args...)...)
}
