//go:build !windows

package runcmd

import (
	"os/exec"
	"syscall"
)

// group is the process group of a running command.
type group struct{ cmd *exec.Cmd }

func (g *group) start() error {
	if g.cmd.SysProcAttr == nil {
		g.cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	g.cmd.SysProcAttr.Setpgid = true
	return g.cmd.Start()
}

func (g *group) signal(sig syscall.Signal) error {
	return syscall.Kill(-g.cmd.Process.Pid, sig)
}

func (g *group) askToStop(interrupt bool) error {
	if interrupt {
		return g.signal(syscall.SIGINT)
	}
	return g.signal(syscall.SIGTERM)
}

func (g *group) kill() { _ = g.signal(syscall.SIGKILL) }

func (g *group) release() {}
