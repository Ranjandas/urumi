package driver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/pkg/driver"
)

// maxFileRead limits ReadFile. The server applies its own, lower limit to the editor.
const maxFileRead = 64 << 20

// containerFS implements TargetFS inside a Docker container via docker exec.
type containerFS struct {
	container string
	root      string
	run       func(ctx context.Context, script string, stdin io.Reader, args ...string) (*driver.ExecResult, error)
}

// NewContainerFS returns the file system of a running container, limited to root.
func NewContainerFS(container, root string) driver.TargetFS {
	if root == "" {
		root = "/"
	}
	return &containerFS{container: container, root: root}
}

// sh runs script in the container. Paths must go in args, where the shell does not expand them.
func (fs *containerFS) sh(ctx context.Context, script string, stdin io.Reader, args ...string) (*driver.ExecResult, error) {
	if fs.run != nil {
		return fs.run(ctx, script, stdin, args...)
	}
	dockerArgs := []string{"exec"}
	if stdin != nil {
		dockerArgs = append(dockerArgs, "-i")
	}
	dockerArgs = append(dockerArgs, fs.container, "sh", "-c", script, "urumi-fs")
	cmd := exec.CommandContext(ctx, "docker", append(dockerArgs, args...)...)
	cmd.Stdin = stdin
	return execResult(runcmd.Run(ctx, cmd, runcmd.Options{MaxOutput: maxFileRead + 1}))
}

func (fs *containerFS) resolve(reqPath string) (string, error) {
	if reqPath == "" || reqPath == "." || reqPath == "/" {
		return fs.root, nil
	}
	rootClean := filepath.ToSlash(filepath.Clean(fs.root))
	if strings.HasPrefix(reqPath, "/") {
		cleaned := filepath.ToSlash(filepath.Clean(reqPath))
		if rootClean == "/" || cleaned == rootClean || strings.HasPrefix(cleaned, strings.TrimSuffix(rootClean, "/")+"/") {
			return cleaned, nil
		}
		return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
	}
	joined := filepath.ToSlash(filepath.Clean(filepath.Join(rootClean, reqPath)))
	if rootClean != "/" && joined != rootClean && !strings.HasPrefix(joined, strings.TrimSuffix(rootClean, "/")+"/") {
		return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
	}
	return joined, nil
}

func (fs *containerFS) List(ctx context.Context, path string) ([]driver.FileEntry, error) {
	p, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	script := `if [ -e "$1" ] && [ ! -d "$1" ]; then
  echo "not a directory" >&2
  exit 20
fi
LC_ALL=C ls -1A -- "$1" >/dev/null || exit $?
cd -- "$1" || { echo "permission denied" >&2; exit 13; }
has_any() { [ -e "$1" ] || [ -L "$1" ]; }
fmt=""
run_stat() {
  if [ -z "$fmt" ]; then
    if stat -c '%A' . >/dev/null 2>&1; then
      fmt=c
    else
      fmt=f
    fi
  fi
  if [ "$fmt" = c ]; then
    stat -c '%A	%s	%n' "$@"
  else
    stat -f '%Sp	%z	%N' "$@"
  fi
}
has_any ./.[!.]* && { run_stat ./.[!.]* || exit $?; }
has_any ./..?* && { run_stat ./..?* || exit $?; }
has_any ./* && { run_stat ./* || exit $?; }
exit 0`
	res, err := fs.sh(ctx, script, nil, p)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		stderr := strings.TrimSpace(res.Stderr)
		lower := strings.ToLower(stderr)
		switch {
		case res.ExitCode == 13 || strings.Contains(lower, "permission denied"):
			return nil, fmt.Errorf("list %q: %w (%s)", p, os.ErrPermission, stderr)
		case strings.Contains(lower, "no such file"):
			return nil, fmt.Errorf("list %q: %w (%s)", p, os.ErrNotExist, stderr)
		default:
			return nil, fmt.Errorf("list %q failed: %s", p, stderr)
		}
	}
	return parseListOutput(p, res.Stdout)
}

