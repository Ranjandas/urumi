package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePackFixture(t *testing.T, manifest string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const validManifest = `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: demo-scenario
  title: Demo Scenario
  version: 1.0.0
  minAppVersion: 0.0.9
settings:
  duration: 60m
  passingScore: 70
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      outputs: ["bucket_name"]
      topologyFile: ./INFRA.md
      targets:
        - id: workstation
          label: Workstation
          default: true
          transport:
            type: local-pty
          capabilities:
            terminal: true
      hooks:
        post_start:
          - name: seed
            run: ./hooks/post.sh
            where: host
            timeout: 15s
domains:
  - id: core
    title: Core Operations
questions:
  - id: q1
    type: lab
    domain: core
    title: Create bucket marker
    weight: 70
    target: workstation
    connectionHint: "Target bucket is ${{ .outputs.bucket_name }}"
    promptFile: ./questions/q1.md
    grading:
      checks:
        - id: c1
          weight: 70
          probe: command
          cmd: "echo ${{ .outputs.bucket_name }}"
          assert:
            exit_code: { eq: 0 }
  - id: q2
    type: single_choice
    domain: core
    title: Lock question
    weight: 30
    promptFile: ./questions/q2.md
    options:
      - id: a
        text: Option A
      - id: b
        text: Option B
    answer:
      correct: ["a"]
`

func TestValidateSuccess(t *testing.T) {
	dir := writePackFixture(t, validManifest, map[string]string{
		"INFRA.md":        "Bucket: `${{ .outputs.bucket_name }}`\n",
		"hooks/post.sh":   "#!/bin/sh\necho ok\n",
		"questions/q1.md": "Manage `${{ .outputs.bucket_name }}`\n",
		"questions/q2.md": "Pick one.\n",
	})

	rep, err := Validate(dir)
	if err != nil {
		t.Fatalf("Validate error: %v", err)
	}
	if !rep.Valid {
		t.Fatalf("expected valid report, got issues: %+v", rep.Issues)
	}
	if rep.PackID != "demo-scenario" {
		t.Fatalf("unexpected PackID: %q", rep.PackID)
	}
}

func TestValidateErrors(t *testing.T) {
	t.Run("undeclared output reference", func(t *testing.T) {
		bad := strings.ReplaceAll(validManifest, `outputs: ["bucket_name"]`, `outputs: ["other_key"]`)
		dir := writePackFixture(t, bad, map[string]string{
			"INFRA.md":        "ok",
			"hooks/post.sh":   "ok",
			"questions/q1.md": "Use ${{ .outputs.bucket_name }}",
			"questions/q2.md": "ok",
		})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid || len(rep.Issues) == 0 {
			t.Fatal("expected validation failure for undeclared output")
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		bad := strings.ReplaceAll(validManifest, "./questions/q2.md", "../../etc/passwd")
		dir := writePackFixture(t, bad, map[string]string{
			"INFRA.md":        "ok",
			"hooks/post.sh":   "ok",
			"questions/q1.md": "ok",
		})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid {
			t.Fatal("expected path traversal to fail validation")
		}
	})

	t.Run("anti spoiler editor rootPath rejected", func(t *testing.T) {
		bad := strings.ReplaceAll(validManifest, "terminal: true", "terminal: true\n            editor:\n              enabled: true\n              rootPath: /lab/graders")
		dir := writePackFixture(t, bad, map[string]string{
			"INFRA.md":        "ok",
			"hooks/post.sh":   "ok",
			"questions/q1.md": "ok",
			"questions/q2.md": "ok",
		})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid {
			t.Fatal("expected anti-spoiler validation error")
		}
	})

	t.Run("bad schema field rejected", func(t *testing.T) {
		bad := strings.ReplaceAll(validManifest, "apiVersion: urumi.dev/v1beta1", "apiVersion: urumi.dev/v99")
		dir := writePackFixture(t, bad, map[string]string{})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid {
			t.Fatal("expected schema failure")
		}
	})

	t.Run("missing terminal capability rejected on non-proxy profile", func(t *testing.T) {
		bad := strings.ReplaceAll(validManifest, "          capabilities:\n            terminal: true", "")
		dir := writePackFixture(t, bad, map[string]string{
			"INFRA.md":        "ok",
			"hooks/post.sh":   "ok",
			"questions/q1.md": "ok",
			"questions/q2.md": "ok",
		})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid {
			t.Fatal("expected validation failure when profile omits capabilities.terminal")
		}
	})

	t.Run("http-proxy-only profile allowed without terminal", func(t *testing.T) {
		proxyManifest := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: proxy-only
  title: Proxy Only
  version: 1.0.0
settings:
  duration: 30m
  passingScore: 70
infrastructure:
  defaultProfile: web
  profiles:
    web:
      driver: docker-compose
      config:
        file: ./compose.yaml
      targets:
        - id: web-ui
          label: Web UI
          transport:
            type: http-proxy
            service: app
            port: 8080
          capabilities:
            webTab: true
domains:
  - id: core
    title: Core
questions:
  - id: q1
    type: single_choice
    domain: core
    title: Question 1
    weight: 100
    promptFile: ./q1.md
    options:
      - id: a
        text: Option A
      - id: b
        text: Option B
    answer:
      correct: ["a"]
`
		dir := writePackFixture(t, proxyManifest, map[string]string{
			"q1.md": "Pick A.",
		})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Valid {
			t.Fatalf("expected http-proxy-only profile to validate, got issues: %+v", rep.Issues)
		}
	})

	t.Run("proxy target before default terminal target validates", func(t *testing.T) {
		multiManifest := strings.ReplaceAll(
			validManifest,
			`      targets:
        - id: workstation
          label: Workstation
          default: true
          transport:
            type: local-pty
          capabilities:
            terminal: true`,
			`      targets:
        - id: a-proxy
          label: Proxy UI
          transport:
            type: http-proxy
            port: 8080
          capabilities:
            webTab: true
        - id: workstation
          label: Workstation
          default: true
          transport:
            type: local-pty
          capabilities:
            terminal: true`,
		)
		dir := writePackFixture(t, multiManifest, map[string]string{
			"INFRA.md":        "ok",
			"hooks/post.sh":   "ok",
			"questions/q1.md": "ok",
			"questions/q2.md": "ok",
		})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Valid {
			t.Fatalf("expected multi-target pack to validate, got issues: %+v", rep.Issues)
		}
	})
}

func TestValidateProfileEnvVarsAndWarnings(t *testing.T) {
	baseFiles := map[string]string{
		"INFRA.md":        "ok",
		"hooks/post.sh":   "ok",
		"questions/q1.md": "Use ${{ .outputs.bucket_name }}",
		"questions/q2.md": "ok",
	}

	t.Run("non-default profile validates templates against its own outputs", func(t *testing.T) {
		multiProfile := strings.ReplaceAll(
			validManifest,
			"      driver: exec",
			"      driver: exec\n      vars:\n        ROOT: /default",
		)
		// Add a second profile 'alt' referencing default's output 'bucket_name' (undeclared on 'alt') and bad syntax.
		multiProfile = strings.ReplaceAll(
			multiProfile,
			"domains:",
			`    alt:
      driver: exec
      outputs: ["alt_port"]
      topologyFile: ./ALT.md
      vars:
        GOOD: "${{ .outputs.alt_port }}"
        BAD_DEFAULT_ONLY: "${{ .outputs.bucket_name }}"
      env:
        inherit: allowlist
        allow: ["PATH"]
        set:
          ENDPOINT: "http://127.0.0.1:${{ .outputs.missing_port }}"
      targets:
        - id: workstation
          label: Alt Workstation
          default: true
          transport:
            type: local-pty
            workdir: "${{ .outputs.missing_workdir }}"
            shell: ["/bin/sh", "-c", "${{ if "]
          capabilities:
            terminal: true
            editor:
              enabled: true
              rootPath: "${{ .outputs.missing_root }}"
domains:`,
		)
		files := map[string]string{
			"INFRA.md":        baseFiles["INFRA.md"],
			"ALT.md":          "Alt output: ${{ .outputs.bucket_name }}",
			"hooks/post.sh":   baseFiles["hooks/post.sh"],
			"questions/q1.md": baseFiles["questions/q1.md"],
			"questions/q2.md": baseFiles["questions/q2.md"],
		}
		dir := writePackFixture(t, multiProfile, files)
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid {
			t.Fatal("expected validation failure across alt profile templates")
		}
		expectedPaths := []string{
			"infrastructure.profiles.alt.vars.BAD_DEFAULT_ONLY",
			"infrastructure.profiles.alt.env.set.ENDPOINT",
			"infrastructure.profiles.alt.targets[0].transport.workdir",
			"infrastructure.profiles.alt.targets[0].transport.shell[2]",
			"infrastructure.profiles.alt.targets[0].capabilities.editor.rootPath",
			"infrastructure.profiles.alt.topologyFile",
		}
		for _, wantPath := range expectedPaths {
			found := false
			for _, iss := range rep.Issues {
				if iss.Path == wantPath {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected issue at path %q, got issues: %+v", wantPath, rep.Issues)
			}
		}
	})

	t.Run("warnings for allowlist without PATH and minAppVersion below 0.1.0", func(t *testing.T) {
		m := strings.ReplaceAll(
			validManifest,
			"      driver: exec",
			"      driver: exec\n      vars:\n        WORKSPACE: \"${{ .session.workspace }}\"\n      env:\n        inherit: allowlist\n        allow: [\"LANG\"]",
		)
		dir := writePackFixture(t, m, baseFiles)
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Valid {
			t.Fatalf("warnings must not fail validation, got issues: %+v", rep.Issues)
		}
		if len(rep.Warnings) != 2 {
			t.Fatalf("expected 2 warnings (PATH + minAppVersion), got %+v", rep.Warnings)
		}
	})

	t.Run("no warnings when PATH is allowed or set and minAppVersion is 0.1.0", func(t *testing.T) {
		m := strings.ReplaceAll(validManifest, "minAppVersion: 0.0.9", "minAppVersion: 0.1.0")
		m = strings.ReplaceAll(
			m,
			"      driver: exec",
			"      driver: exec\n      vars:\n        WORKSPACE: \"${{ .session.workspace }}\"\n      env:\n        inherit: allowlist\n        allow: [\"LANG\"]\n        set:\n          PATH: \"/usr/bin:/bin\"",
		)
		dir := writePackFixture(t, m, baseFiles)
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Valid {
			t.Fatalf("expected valid pack, got issues: %+v", rep.Issues)
		}
		if len(rep.Warnings) != 0 {
			t.Fatalf("expected 0 warnings, got %+v", rep.Warnings)
		}
	})
}

func TestValidateProcesses(t *testing.T) {
	baseFiles := map[string]string{
		"INFRA.md":        "Port: ${{ .outputs.gopherstack_http_port }}",
		"hooks/post.sh":   "ok",
		"questions/q1.md": "Use ${{ .outputs.gopherstack_http_port }}",
		"questions/q2.md": "ok",
	}

	t.Run("valid processes register implicit port output and require 0.1.0", func(t *testing.T) {
		m := strings.ReplaceAll(validManifest, "minAppVersion: 0.0.9", "minAppVersion: 0.1.0")
		m = strings.ReplaceAll(m, `outputs: ["bucket_name"]`, `outputs: []`)
		m = strings.ReplaceAll(
			m,
			`      targets:`,
			`      env:
        set:
          AWS_ENDPOINT_URL: "http://127.0.0.1:${{ .outputs.gopherstack_http_port }}"
      processes:
        - name: gopherstack
          command: ["gopherstack", "--port", "${{ .ports.http }}"]
          ports: ["http"]
          target: web
          port: http
          healthcheck:
            http: "http://127.0.0.1:${{ .ports.http }}/health"
            interval: 200ms
            timeout: 15s
          stop:
            signal: TERM
            timeout: 5s
      targets:
        - id: web
          label: Dashboard
          transport:
            type: http-proxy
            port: 4566
          capabilities:
            webTab: true`,
		)
		m = strings.ReplaceAll(m, `${{ .outputs.bucket_name }}`, `${{ .outputs.gopherstack_http_port }}`)
		dir := writePackFixture(t, m, baseFiles)
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Valid {
			t.Fatalf("expected valid processes pack, got issues: %+v", rep.Issues)
		}
		if len(rep.Warnings) != 0 {
			t.Fatalf("expected 0 warnings with minAppVersion 0.1.0, got %+v", rep.Warnings)
		}
	})

	t.Run("invalid target, undeclared port, duplicate process, and multiple healthchecks fail", func(t *testing.T) {
		m := strings.ReplaceAll(
			validManifest,
			`      targets:`,
			`      processes:
        - name: api
          command: ["svc", "--port", "${{ .ports.missing }}"]
          ports: ["http", "http"]
          target: nope
          port: bogus
          healthcheck:
            http: "http://127.0.0.1:8080/health"
            tcp: nonexistent
            interval: 0s
          stop:
            timeout: -5s
        - name: api
          command: ["svc"]
      targets:`,
		)
		dir := writePackFixture(t, m, map[string]string{
			"INFRA.md":        "ok",
			"hooks/post.sh":   "ok",
			"questions/q1.md": "ok",
			"questions/q2.md": "ok",
		})
		rep, err := Validate(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid {
			t.Fatal("expected invalid processes pack to fail")
		}
		for _, want := range []string{
			"infrastructure.profiles.local.processes[0].ports[1]",
			"infrastructure.profiles.local.processes[0].target",
			"infrastructure.profiles.local.processes[0].port",
			"infrastructure.profiles.local.processes[0].command[2]",
			"infrastructure.profiles.local.processes[0].healthcheck.tcp",
			"infrastructure.profiles.local.processes[0].healthcheck",
			"infrastructure.profiles.local.processes[0].healthcheck.interval",
			"infrastructure.profiles.local.processes[0].stop.timeout",
			"infrastructure.profiles.local.processes[1].name",
		} {
			found := false
			for _, iss := range rep.Issues {
				if iss.Path == want {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected validation issue on %q, got %+v", want, rep.Issues)
			}
		}
		if len(rep.Warnings) == 0 {
			t.Fatal("expected minAppVersion warning when using processes with 0.0.9")
		}
	})
}

func TestValidateRejectsUnsafeMetadataURLs(t *testing.T) {
	files := map[string]string{
		"INFRA.md":        "ok",
		"hooks/post.sh":   "ok",
		"questions/q1.md": "ok",
		"questions/q2.md": "ok",
	}

	for _, scheme := range []string{"javascript:alert(1)", "file:///etc/passwd", "vscode://file/tmp/x", "data:text/html,hi"} {
		refYAML := validManifest + "\n"
		refYAML = strings.Replace(refYAML, "  minAppVersion: 0.0.9\n", "  minAppVersion: 0.0.9\n  references:\n    - title: Bad\n      url: \""+scheme+"\"\n", 1)
		rep, err := Validate(writePackFixture(t, refYAML, files))
		if err != nil {
			t.Fatalf("Validate error for ref %q: %v", scheme, err)
		}
		if rep.Valid {
			t.Fatalf("expected unsafe reference URL %q to fail validation", scheme)
		}

		authYAML := strings.Replace(validManifest, "  minAppVersion: 0.0.9\n", "  minAppVersion: 0.0.9\n  authors:\n    - name: Alice\n      url: \""+scheme+"\"\n", 1)
		rep2, err := Validate(writePackFixture(t, authYAML, files))
		if err != nil {
			t.Fatalf("Validate error for author %q: %v", scheme, err)
		}
		if rep2.Valid {
			t.Fatalf("expected unsafe author URL %q to fail validation", scheme)
		}
	}

	goodYAML := strings.Replace(validManifest, "  minAppVersion: 0.0.9\n", "  minAppVersion: 0.0.9\n  authors:\n    - name: Alice\n      url: \"http://example.com\"\n  references:\n    - title: Docs\n      url: \"https://example.com/docs\"\n", 1)
	rep, err := Validate(writePackFixture(t, goodYAML, files))
	if err != nil || !rep.Valid {
		t.Fatalf("expected http/https metadata URLs to pass validation, rep=%+v err=%v", rep, err)
	}
}

func TestValidatePortProtocol(t *testing.T) {
	files := map[string]string{
		"INFRA.md":        "ok",
		"hooks/post.sh":   "ok",
		"questions/q1.md": "ok",
		"questions/q2.md": "ok",
	}

	makeManifest := func(protoLine string) string {
		portCheck := `        - id: c1
          weight: 70
          probe: port
          port: 8080
` + protoLine + `          assert:
            listening: true`
		return strings.Replace(validManifest, `        - id: c1
          weight: 70
          probe: command
          cmd: "echo ${{ .outputs.bucket_name }}"
          assert:
            exit_code: { eq: 0 }`, portCheck, 1)
	}

	rep, err := Validate(writePackFixture(t, makeManifest(""), files))
	if err != nil || !rep.Valid {
		t.Fatalf("expected omitted port protocol to pass validation, rep=%+v err=%v", rep, err)
	}

	repTCP, err := Validate(writePackFixture(t, makeManifest("          protocol: tcp\n"), files))
	if err != nil || !repTCP.Valid {
		t.Fatalf("expected protocol: tcp to pass validation, rep=%+v err=%v", repTCP, err)
	}

	repUDP, err := Validate(writePackFixture(t, makeManifest("          protocol: udp\n"), files))
	if err != nil {
		t.Fatalf("Validate error for udp: %v", err)
	}
	if repUDP.Valid || len(repUDP.Issues) == 0 {
		t.Fatalf("expected protocol: udp to be rejected by validation, rep=%+v", repUDP)
	}
}

func TestValidateRejectsAnswersInNestedConfig(t *testing.T) {
	var issues []Issue
	validateAntiSpoilerConfig(&issues, "vm", map[string]any{
		"copy":  map[string]any{"/opt/hooks": "./hooks", "/opt/answers": "./solutions"},
		"files": []any{"./graders/q1.sh"},
	})
	if len(issues) != 2 || issues[0].Path != "infrastructure.profiles.vm.config.copy./opt/answers" || issues[1].Path != "infrastructure.profiles.vm.config.files[0]" {
		t.Fatalf("got %+v", issues)
	}
}

func TestValidateProfilePreflight(t *testing.T) {
	files := map[string]string{
		"INFRA.md":        "ok",
		"hooks/post.sh":   "ok",
		"questions/q1.md": "Use ${{ .outputs.bucket_name }}",
		"questions/q2.md": "ok",
	}
	withPreflight := func(minApp, preflight string) string {
		m := strings.ReplaceAll(validManifest, "minAppVersion: 0.0.9", "minAppVersion: "+minApp)
		return strings.ReplaceAll(m, "      driver: exec", "      driver: exec\n"+preflight)
	}
	binaries := "      preflight:\n        binaries:\n          - name: tofu\n            minVersion: \"1.6\"\n          - name: gopherstack\n"

	t.Run("a profile can list the programs it needs", func(t *testing.T) {
		rep, err := Validate(writePackFixture(t, withPreflight("0.3.0", binaries), files))
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Valid || len(rep.Warnings) != 0 {
			t.Fatalf("want a valid pack without warnings, got issues %+v, warnings %+v", rep.Issues, rep.Warnings)
		}
	})

	t.Run("it needs Urumi 0.3.0", func(t *testing.T) {
		rep, err := Validate(writePackFixture(t, withPreflight("0.2.1", binaries), files))
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Valid {
			t.Fatalf("a low minAppVersion is a warning, not an error: %+v", rep.Issues)
		}
		found := false
		for _, w := range rep.Warnings {
			if w.Path == "metadata.minAppVersion" && strings.Contains(w.Message, "profile preflight (>= 0.3.0)") {
				found = true
			}
		}
		if !found {
			t.Errorf("want a minAppVersion warning for profile preflight, got %+v", rep.Warnings)
		}
	})

	t.Run("only programs, and only safe version arguments", func(t *testing.T) {
		for name, preflight := range map[string]string{
			"envVars":        "      preflight:\n        envVars: [\"AWS_PROFILE\"]\n",
			"a versionArg":   "      preflight:\n        binaries:\n          - name: tofu\n            versionArgs: [\"-c\", \"rm -rf ~\"]\n",
			"a missing name": "      preflight:\n        binaries:\n          - minVersion: \"1.0\"\n",
			"an unknown key": "      preflight:\n        binaries:\n          - name: tofu\n            path: /tmp\n",
		} {
			t.Run(name, func(t *testing.T) {
				rep, err := Validate(writePackFixture(t, withPreflight("0.3.0", preflight), files))
				if err != nil {
					t.Fatal(err)
				}
				if rep.Valid {
					t.Errorf("want a schema error for %s", name)
				}
			})
		}
	})
}

func TestValidateTools(t *testing.T) {
	files := map[string]string{
		"INFRA.md":        "ok",
		"hooks/post.sh":   "ok",
		"questions/q1.md": "Use ${{ .outputs.bucket_name }}",
		"questions/q2.md": "ok",
	}
	sha := strings.Repeat("ab", 32)
	file := func(platform, url, extra string) string {
		return "            " + platform + ":\n              url: " + url + "\n              sha256: " + sha + "\n              size: 1024\n" + extra
	}
	allPlatforms := ""
	for _, p := range ToolPlatforms {
		allPlatforms += file(p, "https://example.com/tofu_"+strings.ReplaceAll(p, "/", "_")+".tar.gz", "              path: tofu\n")
	}
	withTools := func(minApp, driver, tools string) string {
		m := strings.ReplaceAll(validManifest, "minAppVersion: 0.0.9", "minAppVersion: "+minApp)
		return strings.ReplaceAll(m, "      driver: exec", "      driver: "+driver+"\n"+tools)
	}
	tool := func(files string) string {
		return "      tools:\n        - name: tofu\n          version: \"1.11.2\"\n          minVersion: \"1.6\"\n          versionArgs: [\"version\"]\n          files:\n" + files
	}
	validate := func(t *testing.T, manifest string) *ValidationReport {
		t.Helper()
		rep, err := Validate(writePackFixture(t, manifest, files))
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	hasMessage := func(list []Issue, path, text string) bool {
		for _, is := range list {
			if strings.HasPrefix(is.Path, path) && strings.Contains(is.Message, text) {
				return true
			}
		}
		return false
	}

	t.Run("a tool for every platform", func(t *testing.T) {
		rep := validate(t, withTools("0.4.0", "exec", tool(allPlatforms)))
		if !rep.Valid || len(rep.Warnings) != 0 {
			t.Fatalf("want a valid pack without warnings, got issues %+v, warnings %+v", rep.Issues, rep.Warnings)
		}
	})

	t.Run("missing platforms are a warning", func(t *testing.T) {
		rep := validate(t, withTools("0.4.0", "exec", tool(file("darwin/arm64", "https://example.com/tofu", ""))))
		if !rep.Valid || !hasMessage(rep.Warnings, "infrastructure.profiles.local.tools[0].files", "linux/amd64") {
			t.Fatalf("want a warning that names the missing platforms, got issues %+v, warnings %+v", rep.Issues, rep.Warnings)
		}
	})

	t.Run("only the profile's platforms need a download", func(t *testing.T) {
		withoutWindowsARM := ""
		for _, p := range ToolPlatforms {
			if p != "windows/arm64" {
				withoutWindowsARM += file(p, "https://example.com/tofu_"+strings.ReplaceAll(p, "/", "_")+".tar.gz", "              path: tofu\n")
			}
		}
		platforms := "      platforms: [darwin/arm64, darwin/amd64, linux/amd64, linux/arm64, windows/amd64]\n"
		rep := validate(t, withTools("0.5.0", "exec", platforms+tool(withoutWindowsARM)))
		if !rep.Valid || len(rep.Warnings) != 0 {
			t.Fatalf("want a valid pack without warnings, got issues %+v, warnings %+v", rep.Issues, rep.Warnings)
		}
		rep = validate(t, withTools("0.5.0", "exec", "      platforms: [darwin/arm64, linux/amd64]\n"+tool(file("darwin/arm64", "https://example.com/tofu", ""))))
		if !hasMessage(rep.Warnings, "infrastructure.profiles.local.tools[0].files", "no download for linux/amd64;") {
			t.Fatalf("want a warning about linux/amd64 only, got %+v", rep.Warnings)
		}
	})

	t.Run("platforms needs Urumi 0.5.0", func(t *testing.T) {
		rep := validate(t, withTools("0.4.0", "exec", "      platforms: [linux/amd64]\n"))
		if !hasMessage(rep.Warnings, "metadata.minAppVersion", "platforms (>= 0.5.0)") {
			t.Fatalf("want a minAppVersion warning, got %+v", rep.Warnings)
		}
	})

	t.Run("refuses an unknown platform in platforms", func(t *testing.T) {
		if rep := validate(t, withTools("0.5.0", "exec", "      platforms: [plan9/amd64]\n")); rep.Valid {
			t.Error("want an error")
		}
	})

	t.Run("it needs Urumi 0.4.0", func(t *testing.T) {
		rep := validate(t, withTools("0.3.0", "exec", tool(allPlatforms)))
		if !hasMessage(rep.Warnings, "metadata.minAppVersion", "tools (>= 0.4.0)") {
			t.Fatalf("want a minAppVersion warning, got %+v", rep.Warnings)
		}
	})

	t.Run("only for profiles that run commands on the computer", func(t *testing.T) {
		rep := validate(t, withTools("0.4.0", "docker-compose", tool(allPlatforms)))
		if !hasMessage(rep.Issues, "infrastructure.profiles.local.tools", "exec or terraform") {
			t.Fatalf("want an error, got %+v", rep.Issues)
		}
	})

	t.Run("also listed in preflight.binaries is a warning", func(t *testing.T) {
		rep := validate(t, withTools("0.4.0", "exec", tool(allPlatforms)+"      preflight:\n        binaries:\n          - name: tofu\n"))
		if !hasMessage(rep.Warnings, "infrastructure.profiles.local.tools[0]", "preflight.binaries") {
			t.Fatalf("want a warning, got %+v", rep.Warnings)
		}
	})

	for name, files := range map[string]string{
		"an http address":            file("darwin/arm64", "http://example.com/tofu", ""),
		"no sha256":                  "            darwin/arm64:\n              url: https://example.com/tofu\n              size: 10\n",
		"a short sha256":             "            darwin/arm64:\n              url: https://example.com/tofu\n              sha256: abc\n              size: 10\n",
		"no size":                    "            darwin/arm64:\n              url: https://example.com/tofu\n              sha256: " + sha + "\n",
		"an unknown platform":        file("plan9/amd64", "https://example.com/tofu", ""),
		"a path outside the archive": file("darwin/arm64", "https://example.com/tofu.zip", "              path: ../tofu\n"),
		"a path for a plain program": file("darwin/arm64", "https://example.com/tofu", "              path: bin/tofu\n"),
		"no files":                   "          {}\n",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			manifest := withTools("0.4.0", "exec", tool(files))
			if name == "no files" {
				manifest = withTools("0.4.0", "exec", strings.TrimSuffix(tool(""), "\n")+" {}\n")
			}
			rep := validate(t, manifest)
			about := false
			for _, is := range rep.Issues {
				about = about || strings.Contains(is.Path, "tools") || strings.Contains(is.Message, "plan9")
			}
			if rep.Valid || !about {
				t.Errorf("want an error about the tool for %s, got %+v", name, rep.Issues)
			}
		})
	}

	t.Run("refuses a tool name with a folder", func(t *testing.T) {
		manifest := withTools("0.4.0", "exec", strings.Replace(tool(allPlatforms), "name: tofu", "name: bin/tofu", 1))
		if rep := validate(t, manifest); rep.Valid {
			t.Error("want an error")
		}
	})
}
