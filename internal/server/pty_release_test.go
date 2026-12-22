package server

import (
	"sync/atomic"
	"testing"
	"time"
)

// countingPTY counts how often its device is closed.
type countingPTY struct {
	*scriptedPTY
	closes atomic.Int32
}

func (p *countingPTY) Close() error {
	p.closes.Add(1)
	return p.scriptedPTY.Close()
}

func TestPTYDeviceIsClosedOnce(t *testing.T) {
	start := func() (*countingPTY, *managedPTY, *atomic.Int32) {
		pty := &countingPTY{scriptedPTY: newScriptedPTY()}
		var cancels atomic.Int32
		return pty, newManagedPTY("k", "t1", "s1", "target", pty, func() { cancels.Add(1) }), &cancels
	}
	check := func(t *testing.T, pty *countingPTY, m *managedPTY, cancels *atomic.Int32) {
		t.Helper()
		<-m.done
		for deadline := time.Now().Add(5 * time.Second); pty.closes.Load() == 0 && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		_ = m.close()
		_ = m.close()
		if got := pty.closes.Load(); got != 1 {
			t.Errorf("device closed %d times, want 1", got)
		}
		if got := cancels.Load(); got != 1 {
			t.Errorf("context cancelled %d times, want 1", got)
		}
	}
	t.Run("the shell exits", func(t *testing.T) {
		pty, m, cancels := start()
		close(pty.closed)
		check(t, pty, m, cancels)
	})
	t.Run("Urumi closes it", func(t *testing.T) {
		pty, m, cancels := start()
		if err := m.close(); err != nil {
			t.Fatal(err)
		}
		check(t, pty, m, cancels)
	})
}
