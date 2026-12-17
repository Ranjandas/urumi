package packmgr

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
	"github.com/Ranjandas/urumi/internal/store"
)

const (
	gitTimeout   = 15 * time.Minute
	fetchPrefix  = ".fetch-"
	backupSuffix = ".old"
)

func git(ctx context.Context, dir string, protocols string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL="+protocols)
	out, err := runcmd.Run(ctx, cmd, runcmd.Options{})
	if err != nil {
		return "", fmt.Errorf("git %s failed: %w (%s)", args[0], err, runcmd.Tail(out.Stderr))
	}
	return strings.TrimSpace(out.Stdout), nil
}

// fetch clones a pack's repository into a new folder next to the installed packs. ref may be a
// branch, tag or commit. The caller removes the returned parent folder.
func (m *Manager) fetch(ctx context.Context, src, ref string) (parent, repoDir, commit string, err error) {
	if err := checkGitSource(src, ref); err != nil {
		return "", "", "", err
	}
	if err := os.MkdirAll(m.packsDir, 0o700); err != nil {
		return "", "", "", fmt.Errorf("create packs dir: %w", err)
	}
	_ = os.Chmod(m.packsDir, 0o700)
	parent, err = os.MkdirTemp(m.packsDir, fetchPrefix)
	if err != nil {
		return "", "", "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(parent)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	// Git checks each redirect against this list, so https cannot turn into http.
	protocols := "https:ssh:file"
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "git://") {
		protocols += ":http:git"
	}
	repoDir = filepath.Join(parent, "repo")
	args := []string{"clone", "--quiet"}
	if ref == "" {
		args = append(args, "--depth", "1")
	}
	if _, err = git(ctx, "", protocols, append(args, "--", src, repoDir)...); err != nil {
		return "", "", "", err
	}
	if ref != "" {
		if _, err = git(ctx, repoDir, protocols, "checkout", "--quiet", ref, "--"); err != nil {
			return "", "", "", err
		}
	}
	commit, err = git(ctx, repoDir, protocols, "rev-parse", "HEAD")
	if err == nil && commitFormat.MatchString(ref) && commit != ref {
		err = fmt.Errorf("got commit %s instead of %s", commit, ref)
	}
	return parent, repoDir, commit, err
}

// install puts a fetched repository in place and records it. If that fails, the previous version
// stays installed.
func (m *Manager) install(ctx context.Context, fetched, repoDir string, rec *store.InstalledPackRecord) error {
	backup := repoDir + backupSuffix
	if err := os.RemoveAll(backup); err != nil {
		return err
	}
	if err := os.Rename(repoDir, backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("replace the installed pack: %w", err)
	}
	restore := func() {
		_ = os.RemoveAll(repoDir)
		_ = os.Rename(backup, repoDir)
	}
	if err := os.Rename(fetched, repoDir); err != nil {
		restore()
		return fmt.Errorf("install the pack: %w", err)
	}
	if err := m.store.UpsertInstalledPack(ctx, rec); err != nil {
		restore()
		return err
	}
	_ = os.RemoveAll(backup)
	return nil
}

// recoverInterrupted repairs what a crash during install left behind.
func (m *Manager) recoverInterrupted() {
	entries, err := os.ReadDir(m.packsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		path := filepath.Join(m.packsDir, entry.Name())
		if repoDir, ok := strings.CutSuffix(path, backupSuffix); ok {
			if _, err := os.Stat(repoDir); errors.Is(err, os.ErrNotExist) {
				_ = os.Rename(path, repoDir)
			}
		}
		if strings.HasPrefix(entry.Name(), fetchPrefix) {
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.RemoveAll(path)
			}
		}
	}
}
