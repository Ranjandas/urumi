package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

// MaxProcessLogBytes limits per-process log growth to 10 MB.
const MaxProcessLogBytes int64 = 10 << 20

const (
	defaultTailLines  = 40
	truncatedNotice   = "\n[urumi] log output truncated at 10 MB\n"
	readTailChunkSize = 64 * 1024
	// maxLogLine is the length at which a line without an end is passed on anyway. A tail of lines this long
	// still fits in one supervisor event.
	maxLogLine = 16 << 10
)

type cappedLogWriter struct {
	mu        sync.Mutex
	file      *os.File
	written   int64
	truncated bool
	pending   string
	tail      []string
	maxTail   int
	onLine    func(string)
	closed    bool
}

func newCappedLogWriter(path string, maxTail int, onLine func(string)) (*cappedLogWriter, error) {
	if maxTail <= 0 {
		maxTail = defaultTailLines
	}
	var f *os.File
	if path != "" {
		logDir := filepath.Dir(path)
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			return nil, fmt.Errorf("create log dir: %w", err)
		}
		_ = os.Chmod(logDir, 0o700)
		var err error
		f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, fmt.Errorf("open log file %s: %w", path, err)
		}
		_ = os.Chmod(path, 0o600)
	}
	return &cappedLogWriter{
		file:    f,
		maxTail: maxTail,
		onLine:  onLine,
	}, nil
}

func (w *cappedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.file != nil && !w.truncated {
		rem := MaxProcessLogBytes - w.written
		if rem > 0 {
			toWrite := p
			if int64(len(toWrite)) > rem {
				toWrite = toWrite[:rem]
			}
			n, _ := w.file.Write(toWrite)
			w.written += int64(n)
			if int64(len(p)) > rem {
				_, _ = w.file.WriteString(truncatedNotice)
				w.truncated = true
			}
		} else {
			_, _ = w.file.WriteString(truncatedNotice)
			w.truncated = true
		}
	}

	var emitted []string
	w.pending += string(p)
	for {
		idx := strings.IndexByte(w.pending, '\n')
		next := idx + 1
		if idx > maxLogLine || idx < 0 && len(w.pending) > maxLogLine {
			idx = maxLogLine
			for idx > maxLogLine-utf8.UTFMax && !utf8.RuneStart(w.pending[idx]) {
				idx-- // don't cut a character in two
			}
			next = idx
		}
		if idx < 0 {
			break
		}
		line := strings.TrimSuffix(w.pending[:idx], "\r")
		w.pending = w.pending[next:]
		w.appendTailLocked(line)
		emitted = append(emitted, line)
	}
	onLine := w.onLine
	w.mu.Unlock()

	if onLine != nil {
		for _, line := range emitted {
			onLine(line)
		}
	}
	return len(p), nil
}

func (w *cappedLogWriter) appendTailLocked(line string) {
	w.tail = append(w.tail, line)
	if len(w.tail) > w.maxTail {
		drop := len(w.tail) - w.maxTail
		copy(w.tail, w.tail[drop:])
		w.tail = w.tail[:w.maxTail]
	}
}

func (w *cappedLogWriter) Tail() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, len(w.tail))
	copy(out, w.tail)
	return out
}

func (w *cappedLogWriter) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	var last string
	hasLast := false
	if rem := strings.TrimSuffix(w.pending, "\r"); rem != "" {
		w.appendTailLocked(rem)
		last = rem
		hasLast = true
	}
	w.pending = ""
	onLine := w.onLine
	f := w.file
	w.file = nil
	w.mu.Unlock()

	if hasLast && onLine != nil {
		onLine(last)
	}
	if f != nil {
		return f.Close()
	}
	return nil
}

// ReadLastLogLines returns up to maxLines trailing lines from path.
func ReadLastLogLines(path string, maxLines int) []string {
	if path == "" || maxLines <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return nil
	}
	offset := int64(0)
	if info.Size() > readTailChunkSize {
		offset = info.Size() - readTailChunkSize
	}
	if _, err := f.Seek(offset, 0); err != nil {
		return nil
	}
	buf := make([]byte, info.Size()-offset)
	n, err := f.Read(buf)
	if n == 0 && err != nil {
		return nil
	}
	text := strings.TrimRight(string(buf[:n]), "\r\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if offset > 0 && len(lines) > 1 {
		lines = lines[1:]
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}
