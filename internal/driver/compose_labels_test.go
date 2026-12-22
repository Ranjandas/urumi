package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestLabelOverrideSkipsExternalResources(t *testing.T) {
	raw, err := labelOverride([]byte(`{
		"services": {"web": {"image": "nginx"}},
		"networks": {"default": {"name": "x"}, "shared": {"external": true}},
		"volumes": {"data": null}
	}`), map[string]string{labelSession: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"networks":{"default":{"labels":{"urumi.session":"s1"}}},"services":{"web":{"labels":{"urumi.session":"s1"}}},"volumes":{"data":{"labels":{"urumi.session":"s1"}}}}`
	if string(raw) != want {
		t.Fatalf("labelOverride = %s\nwant %s", raw, want)
	}
}

func requireDocker(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker daemon not available locally; verified in GitHub Actions CI")
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestComposeLabIsolationLive(t *testing.T) {
	requireDocker(t)
	t.Setenv("URUMI_TEST_SECRET", "host-secret")
	ctx := context.Background()

	const compose = `services:
  web:
    build: .
    command: ["sleep", "600"]
    init: true
    environment:
      LEAK: "${URUMI_TEST_SECRET:-}"
    volumes: ["data:/data"]
volumes:
  data: {}
`
	pack := t.TempDir()
	for name, body := range map[string]string{"compose.yaml": compose, "Dockerfile": "FROM alpine:3.20\nRUN echo lab > /lab\n"} {
		if err := os.WriteFile(filepath.Join(pack, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Another project that only looks like one of ours.
	const foreign = "urumi-forge-test"
	docker(t, "compose", "-p", foreign, "-f", filepath.Join(pack, "compose.yaml"), "up", "-d")
	t.Cleanup(func() {
		docker(t, "compose", "-p", foreign, "-f", filepath.Join(pack, "compose.yaml"), "down", "-v", "--rmi", "local", "-t", "1")
	})

	d, other := NewComposeDriver(t.TempDir()), NewComposeDriver(t.TempDir())
	sess := driver.SessionContext{SessionID: "labels-test", PackDir: pack, CleanEnv: true}
	var log []string
	res, err := d.Provision(ctx, sess, driver.DriverConfig{
		Config:  map[string]any{"file": "compose.yaml"},
		Targets: []schema.TargetSpec{{ID: "web", Transport: schema.TransportSpec{Type: "docker-exec", Service: "web"}}},
	}, func(line string) { log = append(log, line) })
	if err != nil {
		t.Fatalf("Provision: %v\n%s", err, strings.Join(log, "\n"))
	}
	t.Cleanup(func() { _ = d.Teardown(context.Background(), sess, nil) })
	if len(log) < 3 {
		t.Errorf("want the output of docker compose in the log, got %q", log)
	}

	found, err := d.DiscoverOrphans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, res := range found {
		if strings.Contains(res.Name, foreign) {
			t.Errorf("found a project that is not ours: %+v", res)
		}
		if res.SessionID == sess.SessionID {
			kinds[res.Kind]++
		}
	}
	if kinds["container"] != 1 || kinds["volume"] != 1 || kinds["network"] != 1 {
		t.Errorf("labelled resources = %v, want one of each kind", kinds)
	}
	theirs, err := other.DiscoverOrphans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range theirs {
		if res.SessionID == sess.SessionID {
			t.Errorf("another data folder lists our lab: %+v", res)
		}
	}

	env, err := d.Exec(ctx, res.Targets["web"], driver.ExecRequest{Cmd: "sh", Args: []string{"-c", "echo leak=$LEAK"}})
	if err != nil || strings.TrimSpace(env.Stdout) != "leak=" {
		t.Errorf("a clean environment passed a host variable to compose: %+v err=%v", env, err)
	}

	testContainerFS(t, res.Targets["web"], d)

	if err := os.Remove(filepath.Join(pack, "compose.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := d.Teardown(ctx, sess, nil); err != nil {
		t.Fatalf("Teardown without the pack's compose file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pack, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	project := ComposeProjectName(sess.SessionID)
	for _, args := range [][]string{
		{"ps", "-aq", "--filter", "label=com.docker.compose.project=" + project},
		{"volume", "ls", "-q", "--filter", "label=com.docker.compose.project=" + project},
		{"network", "ls", "-q", "--filter", "label=com.docker.compose.project=" + project},
		{"images", "-q", project + "-web"},
	} {
		if left := docker(t, args...); left != "" {
			t.Errorf("teardown left %v: %s", args, left)
		}
	}
	if got := docker(t, "ps", "-q", "--filter", "label=com.docker.compose.project="+foreign); got == "" {
		t.Error("teardown stopped the other project")
	}
}

func testContainerFS(t *testing.T, target driver.TargetEndpoint, d *ComposeDriver) {
	t.Helper()
	ctx := context.Background()
	target.Capabilities.Editor = &schema.EditorSpec{Enabled: true, RootPath: "/work dir"}
	fs, err := d.FileSystem(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"$(touch pwned)", "`id`", `it's "quoted"`, "a;b&c", "$HOME"} {
		data := []byte{0xff, 0xfe, 0, 1, '\n'}
		if err := fs.WriteFile(ctx, name, data, 0o600); err != nil {
			t.Fatalf("write %q: %v", name, err)
		}
		if got, err := fs.ReadFile(ctx, name); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("read %q = %v err=%v", name, got, err)
		}
	}
	entries, err := fs.List(ctx, ".")
	if err != nil || len(entries) != 5 {
		t.Fatalf("a file name ran as a command: %+v err=%v", entries, err)
	}
	big := bytes.Repeat([]byte("0123456789abcde\n"), 1<<16)
	if err := fs.WriteFile(ctx, "big.txt", big, 0o644); err != nil {
		t.Fatalf("write 1 MB: %v", err)
	}
	if got, err := fs.ReadFile(ctx, "big.txt"); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("1 MB file came back with %d bytes, err=%v", len(got), err)
	}
}

func TestToolEnv(t *testing.T) {
	t.Setenv("URUMI_TEST_SECRET", "host-secret")
	t.Setenv("URUMI_TEST_TOLD", "told-value")
	t.Setenv("DOCKER_CONTEXT", "colima")
	for _, clean := range []bool{false, true} {
		session := driver.SessionContext{CleanEnv: clean, Env: map[string]string{"LAB": "1"}}
		raw, _ := json.Marshal(toolEnv(session, nil, nil))
		if got := strings.Contains(string(raw), "host-secret"); got == clean {
			t.Errorf("clean %v: the tool has the host's variables: %v", clean, got)
		}

		// A Compose file can hand any variable docker has to a container.
		ctx := sandbox.WithPolicy(context.Background(), sandbox.Policy{Allow: sandbox.Permissions{
			Checks: &sandbox.CheckAccess{ComposeEnv: []string{"URUMI_TEST_TOLD"}},
		}})
		raw, _ = json.Marshal(dockerEnv(session, composeEnvNames(ctx)...))
		got := string(raw)
		if strings.Contains(got, "host-secret") {
			t.Errorf("clean %v: docker has a variable that people weren't told about", clean)
		}
		for _, want := range []string{"LAB=1", "DOCKER_CONTEXT=colima", "PATH=", "URUMI_TEST_TOLD=told-value"} {
			if !strings.Contains(got, want) {
				t.Errorf("clean %v: docker lacks %s", clean, want)
			}
		}
	}
}
