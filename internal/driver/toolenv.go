package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
)

// systemEnvVars are the variables that docker, terraform and tofu need to start and to find their
// own settings. Most matter only on Windows.
var systemEnvVars = []string{
	"PATH", "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT", "TEMP", "TMP",
	"APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "PROGRAMFILES", "USERNAME",
}

// toolEnv builds the environment of a tool that runs on the host for a session. With a clean
// environment it holds only the session's variables and those the tool needs: systemEnvVars, names
// and anything starting with one of prefixes. The host's values win for these, so that a pack
// cannot point the tool elsewhere by accident.
func toolEnv(session driver.SessionContext, names, prefixes []string) map[string]string {
	host := os.Environ()
	var base []string
	if !session.CleanEnv {
		base = host
	}
	env := driver.BuildEnvMap(base, nil, session.Env)
	for _, kv := range host {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			continue
		}
		if containsFold(systemEnvVars, name) || containsFold(names, name) || hasPrefixFold(prefixes, name) {
			env[name] = value
		}
	}
	return env
}

func containsFold(list []string, name string) bool {
	for _, item := range list {
		if strings.EqualFold(item, name) {
			return true
		}
	}
	return false
}

func hasPrefixFold(prefixes []string, name string) bool {
	for _, prefix := range prefixes {
		if len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
			return true
		}
	}
	return false
}

// dockerEnv keeps docker's own settings, so contexts, OrbStack, Colima and rootless Docker work. Of the
// person's other variables, docker gets only extra: a Compose file can pass any variable that docker has to
// a container, so the person is told which ones it uses.
func dockerEnv(session driver.SessionContext, extra ...string) []string {
	names := append([]string{"HOME", "USERPROFILE", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME"}, extra...)
	if strings.HasPrefix(os.Getenv("DOCKER_HOST"), "ssh://") {
		names = append(names, "SSH_AUTH_SOCK")
	}
	session.CleanEnv = true
	return driver.BuildEnv(nil, nil, toolEnv(session, names, []string{"DOCKER_", "BUILDKIT_", "BUILDX_"}))
}

// composeEnvNames are the variables that the person was told the lab's Compose file uses.
func composeEnvNames(ctx context.Context) []string {
	if p, ok := sandbox.FromContext(ctx); ok && p.Allow.Checks != nil {
		return p.Allow.Checks.ComposeEnv
	}
	return nil
}

// InstanceID identifies an Urumi data folder. Labs are labelled with it, so that each installation
// only cleans up its own.
func InstanceID(dataDir string) string {
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	if resolved, err := filepath.EvalSymlinks(dataDir); err == nil {
		dataDir = resolved
	}
	sum := sha256.Sum256([]byte(dataDir))
	return hex.EncodeToString(sum[:8])
}
