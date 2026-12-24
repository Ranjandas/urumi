package driver

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/driver"
)

var labEnv = map[string]string{
	"VAULT_TOKEN":        "hvs.SECRET",
	"MULTI_LINE":         "first SECRET\nsecond = \"quoted\"",
	"EMPTY":              "",
	"PATH":               "/lab/SECRET:/usr/bin:/bin",
	"DOCKER_HOST":        "tcp://SECRET.example:1",
	"DOCKER_AUTH_CONFIG": " {\"SECRET\": \"a=b #c\"} ",
	"https_proxy":        "http://me:SECRET@proxy.example",
}

func containerTarget(name string) driver.TargetEndpoint {
	return driver.TargetEndpoint{ID: "t", Metadata: map[string]any{"containerName": name}}
}

// Other users of the computer can read a program's arguments, so no value may be in them.
func TestContainerEnvStaysOutOfDockerArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	bin, tmp := t.TempDir(), t.TempDir()
	shim := `#!/bin/sh
echo "ARGS $*"
echo "TOKEN $VAULT_TOKEN"
echo "HOST ${DOCKER_HOST:-none}"
while [ $# -gt 0 ]; do
  if [ "$1" = --env-file ]; then ls -l "$2"; cat "$2"; fi
  shift
done
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("TMPDIR", tmp)
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("TERM", "xterm-ghostty")

	drv := NewComposeDriver(t.TempDir())
	check := func(t *testing.T, out string) {
		t.Helper()
		args, rest, _ := strings.Cut(out, "\n")
		if !strings.HasPrefix(args, "ARGS exec") || strings.Contains(args, "SECRET") {
			t.Errorf("docker's arguments have a value in them: %s", args)
		}
		for _, want := range []string{"TOKEN hvs.SECRET", "HOST none", "-rw-------", "DOCKER_HOST=tcp://SECRET.example:1"} {
			if !strings.Contains(rest, want) {
				t.Errorf("no %q in:\n%s", want, rest)
			}
		}
		if left, _ := os.ReadDir(tmp); len(left) != 0 {
			t.Errorf("left %v behind", left)
		}
	}

	res, err := drv.Exec(context.Background(), containerTarget("c"), driver.ExecRequest{Cmd: "true", Env: labEnv})
	if err != nil {
		t.Fatal(err)
	}
	check(t, res.Stdout)

	sess, err := drv.OpenPTY(context.Background(), containerTarget("c"), driver.PTYOptions{Env: labEnv, Cols: 1000})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(sess)
	_ = sess.Close()
	for range 100 {
		if left, _ := os.ReadDir(tmp); len(left) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	outStr := strings.ReplaceAll(string(out), "\r\n", "\n")
	check(t, outStr)
	if !strings.Contains(outStr, "TERM=xterm-256color") {
		t.Errorf("expected TERM=xterm-256color in docker exec PTY env file, got:\n%s", outStr)
	}

	if _, err := NewDockerExecEnv(map[string]string{"PATH": "a\nb"}); err == nil {
		t.Error("a docker variable with two lines was accepted; an env file can't hold it")
	}
}

func TestContainerEnvReachesTheContainer(t *testing.T) {
	requireDocker(t)
	docker(t, "pull", "-q", "busybox:1.37") // or docker run prints the download before the ID
	id := docker(t, "run", "-d", "--rm", "busybox:1.37", "sleep", "60")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() })

	drv := NewComposeDriver(t.TempDir())
	for name, want := range labEnv {
		res, err := drv.Exec(context.Background(), containerTarget(id), driver.ExecRequest{Cmd: "/bin/printenv", Args: []string{name}, Env: labEnv})
		if err != nil {
			t.Fatal(err)
		}
		if res.Stdout != want+"\n" {
			t.Errorf("%s is %q in the container, want %q (%s)", name, res.Stdout, want, res.Stderr)
		}
	}
}
