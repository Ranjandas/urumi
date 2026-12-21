package grader

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

type fakeEnvTargetDriver struct {
	files map[string][]byte
}

func (f *fakeEnvTargetDriver) Metadata(context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{Name: "fake-env", Version: "0.1.0", Builtin: true}, nil
}
func (f *fakeEnvTargetDriver) Preflight(context.Context, driver.DriverConfig) ([]driver.PreflightResult, error) {
	return nil, nil
}
func (f *fakeEnvTargetDriver) Provision(context.Context, driver.SessionContext, driver.DriverConfig, driver.LogSink) (*driver.ProvisionResult, error) {
	return &driver.ProvisionResult{}, nil
}
func (f *fakeEnvTargetDriver) Status(context.Context, driver.SessionContext) (*driver.EnvironmentStatus, error) {
	return &driver.EnvironmentStatus{}, nil
}
func (f *fakeEnvTargetDriver) Targets(context.Context, driver.SessionContext) ([]driver.TargetEndpoint, error) {
	return nil, nil
}
func (f *fakeEnvTargetDriver) Exec(_ context.Context, _ driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	if len(req.Args) > 0 && strings.Contains(req.Args[len(req.Args)-1], "FAIL_CMD") {
		return &driver.ExecResult{ExitCode: 1, Stderr: "target cmd error"}, nil
	}
	return &driver.ExecResult{
		ExitCode: 0,
		Stdout:   `{"token":"target-cmd-secret-999"}`,
	}, nil
}
func (f *fakeEnvTargetDriver) OpenPTY(context.Context, driver.TargetEndpoint, driver.PTYOptions) (driver.PTYSession, error) {
	return nil, io.EOF
}
func (f *fakeEnvTargetDriver) FileSystem(context.Context, driver.TargetEndpoint) (driver.TargetFS, error) {
	return &fakeTargetFS{files: f.files}, nil
}
func (f *fakeEnvTargetDriver) Teardown(context.Context, driver.SessionContext, driver.LogSink) error {
	return nil
}
func (f *fakeEnvTargetDriver) DiscoverOrphans(context.Context) ([]driver.OrphanResource, error) {
	return nil, nil
}

type fakeTargetFS struct {
	files map[string][]byte
}

func (fs *fakeTargetFS) List(context.Context, string) ([]driver.FileEntry, error) {
	return nil, nil
}
func (fs *fakeTargetFS) Stat(_ context.Context, p string) (*driver.FileStat, error) {
	b, ok := fs.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &driver.FileStat{Path: p, Size: int64(len(b))}, nil
}
func (fs *fakeTargetFS) ReadFile(_ context.Context, p string) ([]byte, error) {
	b, ok := fs.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return b, nil
}
func (fs *fakeTargetFS) WriteFile(context.Context, string, []byte, uint32) error { return nil }
func (fs *fakeTargetFS) MkdirAll(context.Context, string) error                  { return nil }