func isStatMode(s string) bool {
	if len(s) < 10 || !strings.ContainsRune("d-lbcps", rune(s[0])) {
		return false
	}
	for i := 1; i < 10; i++ {
		if !strings.ContainsRune("rwxstST-", rune(s[i])) {
			return false
		}
	}
	return true
}

func parseListOutput(basePath, stdout string) ([]driver.FileEntry, error) {
	trimmed := strings.TrimRight(stdout, "\r\n")
	if trimmed == "" {
		return nil, nil
	}
	var out []driver.FileEntry
	for _, rawLine := range strings.Split(trimmed, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("parse list output line %q: expected 3 tab-separated fields", line)
		}
		kind, sizeRaw, name := parts[0], parts[1], parts[2]
		statMode := isStatMode(kind)
		if kind != "d" && kind != "f" && !statMode {
			return nil, fmt.Errorf("parse list output line %q: unexpected entry kind %q", line, kind)
		}
		name = strings.TrimPrefix(name, "./")
		if name == "" || name == "." || name == ".." {
			return nil, fmt.Errorf("parse list output line %q: empty entry name", line)
		}
		sz, err := strconv.ParseInt(strings.TrimSpace(sizeRaw), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse list output line %q: invalid size %q: %w", line, sizeRaw, err)
		}
		isDir := kind == "d" || (statMode && kind[0] == 'd')
		isReg := kind == "f" || (statMode && kind[0] == '-')
		if !isReg {
			sz = 0
		}
		out = append(out, driver.FileEntry{
			Name:  name,
			Path:  filepath.ToSlash(filepath.Join(basePath, name)),
			IsDir: isDir,
			Size:  sz,
		})
	}
	return out, nil
}

func (fs *containerFS) Stat(ctx context.Context, path string) (*driver.FileStat, error) {
	p, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	script := `if [ ! -e "$1" ]; then exit 2; fi
if [ -d "$1" ]; then
  kind="d"
  sz=0
else
  kind="f"
  if [ -f "$1" ] && [ -r "$1" ]; then
    sz=$(wc -c < "$1" 2>/dev/null | tr -d '[:space:]')
    [ -n "$sz" ] || sz=0
  else
    sz=0
  fi
fi
printf '%s\t%s\n' "$kind" "$sz"`
	res, err := fs.sh(ctx, script, nil, p)
	if err != nil {
		return nil, err
	}
	if res.ExitCode == 2 {
		return nil, fmt.Errorf("stat %q: %w", p, os.ErrNotExist)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("stat %q failed (exit %d): %s", p, res.ExitCode, res.Stderr)
	}
	return parseStatOutput(p, res.Stdout)
}

func parseStatOutput(p, stdout string) (*driver.FileStat, error) {
	trimmed := strings.TrimSpace(stdout)
	parts := strings.SplitN(trimmed, "\t", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("parse stat output %q: expected kind and size", trimmed)
	}
	kind := parts[0]
	if kind != "d" && kind != "f" {
		return nil, fmt.Errorf("parse stat output %q: unexpected entry kind %q", trimmed, kind)
	}
	sz, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse stat output %q: invalid size %q: %w", trimmed, parts[1], err)
	}
	return &driver.FileStat{
		Path:  p,
		IsDir: kind == "d",
		Size:  sz,
		ModAt: time.Now().UTC(),
	}, nil
}

func (fs *containerFS) ReadFile(ctx context.Context, path string) ([]byte, error) {
	p, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	res, err := fs.sh(ctx, `if [ -e "$1" ] && [ ! -f "$1" ]; then
  echo "`+errNotRegular.Error()+`" >&2
  exit 1
fi
cat < "$1"`, nil, p)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("read %q failed: %s", p, res.Stderr)
	}
	if len(res.Stdout) > maxFileRead {
		return nil, fmt.Errorf("read %q: the file is larger than %d MB", p, maxFileRead>>20)
	}
	return []byte(res.Stdout), nil
}

