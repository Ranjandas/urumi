//go:build !windows

package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	dockerMu     sync.Mutex
	dockerFound  string
	dockerHostIs string
)

// dockerSocket finds Docker's socket the way the docker command would, outside the sandbox: from
// DOCKER_HOST, then the current Docker context, then the usual place. It returns the socket's real path,
// and the DOCKER_HOST that reaches it.
func dockerSocket() (string, string, error) {
	dockerMu.Lock()
	defer dockerMu.Unlock()
	if dockerFound != "" {
		return dockerFound, dockerHostIs, nil
	}
	host := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if host == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output(); err == nil {
			host = strings.TrimSpace(string(out))
		}
	}
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	path, ok := strings.CutPrefix(host, "unix://")
	if !ok || !filepath.IsAbs(path) {
		return "", "", fmt.Errorf("this scenario needs Docker, and the sandbox can give it Docker only through a Unix socket, but Docker is at %s", host)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", fmt.Errorf("this scenario needs Docker, but Docker's socket %s isn't there. Start Docker and try again", path)
	}
	dockerFound, dockerHostIs = real, "unix://"+real
	return dockerFound, dockerHostIs, nil
}

// prepareDocker lets commands use Docker: it finds the socket, and lets them run the person's docker
// plugins, such as compose. The plugins live in the person's ~/.docker, which the sandbox hides, so each
// one is linked into the session home's .docker/cli-plugins, and the program it points at may be read.
func dockerUnsupported() error { return nil }

func prepareDocker(r *resolved) error {
	var err error
	if r.DockerSocket, r.DockerHost, err = dockerSocket(); err != nil {
		return err
	}
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		dir = filepath.Join(r.RealHome, ".docker")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "cli-plugins"))
	links := filepath.Join(r.Home, ".docker", "cli-plugins")
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "docker-") {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(dir, "cli-plugins", e.Name()))
		if err != nil {
			continue
		}
		if fi, err := os.Stat(real); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if err := os.MkdirAll(links, 0o700); err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		link := filepath.Join(links, e.Name())
		if cur, err := os.Readlink(link); err != nil || cur != real {
			_ = os.Remove(link)
			if err := os.Symlink(real, link); err != nil {
				return fmt.Errorf("sandbox: link the docker plugin %s: %w", e.Name(), err)
			}
		}
		r.Read = append(r.Read, real)
	}
	return nil
}
