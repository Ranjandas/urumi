package grader

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	intdriver "github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestParsersAllFormats(t *testing.T) {
	if _, err := ParseContent("json", `{"k":"v","n":3}`); err != nil {
		t.Fatalf("json parse: %v", err)
	}
	if v, err := ParseContent("yaml", "items:\n  - a\n  - b\n"); err != nil || v == nil {
		t.Fatalf("yaml parse: %v", err)
	}
	if v, err := ParseContent("toml", "title = \"urumi\"\n[server]\nport = 8080\n"); err != nil {
		t.Fatalf("toml parse: %v", err)
	} else if m, _ := v.(map[string]any); m["title"] != "urumi" {
		t.Fatalf("unexpected toml map: %+v", v)
	}

	hclRaw := `
variable "region" {
  default = "us-east-1"
}
resource "aws_s3_bucket" "audit" {
  bucket = "urumi-audit"
  force_destroy = true
}
`
	hclParsed, err := ParseContent("hcl", hclRaw)
	if err != nil {
		t.Fatalf("hcl parse: %v", err)
	}
	if val, ok := resolveField(hclParsed, "$.resource.aws_s3_bucket.audit.bucket"); !ok || val != "urumi-audit" {
		t.Fatalf("expected hcl bucket 'urumi-audit', got ok=%v val=%v (%+v)", ok, val, hclParsed)
	}

	iniParsed, err := ParseContent("ini", "# comment\n[vault]\naddress = http://127.0.0.1:8200\n")
	if err != nil {
		t.Fatalf("ini parse: %v", err)
	}
	if val, ok := resolveField(iniParsed, "vault.address"); !ok || val != "http://127.0.0.1:8200" {
		t.Fatalf("unexpected ini value: %v", val)
	}

	linesParsed, err := ParseContent("lines", "alpha\nbeta\ngamma\n")
	if err != nil {
		t.Fatalf("lines parse: %v", err)
	}
	if arr, ok := linesParsed.([]any); !ok || len(arr) != 3 {
		t.Fatalf("unexpected lines slice: %#v", linesParsed)
	}
}

func TestMatchersCombinatorsJSONPathAndCEL(t *testing.T) {
	data := map[string]any{
		"status": 200,
		"stdout": "cluster ready: 3 nodes",
		"tags":   []any{"vault", "raft", "tls"},
		"counts": []any{10, 15, 20},
		"nested": map[string]any{
			"meta": map[string]any{"healthy": true, "replicas": 3},
		},
	}

	assertMap := map[string]any{
		"status": map[string]any{"eq": 200, "neq": 500, "gte": 200, "lt": 300, "between": []any{100, 299}, "in": []any{200, 201}},
		"stdout": map[string]any{"contains": "ready", "not_contains": "ERROR", "starts_with": "cluster", "ends_with": "nodes", "matches": `ready: \d+`},
		"tags":   map[string]any{"empty": false, "length": map[string]any{"eq": 3}, "contains": "raft", "some": map[string]any{"eq": "tls"}},
		"counts": map[string]any{"every": map[string]any{"gte": 10}},
		"nested": map[string]any{
			"has_key":  "meta",
			"jsonpath": map[string]any{"$.meta.replicas": map[string]any{"gt": 1}},
		},
		"all_of": []any{
			map[string]any{"$.nested.meta.healthy": true},
			map[string]any{"status": map[string]any{"not_in": []any{400, 404}}},
		},
		"any_of": []any{
			map[string]any{"status": 500},
			map[string]any{"status": 200},
		},
		"not": map[string]any{"stdout": map[string]any{"contains": "panic"}},
		"cel": `status == 200 && size(tags) == 3 && nested.meta.healthy == true`,
	}

	ok, exp, got, err := EvaluateAssertions(data, assertMap)
	if err != nil || !ok {
		t.Fatalf("expected all matchers to pass, got ok=%v err=%v exp=%q got=%q", ok, err, exp, got)
	}

	// Failing CEL assertion
	ok, _, _, err = EvaluateAssertions(data, map[string]any{"cel": `status == 500`})
	if err != nil || ok {
		t.Fatalf("expected cel status==500 to fail cleanly, got ok=%v err=%v", ok, err)
	}
}