// WriteFile sends data through stdin, because a command argument can hold only about 100 KB. It sets
// perm on new files only, so saving a script does not make it lose its execute permission.
func (fs *containerFS) WriteFile(ctx context.Context, path string, data []byte, perm uint32) error {
	p, err := fs.resolve(path)
	if err != nil {
		return err
	}
	const script = `mkdir -p "$(dirname "$1")" || exit 1
if [ -e "$1" ]; then cat > "$1"; else cat > "$1" && chmod "$2" "$1"; fi`
	res, err := fs.sh(ctx, script, bytes.NewReader(data), p, fileMode(perm))
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("write %q failed: %s", p, strings.TrimSpace(res.Stderr))
	}
	return nil
}

func fileMode(perm uint32) string {
	if perm == 0 {
		perm = 0o644
	}
	return fmt.Sprintf("%04o", perm)
}

// WriteFileExclusive creates a file and fails with os.ErrExist if there already is one.
func (fs *containerFS) WriteFileExclusive(ctx context.Context, path string, data []byte, perm uint32) error {
	p, err := fs.resolve(path)
	if err != nil {
		return err
	}
	const script = `mkdir -p "$(dirname "$1")" || exit 1
if [ -e "$1" ] || [ -L "$1" ]; then exit 17; fi
set -C
{ : > "$1"; } 2>/dev/null || { if [ -e "$1" ] || [ -L "$1" ]; then exit 17; fi; echo "cannot create the file" >&2; exit 1; }
set +C
cat > "$1" && chmod "$2" "$1"`
	res, err := fs.sh(ctx, script, bytes.NewReader(data), p, fileMode(perm))
	if err != nil {
		return err
	}
	if res.ExitCode == 17 {
		return fmt.Errorf("file %q already exists: %w", p, os.ErrExist)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("exclusive write %q failed: %s", p, strings.TrimSpace(res.Stderr))
	}
	return nil
}

func (fs *containerFS) MkdirAll(ctx context.Context, path string) error {
	p, err := fs.resolve(path)
	if err != nil {
		return err
	}
	res, err := fs.sh(ctx, `mkdir -p -- "$1"`, nil, p)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("mkdir %q failed: %s", p, res.Stderr)
	}
	return nil
}

// Remove deletes a file, or a directory with everything in it.
func (fs *containerFS) Remove(ctx context.Context, path string) error {
	p, err := fs.resolve(path)
	if err != nil {
		return err
	}
	if p == filepath.ToSlash(filepath.Clean(fs.root)) {
		return driver.ErrRootPath
	}
	const script = `if [ ! -e "$1" ] && [ ! -L "$1" ]; then exit 2; fi
rm -rf -- "$1"`
	res, err := fs.sh(ctx, script, nil, p)
	if err != nil {
		return err
	}
	if res.ExitCode == 2 {
		return fmt.Errorf("delete %q: %w", p, os.ErrNotExist)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("delete %q failed: %s", p, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// Rename moves a file or directory. It does not replace one that is already there.
func (fs *containerFS) Rename(ctx context.Context, from, to string) error {
	src, err := fs.resolve(from)
	if err != nil {
		return err
	}
	dst, err := fs.resolve(to)
	if err != nil {
		return err
	}
	root := filepath.ToSlash(filepath.Clean(fs.root))
	if src == root || dst == root {
		return driver.ErrRootPath
	}
	const script = `if [ ! -e "$1" ] && [ ! -L "$1" ]; then exit 2; fi
if [ -e "$2" ] || [ -L "$2" ]; then exit 17; fi
mkdir -p -- "$(dirname -- "$2")" && mv -- "$1" "$2"`
	res, err := fs.sh(ctx, script, nil, src, dst)
	if err != nil {
		return err
	}
	switch res.ExitCode {
	case 0:
		return nil
	case 2:
		return fmt.Errorf("rename %q: %w", src, os.ErrNotExist)
	case 17:
		return fmt.Errorf("%q already exists: %w", to, os.ErrExist)
	}
	return fmt.Errorf("rename %q failed: %s", src, strings.TrimSpace(res.Stderr))
}
