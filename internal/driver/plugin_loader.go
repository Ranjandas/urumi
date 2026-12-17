package driver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/driver/plugin"
)

const pluginBinaryPrefix = "urumi-driver-"

// DefaultPluginDirs returns standard directories searched before $PATH for external driver plugins.
func DefaultPluginDirs(baseDir string) []string {
	seen := make(map[string]struct{})
	var dirs []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = dir
		}
		if _, ok := seen[abs]; ok {
			return
		}
		seen[abs] = struct{}{}
		dirs = append(dirs, abs)
	}

	if baseDir != "" {
		add(filepath.Join(baseDir, "plugins"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".urumi", "plugins"))
	}
	return dirs
}

// DiscoverPlugins searches pluginDirs and $PATH for executable urumi-driver-<name> binaries,
// and registers those that don't replace a built-in driver into reg. It starts none of them: reg does
// that when a pack or a stored session first needs one. warn gets the error if that fails.
// The returned cleanup function terminates all launched plugin subprocesses.
func DiscoverPlugins(pluginDirs []string, reg *pkgdriver.Registry, warn func(error)) func() {
	if reg == nil {
		return func() {}
	}

	searchDirs := append([]string(nil), pluginDirs...)
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if strings.TrimSpace(p) != "" {
			searchDirs = append(searchDirs, p)
		}
	}

	seenDirs := make(map[string]struct{})
	candidates := make(map[string]string)

	for _, dir := range searchDirs {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			absDir = dir
		}
		if _, seen := seenDirs[absDir]; seen {
			continue
		}
		seenDirs[absDir] = struct{}{}

		entries, err := os.ReadDir(absDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			driverName, ok := parsePluginDriverName(entry.Name())
			if !ok {
				continue
			}
			if _, exists := candidates[driverName]; exists {
				continue
			}
			if _, builtin := reg.Get(driverName); builtin {
				continue
			}
			fullPath := filepath.Join(absDir, entry.Name())
			if !isExecutableFile(fullPath) {
				continue
			}
			candidates[driverName] = fullPath
		}
	}

	var mu sync.Mutex
	var launched []*plugin.ManagedDriver
	closed := false
	for name, binPath := range candidates {
		reg.RegisterLazy(name, func() (pkgdriver.Driver, error) {
			mu.Lock()
			defer mu.Unlock()
			if closed {
				return nil, errors.New("Urumi is closing")
			}
			managed, err := launchPlugin(name, binPath)
			if err != nil {
				warn(fmt.Errorf("load plugin %s (%s): %w", name, binPath, err))
				return nil, err
			}
			launched = append(launched, managed)
			return managed, nil
		})
	}
	return func() {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		for _, m := range launched {
			m.Close()
		}
		launched = nil
	}
}

func launchPlugin(name, binPath string) (*plugin.ManagedDriver, error) {
	managed, err := plugin.Launch(binPath)
	if err != nil {
		return nil, err
	}
	meta, err := managed.Metadata(context.Background())
	if err == nil && meta.Name != name {
		err = fmt.Errorf("it calls itself %q, so its file must be named %s%s", meta.Name, pluginBinaryPrefix, meta.Name)
	}
	if err != nil {
		managed.Close()
		return nil, err
	}
	return managed, nil
}

func parsePluginDriverName(filename string) (string, bool) {
	base := filename
	if runtime.GOOS == "windows" {
		if !strings.EqualFold(filepath.Ext(base), ".exe") {
			return "", false
		}
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if !strings.HasPrefix(base, pluginBinaryPrefix) {
		return "", false
	}
	name := strings.TrimPrefix(base, pluginBinaryPrefix)
	if name == "" {
		return "", false
	}
	return name, true
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}
