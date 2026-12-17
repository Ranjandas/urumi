package driver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/terminal"
	"github.com/Ranjandas/urumi/pkg/driver"
)

// LocalExec executes a command directly on the local host.
func LocalExec(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	execCtx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	var cmd *exec.Cmd
	if len(req.Args) > 0 {
		cmd = exec.CommandContext(execCtx, req.Cmd, req.Args...)
	} else {
		cmd = exec.CommandContext(execCtx, "sh", "-c", req.Cmd)
	}
	workdir := req.Workdir
	if workdir == "" {
		workdir = target.Transport.Workdir
	}
	if workdir != "" {
		cmd.Dir = workdir
	}
	if req.CleanEnv {
		cmd.Env = driver.BuildEnv(nil, nil, req.Env)
	} else if len(req.Env) > 0 {
		cmd.Env = driver.BuildEnv(os.Environ(), nil, req.Env)
	}

	return execResult(runcmd.Run(execCtx, cmd, runcmd.Options{}))
}

// execResult turns the outcome of a command into an ExecResult. A non-zero exit code is not an error.
func execResult(out runcmd.Result, err error) (*driver.ExecResult, error) {
	res := &driver.ExecResult{Stdout: out.Stdout, Stderr: out.Stderr}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		err = nil
	} else if err != nil {
		res.ExitCode = 1
	}
	return res, err
}

// LocalOpenPTY starts an interactive shell attached to a local PTY.
func LocalOpenPTY(ctx context.Context, target driver.TargetEndpoint, opts driver.PTYOptions) (driver.PTYSession, error) {
	shell := opts.Shell
	if len(shell) == 0 {
		shell = target.Transport.Shell
	}
	shell = terminal.HostShell(shell)

	cmd := exec.Command(shell[0], shell[1:]...)
	workdir := opts.Workdir
	if workdir == "" {
		workdir = target.Transport.Workdir
	}
	if workdir != "" {
		cmd.Dir = workdir
	}
	var base []string
	if !opts.CleanEnv {
		base = os.Environ()
	}
	envMap := driver.BuildEnvMap(base, nil, opts.Env)
	if envMap["TERM"] == "" {
		envMap["TERM"] = "xterm-256color"
	}
	cmd.Env = driver.BuildEnv(nil, nil, envMap)

	sess, err := terminal.Start(ctx, cmd, opts.Rows, opts.Cols)
	if err != nil {
		return nil, fmt.Errorf("start local pty: %w", err)
	}
	return sess, nil
}

// LocalFS implements root-jailed TargetFS on the local filesystem.
type LocalFS struct {
	root string
}

// NewLocalFS constructs a LocalFS rooted at root (defaults to "/" if empty).
func NewLocalFS(root string) (*LocalFS, error) {
	if root == "" {
		root = "/"
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &LocalFS{root: abs}, nil
}

func (fs *LocalFS) resolve(reqPath string) (string, error) {
	if reqPath == "" || reqPath == "." || reqPath == "/" {
		return fs.root, nil
	}
	if filepath.IsAbs(reqPath) {
		cleaned := filepath.Clean(reqPath)
		rel, err := filepath.Rel(fs.root, cleaned)
		if err != nil || strings.HasPrefix(rel, "..") {
			return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
		}
		return cleaned, nil
	}
	joined := filepath.Clean(filepath.Join(fs.root, reqPath))
	rel, err := filepath.Rel(fs.root, joined)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
	}
	return joined, nil
}

func (fs *LocalFS) List(_ context.Context, path string) ([]driver.FileEntry, error) {
	resolved, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		return nil, err
	}
	out := make([]driver.FileEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(resolved, e.Name())
		out = append(out, driver.FileEntry{
			Name:  e.Name(),
			Path:  full,
			IsDir: e.IsDir(),
			Size:  info.Size(),
			Mode:  fmt.Sprintf("%04o", info.Mode().Perm()),
			ModAt: info.ModTime().UTC(),
		})
	}
	return out, nil
}

func (fs *LocalFS) Stat(_ context.Context, path string) (*driver.FileStat, error) {
	resolved, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	return &driver.FileStat{
		Path:  resolved,
		IsDir: info.IsDir(),
		Size:  info.Size(),
		Mode:  fmt.Sprintf("%04o", info.Mode().Perm()),
		ModAt: info.ModTime().UTC(),
	}, nil
}

func (fs *LocalFS) ReadFile(_ context.Context, path string) ([]byte, error) {
	resolved, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(resolved)
}

func (fs *LocalFS) WriteFile(_ context.Context, path string, data []byte, perm uint32) error {
	resolved, err := fs.resolve(path)
	if err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return err
	}
	return os.WriteFile(resolved, data, os.FileMode(perm))
}

func (fs *LocalFS) WriteFileExclusive(_ context.Context, path string, data []byte, perm uint32) error {
	resolved, err := fs.resolve(path)
	if err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(resolved, os.O_WRONLY|os.O_CREATE|os.O_EXCL, os.FileMode(perm))
	if err != nil {
		return err
	}
	if _, wErr := f.Write(data); wErr != nil {
		_ = f.Close()
		return wErr
	}
	return f.Close()
}

func (fs *LocalFS) MkdirAll(_ context.Context, path string) error {
	resolved, err := fs.resolve(path)
	if err != nil {
		return err
	}
	return os.MkdirAll(resolved, 0o755)
}

// waitCtxSleep is a small helper to pause cleanly honoring ctx.
func waitCtxSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
