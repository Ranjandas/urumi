package server

import (
	"fmt"
	"io"
	"testing"
	"time"
)

// scriptedPTY hands out the given pieces of output, one per Read, then
// waits until closed.
type scriptedPTY struct {
	pieces chan []byte
	closed chan struct{}
}

func newScriptedPTY() *scriptedPTY {
	return &scriptedPTY{pieces: make(chan []byte, 1024), closed: make(chan struct{})}
}

func (p *scriptedPTY) Read(b []byte) (int, error) {
	select {
	case piece := <-p.pieces:
		return copy(b, piece), nil
	case <-p.closed:
		return 0, io.EOF
	}
}

func (p *scriptedPTY) Write(b []byte) (int, error) { return len(b), nil }
func (p *scriptedPTY) Resize(uint16, uint16) error { return nil }
func (p *scriptedPTY) Wait() error                 { <-p.closed; return nil }
func (p *scriptedPTY) Close() error {
	select {
	case <-p.closed:
	default:
		close(p.closed)
	}
	return nil
}

// A page that stops reading must be dropped, not quietly sent a screen with
// pieces missing. A page that keeps up must get every piece.
func TestPTYDropsClientThatFallsBehind(t *testing.T) {
	pty := newScriptedPTY()
	m := newManagedPTY("k", "t1", "s1", "target", pty, nil)
	defer pty.Close()

	_, slow, unsubSlow, closed := m.subscribe()
	if closed {
		t.Fatal("terminal closed too early")
	}
	defer unsubSlow()
	_, fast, unsubFast, _ := m.subscribe()
	defer unsubFast()

	// The fast page reads each piece as it comes; the slow page reads nothing.
	const total = ptyClientQueue + 50
	for i := 0; i < total; i++ {
		want := fmt.Sprintf("line %d\n", i)
		pty.pieces <- []byte(want)
		select {
		case piece, ok := <-fast.ch:
			if !ok || string(piece) != want {
				t.Fatalf("fast page piece %d = %q (open %v), want %q", i, piece, ok, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("fast page did not get piece %d", i)
		}
	}

	// The slow page has a full queue and then a closed channel, marked as
	// fallen behind rather than as the terminal ending.
	n := 0
	for range slow.ch {
		n++
	}
	if n != ptyClientQueue {
		t.Fatalf("slow page got %d pieces before being dropped, want %d", n, ptyClientQueue)
	}
	if !slow.fellBehind() {
		t.Fatal("slow page was closed without being marked as fallen behind")
	}
	if fast.fellBehind() {
		t.Fatal("fast page was marked as fallen behind")
	}

	// It can come straight back and gets the recent output to draw from.
	replay, _, unsubAgain, closed := m.subscribe()
	defer unsubAgain()
	if closed {
		t.Fatal("terminal closed after dropping a slow page")
	}
	if want := fmt.Sprintf("line %d\n", total-1); len(replay) == 0 || string(replay[len(replay)-len(want):]) != want {
		t.Fatalf("replay does not end with the latest output")
	}
}
