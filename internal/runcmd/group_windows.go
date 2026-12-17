package runcmd

import (
	"os/exec"
	"sync"
	"syscall"

	"github.com/Ranjandas/urumi/internal/winjob"
	"golang.org/x/sys/windows"
)

// group is the Job Object of a running command.
type group struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	job    windows.Handle
	killed bool
}

func (g *group) start() error {
	if g.cmd.SysProcAttr == nil {
		g.cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	g.cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP
	if err := g.cmd.Start(); err != nil {
		return err
	}
	job, err := winjob.Adopt(g.cmd.Process.Pid)
	if err != nil {
		_ = g.cmd.Process.Kill()
		_ = g.cmd.Wait()
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.job = job
	if g.killed {
		_ = windows.TerminateJobObject(job, 1)
	}
	return nil
}

// askToStop sends Ctrl+Break, the only request Windows can send to one process group. It fails for
// a command that does not share this program's console.
func (g *group) askToStop(bool) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(g.cmd.Process.Pid))
}

func (g *group) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.killed = true
	if g.job != 0 {
		_ = windows.TerminateJobObject(g.job, 1)
	}
}

// release lets processes that the command left running live on.
func (g *group) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		_ = winjob.Release(g.job)
		g.job = 0
	}
}
