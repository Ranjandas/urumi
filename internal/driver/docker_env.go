package driver

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/pkg/driver"
)

// DockerExecEnv holds the environment for a command that docker exec runs in a container. The values
// never go in docker's arguments, because other users of the computer can read those with ps.
type DockerExecEnv struct {
	flags []string
	env   map[string]string
	file  string
}

// NewDockerExecEnv prepares env. Call Close when docker has ended.
func NewDockerExecEnv(env map[string]string) (*DockerExecEnv, error) {
	e := &DockerExecEnv{env: map[string]string{}}
	var lines strings.Builder
	for _, name := range sortedKeys(env) {
		if !changesDocker(name) {
			// With only a name, docker copies the value from its own environment.
			e.flags = append(e.flags, "-e", name)
			e.env[name] = env[name]
			continue
		}
		if strings.ContainsAny(env[name], "\r\n") {
			return nil, fmt.Errorf("the environment variable %s can't have more than one line in a container lab", name)
		}
		fmt.Fprintf(&lines, "%s=%s\n", name, env[name])
	}
	if lines.Len() > 0 {
		// CreateTemp makes a file that only this user can read.
		f, err := os.CreateTemp("", "urumi-env-*")
		if err != nil {
			return nil, err
		}
		e.file = f.Name()
		e.flags = append(e.flags, "--env-file", e.file)
		_, err = f.WriteString(lines.String())
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			e.Close()
			return nil, err
		}
	}
	return e, nil
}

// Flags returns the flags for docker exec.
func (e *DockerExecEnv) Flags() []string { return e.flags }

// Apply gives cmd, which runs docker, the values that Flags names.
func (e *DockerExecEnv) Apply(cmd *exec.Cmd) {
	if len(e.env) > 0 {
		cmd.Env = driver.BuildEnv(cmd.Environ(), nil, e.env)
	}
}

// Close removes what NewDockerExecEnv made. It is safe to call more than once.
func (e *DockerExecEnv) Close() {
	if e.file != "" {
		_ = os.Remove(e.file)
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// changesDocker reports whether a variable could change how the docker command itself runs. A lab's
// PATH or DOCKER_HOST is meant for the container only.
func changesDocker(name string) bool {
	name = strings.ToUpper(name)
	for _, prefix := range []string{"DOCKER_", "LD_", "DYLD_", "OTEL_", "XDG_", "SSH_", "SSL_CERT_", "LC_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	switch name {
	case "PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "LANG", "NO_COLOR", "TMPDIR", "TMP", "TEMP",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
		"GODEBUG", "GOMAXPROCS", "GOMEMLIMIT", "GOGC", "GOTRACEBACK",
		"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "PROGRAMFILES",
		"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT":
		return true
	}
	return false
}