func TestUniversalProbesAndPartialCreditScenarioGrading(t *testing.T) {
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Write HCL file, source script, and custom JSON script.
	tfContent := "resource \"null_resource\" \"ok\" {\n  triggers = { env = \"prod\" }\n}\n"
	tfPath := filepath.Join(workDir, "main.tf")
	if err := os.WriteFile(tfPath, []byte(tfContent), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(tfContent))
	expectedSHA := hex.EncodeToString(sum[:])

	envScript := filepath.Join(workDir, "env.sh")
	_ = os.WriteFile(envScript, []byte("export URUMI_TEST_TOKEN='tok-42'\n"), 0o644)

	graderScript := filepath.Join(tmp, "custom-grade.sh")
	_ = os.WriteFile(graderScript, []byte("#!/bin/sh\nprintf '{\"passed\":true,\"score\":10,\"maxScore\":10,\"message\":\"verified\"}\n'\n"), 0o755)

	// Start HTTP test server & ephemeral TCP port.
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"initialized":true,"sealed":false}`)
	}))
	defer httpSrv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	tcpPort := ln.Addr().(*net.TCPAddr).Port

	targetEP := driver.TargetEndpoint{
		ID:   "local",
		Host: "127.0.0.1",
		Transport: schema.TransportSpec{
			Type:  "local-pty",
			Shell: []string{"/bin/sh"},
		},
		Capabilities: schema.TargetCapabilities{
			Editor: &schema.EditorSpec{Enabled: true, RootPath: tmp},
		},
	}

	pack := &schema.Scenario{
		Metadata: schema.Metadata{ID: "grade-pack", Title: "Grading Verification", Version: "1.0.0"},
		Settings: schema.Settings{Duration: "30m", PassingScore: 70},
		Domains: []schema.Domain{
			{ID: "infra", Title: "Infrastructure"},
			{ID: "theory", Title: "Theory"},
		},
		Questions: []schema.Question{
			{
				ID:     "q-lab",
				Type:   "lab",
				Domain: "infra",
				Title:  "Provision & Probe",
				Weight: 60,
				Target: "local",
				Grading: &schema.QuestionGrading{
					Checks: []schema.CheckSpec{
						{
							ID:     "file-hcl",
							Weight: 20,
							Probe:  "file",
							Path:   "${{ .outputs.work }}/main.tf",
							Parse:  "hcl",
							Assert: map[string]any{
								"exists": true,
								"sha256": expectedSHA,
								"$.content.resource.null_resource.ok.triggers.env": "prod",
							},
						},
						{
							ID:          "cmd-source",
							Weight:      10,
							Probe:       "command",
							Where:       "host",
							Workdir:     "${{ .outputs.work }}",
							SourceFiles: []string{"./env.sh"},
							Cmd:         `printf '%s' "$URUMI_TEST_TOKEN"`,
							Assert: map[string]any{
								"exit_code": 0,
								"stdout":    "tok-42",
							},
						},
						{
							ID:     "http-vault",
							Weight: 10,
							Probe:  "http",
							URL:    httpSrv.URL,
							Parse:  "json",
							Assert: map[string]any{
								"status":               200,
								"body.initialized":     true,
								"body.sealed":          false,
								"headers.content-type": map[string]any{"contains": "application/json"},
							},
						},
						{
							ID:     "port-open",
							Weight: 10,
							Probe:  "port",
							Host:   "127.0.0.1",
							Port:   tcpPort,
							Assert: map[string]any{"listening": true},
						},
						{
							ID:     "script-partial-fail",
							Weight: 10,
							Probe:  "script",
							Where:  "host",
							Run:    "./custom-grade.sh",
						},
					},
				},
			},
			{
				ID:     "q-mcq",
				Type:   "multi_choice",
				Domain: "theory",
				Title:  "Multiple choice",
				Weight: 20,
				Answer: &schema.AnswerSpec{Correct: []string{"a", "c"}},
			},
			{
				ID:     "q-short",
				Type:   "short_answer",
				Domain: "theory",
				Title:  "Short answer",
				Weight: 20,
				Answer: &schema.AnswerSpec{Accepted: []string{"tofu apply"}, CaseSensitive: false},
			},
		},
	}

	rc := engine.RuntimeContext{
		Outputs: map[string]any{"work": workDir},
	}

	drv := intdriver.NewExecDriver()
	report := Grade(context.Background(), Options{
		SessionID: "sess-1",
		PackDir:   tmp,
		Mode:      "strict",
		Pack:      pack,
		Answers: map[string]store.AnswerRecord{
			"q-mcq":   {QuestionID: "q-mcq", Selected: []string{"c", "a"}},
			"q-short": {QuestionID: "q-short", TextAnswer: "  TOFU APPLY "},
		},
		Runtime: rc,
		Driver:  drv,
		Targets: map[string]driver.TargetEndpoint{"local": targetEP},
	})

	if !report.Passed || report.Score != 100 || report.MaxScore != 100 {
		t.Fatalf("expected 100/100 passing report, got %+v", report)
	}

	// Partial credit verification: break port probe (fail 10 out of 60 -> lab earns 50/60).
	pack.Questions[0].Grading.Checks[3].Port = 1
	partial := Grade(context.Background(), Options{
		SessionID: "sess-2",
		PackDir:   tmp,
		Pack:      pack,
		Answers: map[string]store.AnswerRecord{
			"q-mcq":   {QuestionID: "q-mcq", Selected: []string{"a", "c"}},
			"q-short": {QuestionID: "q-short", TextAnswer: "tofu apply"},
		},
		Runtime: rc,
		Driver:  drv,
		Targets: map[string]driver.TargetEndpoint{"local": targetEP},
	})
	if partial.Questions[0].Passed || partial.Questions[0].Score != 50 {
		t.Fatalf("expected partial credit 50/60 on q-lab, got %+v", partial.Questions[0])
	}
	if partial.Score != 90 || !partial.Passed {
		t.Fatalf("expected total 90/100, got %+v", partial)
	}

	// DNS + Env probe quick smoke check
	dnsData, _, err := probeDNS(context.Background(), schema.CheckSpec{Probe: "dns", Name: "localhost", RecordType: "A"})
	if err != nil || dnsData["resolved"] != true {
		t.Fatalf("expected dns localhost A record, got err=%v data=%+v", err, dnsData)
	}
	envData, _, err := probeEnv(context.Background(), schema.CheckSpec{Probe: "env", Where: "host", Name: "URUMI_X"}, gradeExecEnv{Vars: map[string]string{"URUMI_X": "yes"}}, nil, nil)
	if err != nil || envData["exists"] != true || envData["value"] != "yes" {
		t.Fatalf("expected env URUMI_X=yes, got err=%v data=%+v", err, envData)
	}
}

func TestParseHCLNonLiteralAndNestedBlocks(t *testing.T) {
	hclRaw := `