func TestResolveEnvFromAllSourceTypes(t *testing.T) {
	tmp := t.TempDir()
	tokenFile := filepath.Join(tmp, "root.token")
	dotenvFile := filepath.Join(tmp, ".env")
	jsonFile := filepath.Join(tmp, "creds.json")
	yamlFile := filepath.Join(tmp, "creds.yaml")

	if err := os.WriteFile(tokenFile, []byte("file-secret-alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dotenvFile, []byte("# comment\nexport DOTENV_SECRET=\"dotenv-secret-beta\"\nPLAIN_VAR=visible-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonFile, []byte(`{"auth":{"client_token":"json-secret-gamma"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(yamlFile, []byte("service:\n  apiKey: yaml-secret-delta\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("URUMI_HOST_TOKEN_TEST", "host-secret-epsilon")

	fakeDrv := &fakeEnvTargetDriver{
		files: map[string][]byte{
			"/etc/urumi/target-secret": []byte("target-file-secret-zeta\n"),
		},
	}
	targets := map[string]driver.TargetEndpoint{
		"node1": {ID: "node1", Host: "127.0.0.1", Transport: schema.TransportSpec{Type: "docker-exec"}},
	}

	falseVal := false
	scrubber := NewScrubber()
	rc := engine.RuntimeContext{
		Outputs: map[string]any{"workdir": tmp},
	}

	sources := []schema.EnvSource{
		{Type: "host_env", Names: []string{"URUMI_HOST_TOKEN_TEST"}, As: "HOST_SECRET"},
		{Type: "file", Where: "host", Path: tokenFile, As: "FILE_SECRET"},
		{Type: "file", Where: "target", Target: "node1", Path: "/etc/urumi/target-secret", As: "TARGET_FILE_SECRET"},
		{Type: "dotenv", Where: "host", Path: dotenvFile, Secret: &falseVal},
		{Type: "json", Where: "host", Path: jsonFile, Extract: map[string]string{"JSON_SECRET": "auth.client_token"}},
		{Type: "yaml", Where: "host", Path: yamlFile, Extract: map[string]string{"YAML_SECRET": "service.apiKey"}},
		{Type: "command", Where: "host", Cmd: "printf '{\"token\":\"host-cmd-secret-eta\"}'", Extract: map[string]string{"CMD_SECRET": "token"}},
		{Type: "command", Where: "target", Target: "node1", Cmd: "cat /run/creds.json", Extract: map[string]string{"TARGET_CMD_SECRET": "token"}},
		{Type: "file", Where: "host", Path: filepath.Join(tmp, "optional-missing.txt"), As: "OPT_VAR", Optional: true},
	}

	got, err := ResolveEnvFrom(context.Background(), sources, rc, nil, fakeDrv, targets, scrubber)
	if err != nil {
		t.Fatalf("ResolveEnvFrom failed: %v", err)
	}

	want := map[string]string{
		"HOST_SECRET":        "host-secret-epsilon",
		"FILE_SECRET":        "file-secret-alpha",
		"TARGET_FILE_SECRET": "target-file-secret-zeta",
		"DOTENV_SECRET":      "dotenv-secret-beta",
		"PLAIN_VAR":          "visible-value",
		"JSON_SECRET":        "json-secret-gamma",
		"YAML_SECRET":        "yaml-secret-delta",
		"CMD_SECRET":         "host-cmd-secret-eta",
		"TARGET_CMD_SECRET":  "target-cmd-secret-999",
	}
	for k, w := range want {
		if got[k] != w {
			t.Fatalf("env[%s] = %q, want %q", k, got[k], w)
		}
	}

	// Secret=true values must be scrubbed; secret=false values remain intact.
	sample := strings.Join([]string{
		got["HOST_SECRET"],
		got["FILE_SECRET"],
		got["TARGET_FILE_SECRET"],
		got["JSON_SECRET"],
		got["YAML_SECRET"],
		got["CMD_SECRET"],
		got["TARGET_CMD_SECRET"],
		got["PLAIN_VAR"],
	}, " ")
	scrubbed := scrubber.ScrubString(sample)
	for _, sec := range []string{
		"host-secret-epsilon",
		"file-secret-alpha",
		"target-file-secret-zeta",
		"json-secret-gamma",
		"yaml-secret-delta",
		"host-cmd-secret-eta",
		"target-cmd-secret-999",
	} {
		if strings.Contains(scrubbed, sec) {
			t.Fatalf("expected secret %q to be scrubbed, got %q", sec, scrubbed)
		}
	}
	if !strings.Contains(scrubbed, "visible-value") {
		t.Fatalf("expected secret=false value to stay unredacted, got %q", scrubbed)
	}
}

func TestEnvFromPrecedenceMissingCredsAndScrubbedReport(t *testing.T) {
	tmp := t.TempDir()
	scenarioSecFile := filepath.Join(tmp, "scenario.sec")
	qSecFile := filepath.Join(tmp, "question.sec")
	chkSecFile := filepath.Join(tmp, "check.sec")
	sourceEnvFile := filepath.Join(tmp, "profile.sh")
	publicFile := filepath.Join(tmp, "public.txt")

	_ = os.WriteFile(scenarioSecFile, []byte("scenario-secret-1111"), 0o600)
	_ = os.WriteFile(qSecFile, []byte("question-secret-2222"), 0o600)
	_ = os.WriteFile(chkSecFile, []byte("check-secret-3333"), 0o600)
	_ = os.WriteFile(sourceEnvFile, []byte("SOURCED_FLAG=sourced-ok\n"), 0o600)
	_ = os.WriteFile(publicFile, []byte("public-nonsecret-ok"), 0o600)

	falseVal := false
	pack := &schema.Scenario{
		Metadata: schema.Metadata{ID: "env-prec", Title: "Env Precedence Pack"},
		Settings: schema.Settings{Duration: "30m", PassingScore: 70},
		Domains:  []schema.Domain{{ID: "sec", Title: "Security"}},
		Grading: &schema.GradingConfig{
			EnvFrom: []schema.EnvSource{
				{Type: "file", Where: "host", Path: scenarioSecFile, As: "SHARED_TOKEN"},
				{Type: "file", Where: "host", Path: scenarioSecFile, As: "EXAM_ONLY_TOKEN"},
				{Type: "file", Where: "host", Path: publicFile, As: "PUBLIC_INFO", Secret: &falseVal},
			},
		},
		Questions: []schema.Question{
			{
				ID:     "q1-prec",
				Type:   "lab",
				Domain: "sec",
				Title:  "Precedence and Scrubbing",
				Weight: 60,
				Answer: &schema.AnswerSpec{
					Explanation: "Token was check-secret-3333 for reference",
				},
				Grading: &schema.QuestionGrading{
					EnvFrom: []schema.EnvSource{
						{Type: "file", Where: "host", Path: qSecFile, As: "SHARED_TOKEN"},
						{Type: "file", Where: "host", Path: qSecFile, As: "Q_ONLY_TOKEN"},
					},
					Checks: []schema.CheckSpec{
						{
							ID:          "chk-override-pass",
							Description: "Check overrides question & scenario env and sources files",
							Weight:      60,
							Probe:       "command",
							Where:       "host",
							SourceFiles: []string{sourceEnvFile, filepath.Join(tmp, "nonexistent.sh")},
							LoginShell:  true,
							EnvFrom: []schema.EnvSource{
								{Type: "file", Where: "host", Path: chkSecFile, As: "SHARED_TOKEN"},
							},
							Cmd: `printf "%s|%s|%s|%s|%s" "$SHARED_TOKEN" "$EXAM_ONLY_TOKEN" "$Q_ONLY_TOKEN" "$SOURCED_FLAG" "$PUBLIC_INFO"`,
							Assert: map[string]any{
								"exit_code": 0,
								"stdout": map[string]any{
									"eq": "check-secret-3333|scenario-secret-1111|question-secret-2222|sourced-ok|public-nonsecret-ok",
								},
							},
						},
						{
							ID:          "chk-leak-fail",
							Description: "Failing check mentioning check-secret-3333 is scrubbed",
							Weight:      40,
							Probe:       "command",
							Where:       "host",
							Cmd:         `echo "FAIL check-secret-3333"; exit 1`,
							Assert:      map[string]any{"exit_code": 0},
						},
					},
				},
			},
			{
				ID:     "q2-missing-req",
				Type:   "lab",
				Domain: "sec",
				Title:  "Missing required credential fails gracefully",
				Weight: 40,
				Grading: &schema.QuestionGrading{
					EnvFrom: []schema.EnvSource{
						{Type: "file", Where: "host", Path: filepath.Join(tmp, "does-not-exist.token"), As: "REQ_MISSING"},
					},
					Checks: []schema.CheckSpec{
						{
							ID:     "chk-never-runs",
							Weight: 100,
							Probe:  "command",
							Where:  "host",
							Cmd:    "echo ok",
							Assert: map[string]any{"exit_code": 0},
						},
					},
				},
			},
		},
	}

	rep := Grade(context.Background(), Options{
		SessionID: "sess-envfrom-test",
		PackDir:   tmp,
		Mode:      "strict",
		Pack:      pack,
	})

	if len(rep.Questions) != 2 {
		t.Fatalf("expected 2 question results, got %d", len(rep.Questions))
	}
	if !rep.Questions[0].Checks[0].Passed {
		t.Fatalf("expected chk-override-pass to pass, got %+v", rep.Questions[0].Checks[0])
	}
	if rep.Questions[0].Checks[1].Passed {
		t.Fatalf("expected chk-leak-fail to fail")
	}
	if rep.Questions[1].Passed || !strings.Contains(rep.Questions[1].Checks[0].Error, "not found") {
		t.Fatalf("expected graceful missing credential failure on q2, got %+v", rep.Questions[1].Checks[0])
	}
	if rep.Questions[1].Checks[0].Status != CheckStatusError || !rep.Questions[1].Incomplete || !rep.Incomplete || rep.ErrorCount != 1 {
		t.Fatalf("expected q2 missing credential to mark error/incomplete, got q2=%+v rep=(incomplete=%v errors=%d)", rep.Questions[1], rep.Incomplete, rep.ErrorCount)
	}
	if rep.Questions[0].Checks[1].Status != CheckStatusFailed {
		t.Fatalf("expected chk-leak-fail Status=failed, got %q", rep.Questions[0].Checks[1].Status)
	}

	rawJSON, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	repText := string(rawJSON)

	for _, secret := range []string{"scenario-secret-1111", "question-secret-2222", "check-secret-3333"} {
		if strings.Contains(repText, secret) {
			t.Fatalf("serialized Report leaked secret %q: %s", secret, repText)
		}
	}
	if !strings.Contains(repText, RedactedPlaceholder) {
		t.Fatalf("expected [REDACTED] placeholder in Report: %s", repText)
	}
	if !strings.Contains(repText, "public-nonsecret-ok") {
		t.Fatalf("expected non-secret env var to stay visible in Report")
	}
}
