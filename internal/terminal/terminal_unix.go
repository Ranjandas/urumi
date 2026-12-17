//go:build unix

package terminal

import (
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
)

type session struct {
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error

	mu     sync.Mutex
	ptmx   *os.File
	closed bool
}

// HostShell returns the command for a host terminal: shell, or sh if that is empty.
func HostShell(shell []string) []string {
	if len(shell) == 0 {
		return []string{"/bin/sh"}
	}
	return shell
}

func start(cmd *exec.Cmd, rows, cols uint16) (*session, error) {
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, err
	}
	s := &session{cmd: cmd, ptmx: ptmx, done: make(chan struct{})}
	go func() {
		s.waitErr = cmd.Wait()
		close(s.done)
	}()
	return s, nil
}

func (s *session) Read(p []byte) (int, error)  { return s.ptmx.Read(p) }
func (s *session) Write(p []byte) (int, error) { return s.ptmx.Write(p) }

func (s *session) Resize(rows, cols uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return os.ErrClosed
	}
	return pty.Setsize(s.ptmx, &pty.Winsize{Rows: rows, Cols: cols})
}

func (s *session) Wait() error {
	<-s.done
	return s.waitErr
}

func (s *session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	err := s.ptmx.Close()
	_ = s.cmd.Process.Kill()
	return err
}
