package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/sandbox"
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
	if err := sandbox.Wrap(ctx, cmd); err != nil {
		return nil, err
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
	if opts.Env["TERM"] == "" {
		envMap["TERM"] = "xterm-256color"
	}
	cmd.Env = driver.BuildEnv(nil, nil, envMap)
	if err := sandbox.CheckTerminal(cmd.Path); err != nil {
		return nil, err
	}
	if err := sandbox.Wrap(ctx, cmd); err != nil {
		return nil, err
	}

	sess, err := terminal.Start(ctx, cmd, opts.Rows, opts.Cols)
	if err != nil {
		return nil, fmt.Errorf("start local pty: %w", err)
	}
	return sess, nil
}

// LocalFS reads and writes files inside one folder on this computer. Every call goes through os.Root,
// so a link inside the folder that points outside it is refused instead of followed. Without this, a
// lab could put a link called notes.txt in its workspace that points to ~/.zshrc, and saving it in
// the editor would change ~/.zshrc.
type LocalFS struct {
	root string
}

// NewLocalFS returns a LocalFS for root. Root must be set and must not be the top of the file system,
// because the editor would then show the whole computer.
func NewLocalFS(root string) (*LocalFS, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("the lab has no folder for the editor: set capabilities.editor.rootPath")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if abs == filepath.VolumeName(abs)+string(filepath.Separator) {
		return nil, fmt.Errorf("the editor's folder must not be %s: set capabilities.editor.rootPath to a lab folder", abs)
	}
	return &LocalFS{root: abs}, nil
}

// localEditorRoot is the folder a host target's editor may use.
func localEditorRoot(target driver.TargetEndpoint) string {
	if target.Capabilities.Editor != nil {
		return target.Capabilities.Editor.RootPath
	}
	return ""
}

// rel turns a request path into a path relative to the root. Absolute paths must be inside the root.
func (fs *LocalFS) rel(reqPath string) (string, error) {
	if reqPath == "" || reqPath == "." || reqPath == "/" {
		return ".", nil
	}
	if filepath.IsAbs(reqPath) {
		r, err := filepath.Rel(fs.root, filepath.Clean(reqPath))
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
		}
		return r, nil
	}
	r := filepath.Clean(reqPath)
	if r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
	}
	return r, nil
}

// plain rewrites os.Root's error for a link that leaves the folder, so that the person can read it.
func plain(reqPath string, err error) error {
	if err != nil && strings.Contains(err.Error(), "path escapes from parent") {
		return fmt.Errorf("%s points outside the lab's folder, so the editor won't open it: %w", reqPath, err)
	}
	return err
}

// regular returns an error if r is there but isn't a regular file. Opening a named pipe would wait until
// something uses its other end.
func regular(root *os.Root, r, path string) error {
	info, err := root.Stat(r)
	if err != nil {
		return err
	}
	return checkRegular(info, path)
}

func checkRegular(info os.FileInfo, path string) error {
	if info.Mode().IsRegular() {
		return nil
	}
	return fmt.Errorf("%s: %w", path, errNotRegular)
}

var errNotRegular = errors.New("this is a folder, a named pipe or a device, so it can't be opened as a file")

// readLimited reads all of f, up to maxFileRead.
func readLimited(f io.Reader, path string) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(f, maxFileRead+1))
	if err == nil && len(b) > maxFileRead {
		return nil, fmt.Errorf("read %q: the file is larger than %d MB", path, maxFileRead>>20)
	}
	return b, err
}

// open opens the root and resolves reqPath in it. The caller must close the root.
func (fs *LocalFS) open(reqPath string) (*os.Root, string, error) {
	r, err := fs.rel(reqPath)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(fs.root)
	if err != nil {
		return nil, "", err
	}
	return root, r, nil
}

func (fs *LocalFS) List(_ context.Context, path string) ([]driver.FileEntry, error) {
	root, r, err := fs.open(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(r)
	if err != nil {
		return nil, plain(path, err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	resolved := filepath.Join(fs.root, r)
	out := make([]driver.FileEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, driver.FileEntry{
			Name:  e.Name(),
			Path:  filepath.Join(resolved, e.Name()),
			IsDir: e.IsDir(),
			Size:  info.Size(),
			Mode:  fmt.Sprintf("%04o", info.Mode().Perm()),
			ModAt: info.ModTime().UTC(),
		})
	}
	return out, nil
}

func (fs *LocalFS) Stat(_ context.Context, path string) (*driver.FileStat, error) {
	root, r, err := fs.open(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(r)
	if err != nil {
		return nil, plain(path, err)
	}
	return &driver.FileStat{
		Path:  filepath.Join(fs.root, r),
		IsDir: info.IsDir(),
		Size:  info.Size(),
		Mode:  fmt.Sprintf("%04o", info.Mode().Perm()),
		ModAt: info.ModTime().UTC(),
	}, nil
}

func (fs *LocalFS) ReadFile(_ context.Context, path string) ([]byte, error) {
	root, r, err := fs.open(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := regular(root, r, path); err != nil {
		return nil, plain(path, err)
	}
	f, err := root.Open(r)
	if err != nil {
		return nil, plain(path, err)
	}
	defer f.Close()
	return readLimited(f, path)
}

func (fs *LocalFS) WriteFile(_ context.Context, path string, data []byte, perm uint32) error {
	return fs.write(path, data, perm, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
}

func (fs *LocalFS) WriteFileExclusive(_ context.Context, path string, data []byte, perm uint32) error {
	return fs.write(path, data, perm, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
}

func (fs *LocalFS) write(path string, data []byte, perm uint32, flag int) error {
	root, r, err := fs.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	if perm == 0 {
		perm = 0o644
	}
	if err := root.MkdirAll(filepath.Dir(r), 0o755); err != nil {
		return plain(path, err)
	}
	if err := regular(root, r, path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return plain(path, err)
	}
	f, err := root.OpenFile(r, flag, os.FileMode(perm))
	if err != nil {
		return plain(path, err)
	}
	if _, wErr := f.Write(data); wErr != nil {
		_ = f.Close()
		return wErr
	}
	return f.Close()
}

func (fs *LocalFS) MkdirAll(_ context.Context, path string) error {
	root, r, err := fs.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return plain(path, root.MkdirAll(r, 0o755))
}

// Remove deletes a file, or a directory with everything in it.
func (fs *LocalFS) Remove(_ context.Context, path string) error {
	root, r, err := fs.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	if r == "." {
		return driver.ErrRootPath
	}
	if _, err := root.Lstat(r); err != nil {
		return plain(path, err)
	}
	return plain(path, root.RemoveAll(r))
}

// Rename moves a file or directory. It does not replace one that is already there.
func (fs *LocalFS) Rename(_ context.Context, from, to string) error {
	src, err := fs.rel(from)
	if err != nil {
		return err
	}
	root, dst, err := fs.open(to)
	if err != nil {
		return err
	}
	defer root.Close()
	if src == "." || dst == "." {
		return driver.ErrRootPath
	}
	srcInfo, err := root.Lstat(src)
	if err != nil {
		return plain(from, err)
	}
	// On a case-insensitive disk, main.tf and Main.tf are the same file, and renaming one to the other is fine.
	if dstInfo, err := root.Lstat(dst); err == nil {
		if src == dst || !os.SameFile(srcInfo, dstInfo) {
			return fmt.Errorf("%q already exists: %w", to, os.ErrExist)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return plain(to, err)
	}
	if err := root.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return plain(to, err)
	}
	return plain(from, root.Rename(src, dst))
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
