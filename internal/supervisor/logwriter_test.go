package supervisor

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLogWriterPassesOnLongLinesInPieces(t *testing.T) {
	var got []string
	w, err := newCappedLogWriter("", 5, func(line string) { got = append(got, line) })
	if err != nil {
		t.Fatal(err)
	}
	// Three bytes a character, so that a piece can't end exactly at the limit.
	text := strings.Repeat("ம", 40_000)
	for _, chunk := range []string{text[:50_000], text[50_000:], "\nshort\n"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
		if len(w.pending) > maxLogLine {
			t.Errorf("%d bytes are waiting, want at most %d", len(w.pending), maxLogLine)
		}
	}
	if last := got[len(got)-1]; last != "short" {
		t.Errorf("last line = %q", last)
	}
	if joined := strings.Join(got[:len(got)-1], ""); joined != text {
		t.Errorf("the pieces don't add up to the line: %d bytes, want %d", len(joined), len(text))
	}
	for _, line := range got {
		if len(line) > maxLogLine || !utf8.ValidString(line) {
			t.Errorf("piece of %d bytes, valid text: %v", len(line), utf8.ValidString(line))
		}
	}
}