locals {
  prefix = lower(var.env)
}

resource "aws_s3_bucket" "audit" {
  bucket  = var.bucket_name
  env_tag = local.prefix
  vpc_id  = aws_vpc.main.id
  name    = "${var.env}-bucket"
  labels  = merge(var.default_labels, { tier = "prod" })
  subnets = [aws_subnet.a.id, aws_subnet.b.id]

  versioning {
    enabled = var.enable_versioning
  }

  ingress {
    from_port = 443
    cidr      = var.allowed_cidr
  }

  ingress {
    from_port = 8443
    cidr      = local.extra_cidr
  }
}
`
	parsed, err := ParseContent("hcl", hclRaw)
	if err != nil {
		t.Fatalf("parse hcl: %v", err)
	}

	checks := []struct {
		path string
		want string
	}{
		{"$.locals.prefix", "lower(var.env)"},
		{"$.resource.aws_s3_bucket.audit.bucket", "var.bucket_name"},
		{"$.resource.aws_s3_bucket.audit.env_tag", "local.prefix"},
		{"$.resource.aws_s3_bucket.audit.vpc_id", "aws_vpc.main.id"},
		{"$.resource.aws_s3_bucket.audit.name", `"${var.env}-bucket"`},
		{"$.resource.aws_s3_bucket.audit.labels", `merge(var.default_labels, { tier = "prod" })`},
		{"$.resource.aws_s3_bucket.audit.subnets", `[aws_subnet.a.id, aws_subnet.b.id]`},
		{"$.resource.aws_s3_bucket.audit.versioning.enabled", "var.enable_versioning"},
		{"$.resource.aws_s3_bucket.audit.ingress[0].cidr", "var.allowed_cidr"},
		{"$.resource.aws_s3_bucket.audit.ingress[1].cidr", "local.extra_cidr"},
	}
	for _, tc := range checks {
		val, ok := resolveField(parsed, tc.path)
		if !ok {
			t.Fatalf("missing field %s in %+v", tc.path, parsed)
		}
		if fmt.Sprint(val) != tc.want {
			t.Fatalf("%s = %q, want %q", tc.path, val, tc.want)
		}
	}

	// Non-literal expression must not satisfy empty=true.
	ok, _, _, err := EvaluateAssertions(map[string]any{"parsed": parsed}, map[string]any{
		"$.parsed.resource.aws_s3_bucket.audit.bucket": map[string]any{"empty": true},
	})
	if err != nil {
		t.Fatalf("EvaluateAssertions unexpected error: %v", err)
	}
	if ok {
		t.Fatalf("expected empty=true on var.bucket_name to fail")
	}
}

func TestSecretRedactionOrder(t *testing.T) {
	tmp := t.TempDir()
	longSecret := "s3cr3t-ALPHA-BETA-GAMMA-DELTA-1234567890"
	pemSecret := "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEF\nSECRET-LINE-TWO\n-----END PRIVATE KEY-----"

	longSecFile := filepath.Join(tmp, "long.sec")
	pemSecFile := filepath.Join(tmp, "pem.sec")
	_ = os.WriteFile(longSecFile, []byte(longSecret), 0o600)
	_ = os.WriteFile(pemSecFile, []byte(pemSecret), 0o600)

	// Script probe emitting invalid JSON containing multi-line PEM secret on stdout & stderr.
	badScript := filepath.Join(tmp, "bad-script.sh")
	_ = os.WriteFile(badScript, []byte("#!/bin/sh\nprintf 'not-json %s\\n' \"$PEM_SEC\"\nprintf 'err %s\\n' \"$LONG_SEC\" >&2\nexit 1\n"), 0o755)

	prefix := strings.Repeat("A", 170)
	pack := &schema.Scenario{
		Metadata: schema.Metadata{ID: "redaction-order", Title: "Redaction Order"},
		Settings: schema.Settings{Duration: "10m", PassingScore: 70},
		Domains:  []schema.Domain{{ID: "sec", Title: "Security"}},
		Grading: &schema.GradingConfig{
			EnvFrom: []schema.EnvSource{
				{Type: "file", Where: "host", Path: longSecFile, As: "LONG_SEC"},
				{Type: "file", Where: "host", Path: pemSecFile, As: "PEM_SEC"},
			},
		},
		Questions: []schema.Question{
			{
				ID:     "q1",
				Type:   "lab",
				Domain: "sec",
				Title:  "Redaction checks",
				Weight: 100,
				Grading: &schema.QuestionGrading{
					Checks: []schema.CheckSpec{
						{
							ID:     "chk-raw-match-still-passes",
							Weight: 25,
							Probe:  "command",
							Where:  "host",
							Cmd:    `printf '%s' "$LONG_SEC"`,
							Assert: map[string]any{
								"exit_code": 0,
								"stdout":    "${{ .vars.LONG_SEC }}",
							},
						},
						{
							ID:     "chk-crosses-180-boundary",
							Weight: 25,
							Probe:  "command",
							Where:  "host",
							Cmd:    fmt.Sprintf(`printf '%s%%s' "$LONG_SEC"`, prefix),
							Assert: map[string]any{
								"stdout": "wrong-value",
							},
						},
						{
							ID:     "chk-multiline-starts-with-quote",
							Weight: 25,
							Probe:  "command",
							Where:  "host",
							Cmd:    `printf 'different-output'`,
							Assert: map[string]any{
								"stdout": map[string]any{"starts_with": "${{ .vars.PEM_SEC }}"},
							},
						},
						{
							ID:     "chk-script-multiline-json-err",
							Weight: 25,
							Probe:  "script",
							Where:  "host",
							Run:    badScript,
						},
					},
				},
			},
		},
	}

	rep := Grade(context.Background(), Options{
		SessionID: "sess-redact",
		PackDir:   tmp,
		Pack:      pack,
	})

	chks := rep.Questions[0].Checks
	if !chks[0].Passed {
		t.Fatalf("expected secret equality check to still pass using raw values, got %+v", chks[0])
	}
	if !strings.Contains(chks[0].Got, RedactedPlaceholder) || !strings.Contains(chks[0].Expected, RedactedPlaceholder) {
		t.Fatalf("expected passing secret check diagnostics to be redacted, got %+v", chks[0])
	}

	leaks := []string{
		longSecret,
		"s3cr3t-ALP",
		pemSecret,
		"BEGIN PRIVATE KEY",
		"SECRET-LINE-TWO",
		"END PRIVATE KEY",
	}
	for _, chk := range chks {
		joined := chk.Ran + "\n" + chk.Expected + "\n" + chk.Got + "\n" + chk.Error
		for _, leak := range leaks {
			if strings.Contains(joined, leak) {
				t.Fatalf("check %s leaked %q in diagnostics:\n%s", chk.CheckID, leak, joined)
			}
		}
	}
	if !strings.Contains(chks[1].Got, RedactedPlaceholder) {
		t.Fatalf("expected chk-crosses-180-boundary Got to contain [REDACTED], got %q", chks[1].Got)
	}
	if !strings.Contains(chks[2].Expected, RedactedPlaceholder) {
		t.Fatalf("expected chk-multiline-starts-with-quote Expected to contain [REDACTED], got %q", chks[2].Expected)
	}
	if !strings.Contains(chks[3].Got, RedactedPlaceholder) {
		t.Fatalf("expected chk-script-multiline-json-err Got to contain [REDACTED], got %q", chks[3].Got)
	}
}

func TestCELTimeoutAndUniqueness500(t *testing.T) {
	items500 := make([]any, 500)
	for i := range items500 {
		items500[i] = fmt.Sprintf("item-%03d", i)
	}
	ok, exp, got, err := EvaluateAssertionsContext(context.Background(), map[string]any{
		"items": items500,
	}, map[string]any{
		"cel": `items.all(x, items.filter(y, y == x).size() == 1)`,
	})
	if err != nil || !ok {
		t.Fatalf("expected 500-item uniqueness CEL check to pass without cost limit error, got ok=%v err=%v exp=%q got=%q", ok, err, exp, got)
	}

	// Slow nested comprehension with a short context deadline must abort promptly and return an error.
	items200 := make([]any, 200)
	for i := range items200 {
		items200[i] = i
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	ok, _, _, err = EvaluateAssertionsContext(ctx, map[string]any{
		"items": items200,
	}, map[string]any{
		"cel": `items.all(x, items.all(y, items.all(z, x + y + z >= 0)))`,
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected deadline error from slow CEL comprehension, got ok=%v in %v", ok, elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("slow CEL check did not interrupt promptly: took %v", elapsed)
	}
}

func TestPortProbeRejectsUDP(t *testing.T) {
	_, _, err := probePort(context.Background(), schema.CheckSpec{
		Probe:    "port",
		Host:     "127.0.0.1",
		Port:     5353,
		Protocol: "udp",
	}, nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "udp") {
		t.Fatalf("expected error rejecting udp protocol, got %v", err)
	}
}

type mockExecDriver struct {
	execFn func(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error)
	fsErr  error
}

func (m *mockExecDriver) Metadata(context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{Name: "mock"}, nil
}
func (m *mockExecDriver) Preflight(context.Context, driver.DriverConfig) ([]driver.PreflightResult, error) {
	return nil, nil
}
func (m *mockExecDriver) Provision(context.Context, driver.SessionContext, driver.DriverConfig, driver.LogSink) (*driver.ProvisionResult, error) {
	return &driver.ProvisionResult{}, nil
}
func (m *mockExecDriver) Status(context.Context, driver.SessionContext) (*driver.EnvironmentStatus, error) {
	return &driver.EnvironmentStatus{}, nil
}
func (m *mockExecDriver) Targets(context.Context, driver.SessionContext) ([]driver.TargetEndpoint, error) {
	return nil, nil
}
func (m *mockExecDriver) Exec(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	return m.execFn(ctx, target, req)
}
func (m *mockExecDriver) OpenPTY(context.Context, driver.TargetEndpoint, driver.PTYOptions) (driver.PTYSession, error) {
	return nil, fmt.Errorf("not supported")
}
func (m *mockExecDriver) FileSystem(context.Context, driver.TargetEndpoint) (driver.TargetFS, error) {
	if m.fsErr != nil {
		return nil, m.fsErr
	}
	return nil, fmt.Errorf("unexpected FileSystem call")
}
func (m *mockExecDriver) Teardown(context.Context, driver.SessionContext, driver.LogSink) error {
	return nil
}
func (m *mockExecDriver) DiscoverOrphans(context.Context) ([]driver.OrphanResource, error) {
	return nil, nil
}

func TestProbeProcessLiveAndParsed(t *testing.T) {
	if runtime.GOOS != "windows" {
		// 1. Non-existent process must NOT self-match the probe shell and must pass running: false.
		data, _, err := probeProcess(context.Background(), schema.CheckSpec{
			Probe: "process",
			Where: "host",
			Name:  "urumi-no-such-daemon-xyz",
		}, gradeExecEnv{}, nil, nil)
		if err != nil {
			t.Fatalf("probeProcess absent failed: %v", err)
		}
		if data["running"] != false || data["count"] != 0 {
			t.Fatalf("expected running=false count=0, got %+v", data)
		}
		ok, exp, got, err := EvaluateAssertions(data, map[string]any{"running": false})
		if err != nil || !ok {
			t.Fatalf("expected assert running=false to pass, got ok=%v err=%v exp=%q got=%q", ok, err, exp, got)
		}

		// 2. Spawn a real sleep process and confirm probeProcess finds it while excluding probe shell tree.
		cmd := exec.Command("sleep", "10")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start sleep: %v", err)
		}
		defer func() {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}()

		liveData, _, err := probeProcess(context.Background(), schema.CheckSpec{
			Probe: "process",
			Where: "host",
			Name:  "sleep",
		}, gradeExecEnv{}, nil, nil)
		if err != nil {
			t.Fatalf("probeProcess sleep failed: %v", err)
		}
		if liveData["running"] != true || liveData["count"].(int) < 1 {
			t.Fatalf("expected sleep running=true, got %+v", liveData)
		}
		for _, a := range liveData["args"].([]any) {
			if strings.Contains(fmt.Sprint(a), processProbeSentinel) {
				t.Fatalf("probe shell leaked into args: %q", a)
			}
		}
	}

	// 3. Unit tests covering pgrep, ps fallback, SSH parent sentinel, >15-char name, ERE escaping, and pgrep exit > 1.
	t.Run("mocked target process scenarios", func(t *testing.T) {
		ep := driver.TargetEndpoint{ID: "node1", Transport: schema.TransportSpec{Type: "ssh"}}
		targets := map[string]driver.TargetEndpoint{"node1": ep}

		// 3a. Checking "sh": pgrep returns parent SSH wrapper (100), self (101), grandchild (103), and a real sh worker (200).
		// Only 200 must survive tree exclusion.
		drv := &mockExecDriver{
			execFn: func(_ context.Context, _ driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
				script := req.Args[len(req.Args)-1]
				if !strings.Contains(script, "pgrep -x -- 'sh'") {
					t.Fatalf("expected pgrep -x -- 'sh', got %s", script)
				}
				return &driver.ExecResult{
					Stdout: "SELF=101\nPARENT=100\nPGREP_USED=1\n---PGREP---\n100\n101\n103\n200\n---COMM---\nCOMM_OK=1\nPID PPID COMM\n100 1 sh\n101 100 sh\n102 101 pgrep\n103 101 sh\n200 1 /bin/sh\n---ARGS---\nARGS_OK=1\nPID ARGS\n100 sh -c # " + processProbeSentinel + "\n101 sh -c probe\n103 sh -c subshell\n200 /bin/sh /app/worker.sh\n",
				}, nil
			},
		}
		got, _, err := probeProcess(context.Background(), schema.CheckSpec{Probe: "process", Target: "node1", Name: "sh"}, gradeExecEnv{}, drv, targets)
		if err != nil {
			t.Fatalf("mock sh check: %v", err)
		}
		if got["running"] != true || got["count"] != 1 {
			t.Fatalf("expected count=1 (only real /bin/sh worker), got %+v", got)
		}
		if got["args"].([]any)[0] != "/bin/sh /app/worker.sh" {
			t.Fatalf("unexpected args: %+v", got["args"])
		}

		// 3b. >15-char name bypasses pgrep -x truncation and uses ps argv[0] basename; ERE chars escaped on <=15 names.
		drvLong := &mockExecDriver{
			execFn: func(_ context.Context, _ driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
				script := req.Args[len(req.Args)-1]
				if !strings.Contains(script, "if false && command -v pgrep") {
					t.Fatalf("expected >15-char process to skip pgrep, got %s", script)
				}
				return &driver.ExecResult{
					Stdout: "SELF=50\nPARENT=49\nPGREP_USED=0\n---COMM---\nCOMM_OK=1\nPID PPID COMM\n50 49 sh\n77 1 very-long-daemo\n---ARGS---\nARGS_OK=1\nPID ARGS\n50 sh -c # " + processProbeSentinel + "\n77 /usr/local/bin/very-long-daemon-name --serve\n",
				}, nil
			},
		}
		gotLong, _, err := probeProcess(context.Background(), schema.CheckSpec{Probe: "process", Target: "node1", Name: "very-long-daemon-name"}, gradeExecEnv{}, drvLong, targets)
		if err != nil || gotLong["running"] != true || gotLong["count"] != 1 {
			t.Fatalf("expected >15-char process match, err=%v got=%+v", err, gotLong)
		}

		// 3c. Escapes ERE metacharacters for pgrep -x and surfaces pgrep exit > 1 as error.
		if gotEsc := escapeERE("node.js+1"); gotEsc != `node\.js\+1` {
			t.Fatalf("escapeERE = %q", gotEsc)
		}
		drvErr := &mockExecDriver{
			execFn: func(_ context.Context, _ driver.TargetEndpoint, _ driver.ExecRequest) (*driver.ExecResult, error) {
				return &driver.ExecResult{ExitCode: 2, Stderr: "pgrep: invalid pattern"}, nil
			},
		}
		if _, _, err := probeProcess(context.Background(), schema.CheckSpec{Probe: "process", Target: "node1", Name: "node.js"}, gradeExecEnv{}, drvErr, targets); err == nil {
			t.Fatalf("expected pgrep exit > 1 to return probe error")
		}
	})
}

func TestProbeFileViaExec(t *testing.T) {
	t.Run("gnu stat json file outside editor root", func(t *testing.T) {
		payload := []byte(`{"ok":true}`)
		sum := sha256.Sum256(payload)
		wantSHA := hex.EncodeToString(sum[:])

		target := driver.TargetEndpoint{
			ID:        "app",
			Transport: schema.TransportSpec{Type: "docker-exec"},
			Capabilities: schema.TargetCapabilities{
				Editor: &schema.EditorSpec{Enabled: true, RootPath: "/work"},
			},
		}
		calls := 0
		drv := &mockExecDriver{
			fsErr: fmt.Errorf("FileSystem must not be called for docker-exec"),
			execFn: func(_ context.Context, _ driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
				calls++
				if len(req.Args) < 4 || req.Args[3] != "/etc/app/config.json" {
					t.Fatalf("expected positional $1=/etc/app/config.json, got %v", req.Args)
				}
				if calls == 1 {
					return &driver.ExecResult{
						Stdout: fmt.Sprintf("STAT|regular file|644|%d|appuser|appgrp\nREADABLE|1\n", len(payload)),
					}, nil
				}
				return &driver.ExecResult{
					Stdout: "B64\n" + base64.StdEncoding.EncodeToString(payload) + "\n",
				}, nil
			},
		}
		got, _, err := probeFile(context.Background(), schema.CheckSpec{
			Probe:  "file",
			Target: "app",
			Path:   "/etc/app/config.json",
			Parse:  "json",
		}, gradeExecEnv{}, drv, map[string]driver.TargetEndpoint{"app": target})
		if err != nil {
			t.Fatalf("probeFile failed: %v", err)
		}
		if got["exists"] != true || got["type"] != "file" || got["mode"] != "0644" || got["owner"] != "appuser" || got["group"] != "appgrp" || got["sha256"] != wantSHA {
			t.Fatalf("unexpected file metadata: %+v", got)
		}
		parsedMap, ok := got["content"].(map[string]any)
		if !ok || parsedMap["ok"] != true {
			t.Fatalf("expected parsed JSON content, got %#v", got["content"])
		}
	})

	t.Run("bsd stat special filename over ssh", func(t *testing.T) {
		specialPath := `/tmp/dir with spaces/$HOME/` + "`tick`/'single' \"double\""
		target := driver.TargetEndpoint{
			ID:        "vm",
			Transport: schema.TransportSpec{Type: "ssh"},
		}
		calls := 0
		drv := &mockExecDriver{
			execFn: func(_ context.Context, _ driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
				calls++
				if len(req.Args) < 4 || req.Args[3] != specialPath {
					t.Fatalf("positional $1 mangled: got %q, want %q", req.Args, specialPath)
				}
				if calls == 1 {
					return &driver.ExecResult{Stdout: "STAT|Regular File|0600|5|alice|wheel\nREADABLE|1\n"}, nil
				}
				return &driver.ExecResult{Stdout: "RAW\nhello"}, nil
			},
		}
		got, _, err := probeFile(context.Background(), schema.CheckSpec{
			Probe:  "file",
			Target: "vm",
			Path:   specialPath,
		}, gradeExecEnv{}, drv, map[string]driver.TargetEndpoint{"vm": target})
		if err != nil {
			t.Fatalf("probeFile special filename failed: %v", err)
		}
		if got["mode"] != "0600" || got["owner"] != "alice" || got["group"] != "wheel" || got["content"] != "hello" {
			t.Fatalf("unexpected result: %+v", got)
		}
	})

	t.Run("ls fallback and broken symlink", func(t *testing.T) {
		target := driver.TargetEndpoint{ID: "app", Transport: schema.TransportSpec{Type: "docker-exec"}}
		drv := &mockExecDriver{
			execFn: func(_ context.Context, _ driver.TargetEndpoint, _ driver.ExecRequest) (*driver.ExecResult, error) {
				return &driver.ExecResult{
					Stdout: "LS|lrwxrwxrwx 1 root staff 11 Dec 16 14:36 /etc/link -> /missing/dest\nLINK|/missing/dest\n",
				}, nil
			},
		}
		got, _, err := probeFile(context.Background(), schema.CheckSpec{
			Probe:  "file",
			Target: "app",
			Path:   "/etc/link",
		}, gradeExecEnv{}, drv, map[string]driver.TargetEndpoint{"app": target})
		if err != nil {
			t.Fatalf("ls fallback failed: %v", err)
		}
		if got["exists"] != true || got["type"] != "symlink" || got["mode"] != "0777" || got["linked_to"] != "/missing/dest" || got["owner"] != "root" || got["group"] != "staff" {
			t.Fatalf("unexpected symlink metadata: %+v", got)
		}

		// Sticky bit directory parsed via ls -ld -> mode 1777
		ft, md, _, _, _, _, ok := parseLSLine("drwxrwxrwt 2 root root 4096 Dec 16 14:36 /tmp")
		if !ok || ft != "dir" || md != "1777" {
			t.Fatalf("parseLSLine sticky dir = ok=%v ft=%q md=%q", ok, ft, md)
		}
	})

	t.Run("missing file and missing tools", func(t *testing.T) {
		target := driver.TargetEndpoint{ID: "app", Transport: schema.TransportSpec{Type: "docker-exec"}}
		missingDrv := &mockExecDriver{
			execFn: func(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
				return &driver.ExecResult{ExitCode: 2}, nil
			},
		}
		got, _, err := probeFile(context.Background(), schema.CheckSpec{Probe: "file", Target: "app", Path: "/no/such"}, gradeExecEnv{}, missingDrv, map[string]driver.TargetEndpoint{"app": target})
		if err != nil || got["exists"] != false {
			t.Fatalf("expected exists=false err=nil, got=%+v err=%v", got, err)
		}

		noToolDrv := &mockExecDriver{
			execFn: func(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
				return &driver.ExecResult{ExitCode: 3, Stderr: "neither stat nor ls found"}, nil
			},
		}
		if _, _, err := probeFile(context.Background(), schema.CheckSpec{Probe: "file", Target: "app", Path: "/etc/passwd"}, gradeExecEnv{}, noToolDrv, map[string]driver.TargetEndpoint{"app": target}); err == nil || !strings.Contains(err.Error(), "requires stat or ls") {
			t.Fatalf("expected clear error when stat and ls are missing, got %v", err)
		}
	})

	t.Run("unsupported parse format errors while malformed file fails cleanly", func(t *testing.T) {
		target := driver.TargetEndpoint{ID: "app", Transport: schema.TransportSpec{Type: "docker-exec"}}
		if _, _, err := probeFile(context.Background(), schema.CheckSpec{
			Probe: "file", Target: "app", Path: "/etc/passwd", Parse: "bogus",
		}, gradeExecEnv{}, &mockExecDriver{}, map[string]driver.TargetEndpoint{"app": target}); err == nil {
			t.Fatalf("expected unsupported parse format to error")
		}

		calls := 0
		badJSONDrv := &mockExecDriver{
			execFn: func(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
				calls++
				if calls == 1 {
					return &driver.ExecResult{Stdout: "STAT|regular file|644|5|root|root\nREADABLE|1\n"}, nil
				}
				return &driver.ExecResult{Stdout: "RAW\n{bad"}, nil
			},
		}
		got, _, err := probeFile(context.Background(), schema.CheckSpec{
			Probe: "file", Target: "app", Path: "/tmp/bad.json", Parse: "json",
		}, gradeExecEnv{}, badJSONDrv, map[string]driver.TargetEndpoint{"app": target})
		if err != nil {
			t.Fatalf("expected malformed file content not to return probe error, got %v", err)
		}
		if got["parsed"] != nil || got["content"] != "{bad" {
			t.Fatalf("unexpected malformed file result: %+v", got)
		}
	})
}

func TestCheckErrorStatusAndIncompleteReport(t *testing.T) {
	// 1. Unsolved parse:json command exiting non-zero with empty stdout fails cleanly (failed, NOT error/incomplete).
	unsolvedPack := &schema.Scenario{
		Metadata: schema.Metadata{ID: "unsolved-cmd", Title: "Unsolved Command"},
		Settings: schema.Settings{Duration: "10m", PassingScore: 70},
		Domains:  []schema.Domain{{ID: "core", Title: "Core"}},
		Questions: []schema.Question{
			{
				ID:     "q1",
				Type:   "lab",
				Domain: "core",
				Title:  "Raft peers",
				Weight: 100,
				Grading: &schema.QuestionGrading{
					Checks: []schema.CheckSpec{
						{
							ID:     "chk-raft-peers",
							Weight: 100,
							Probe:  "command",
							Where:  "host",
							Cmd:    `echo "not yet configured" >&2; exit 2`,
							Parse:  "json",
							Assert: map[string]any{
								"cel": `exit_code == 0 && size(parsed.data.config.servers) == 2`,
							},
						},
					},
				},
			},
		},
	}
	unsolvedRep := Grade(context.Background(), Options{SessionID: "s-unsolved", Pack: unsolvedPack})
	if unsolvedRep.Incomplete || unsolvedRep.ErrorCount != 0 || unsolvedRep.Passed {
		t.Fatalf("unsolved parse:json check should fail cleanly without marking incomplete: %+v", unsolvedRep)
	}
	if unsolvedRep.Questions[0].Checks[0].Status != CheckStatusFailed {
		t.Fatalf("expected Status=failed, got %+v", unsolvedRep.Questions[0].Checks[0])
	}

	// 2. Command check timing out must surface as CheckStatusError & make high-scoring scenario Incomplete + not Passed.
	errPack := &schema.Scenario{
		Metadata: schema.Metadata{ID: "timeout-incomplete", Title: "Timeout Incomplete"},
		Settings: schema.Settings{Duration: "10m", PassingScore: 70},
		Domains:  []schema.Domain{{ID: "core", Title: "Core"}},
		Questions: []schema.Question{
			{
				ID:     "q-pass",
				Type:   "lab",
				Domain: "core",
				Title:  "Passes 80%",
				Weight: 80,
				Grading: &schema.QuestionGrading{
					Checks: []schema.CheckSpec{
						{ID: "c-pass", Weight: 100, Probe: "command", Where: "host", Cmd: "echo ok", Assert: map[string]any{"exit_code": 0}},
					},
				},
			},
			{
				ID:     "q-timeout",
				Type:   "lab",
				Domain: "core",
				Title:  "Check times out",
				Weight: 20,
				Grading: &schema.QuestionGrading{
					Timeout: "40ms",
					Checks: []schema.CheckSpec{
						{ID: "c-timeout", Weight: 100, Probe: "command", Where: "host", Cmd: "sleep 2", Assert: map[string]any{"exit_code": 0}},
					},
				},
			},
		},
	}
	rep := Grade(context.Background(), Options{SessionID: "s-timeout", Pack: errPack})
	if !rep.Incomplete || rep.ErrorCount != 1 {
		t.Fatalf("expected Incomplete=true ErrorCount=1, got Incomplete=%v ErrorCount=%d", rep.Incomplete, rep.ErrorCount)
	}
	if rep.Passed {
		t.Fatalf("expected incomplete scenario never to report Passed=true even at %.1f%%", rep.Percentage)
	}
	qErr := rep.Questions[1]
	if !qErr.Incomplete || qErr.Status != CheckStatusError || qErr.ErrorCount != 1 {
		t.Fatalf("expected q-timeout incomplete with Status=error, got %+v", qErr)
	}
	cErr := qErr.Checks[0]
	if cErr.Status != CheckStatusError || !strings.Contains(cErr.Error, "did not finish within 40ms") {
		t.Fatalf("expected c-timeout Status=error naming the limit, got %+v", cErr)
	}
}

// A check whose question sets no grading.timeout still stops, so a hung command can't stall grading.
func TestCheckWithoutTimeoutStopsAtDefault(t *testing.T) {
	old := defaultCheckTimeout
	defaultCheckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { defaultCheckTimeout = old })

	pack := &schema.Scenario{
		Metadata: schema.Metadata{ID: "default-timeout", Title: "Default timeout"},
		Settings: schema.Settings{Duration: "10m", PassingScore: 70},
		Domains:  []schema.Domain{{ID: "core", Title: "Core"}},
		Questions: []schema.Question{{
			ID: "q-hang", Type: "lab", Domain: "core", Title: "Hangs", Weight: 10,
			Grading: &schema.QuestionGrading{Checks: []schema.CheckSpec{
				{ID: "c-hang", Weight: 100, Probe: "command", Where: "host", Cmd: "sleep 30", Assert: map[string]any{"exit_code": 0}},
			}},
		}},
	}
	start := time.Now()
	rep := Grade(context.Background(), Options{SessionID: "s-default-timeout", Pack: pack})
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("grading waited %s for a hung check", elapsed)
	}
	c := rep.Questions[0].Checks[0]
	if c.Status != CheckStatusError || !strings.Contains(c.Error, "did not finish within 50ms") {
		t.Fatalf("expected the hung check to stop with an error naming the limit, got %+v", c)
	}
}
