package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/pkg/driver"
)

// terraformGrace lets an interrupted terraform finish its current step and save its state.
const terraformGrace = time.Minute

// terraformRecord remembers which tool built a lab, so that the same one removes it after a restart.
type terraformRecord struct {
	Binary  string `json:"binary"`
	Version string `json:"version,omitempty"`
	// The process that built the lab. While it runs, the lab is not an orphan.
	OwnerPID   int    `json:"ownerPid,omitempty"`
	OwnerStart string `json:"ownerStart,omitempty"`
}

// ownedByOther reports whether another live process built this lab.
func (r terraformRecord) ownedByOther() bool {
	if r.OwnerPID == 0 || r.OwnerPID == os.Getpid() {
		return false
	}
	alive, mismatch, err := supervisor.CheckProcessAlive(r.OwnerPID, r.OwnerStart)
	return err != nil || (alive && !mismatch)
}

// terraformCLI runs terraform or tofu in a session's work folder.
type terraformCLI struct {
	terraformRecord
	workDir string
	env     []string
	log     driver.LogSink
}

type terraformOutput struct {
	Sensitive bool            `json:"sensitive"`
	Value     json.RawMessage `json:"value"`
}

func newTerraformCLI(session driver.SessionContext, rec terraformRecord, workDir string, log driver.LogSink) *terraformCLI {
	env := toolEnv(session, []string{"TF_CLI_CONFIG_FILE", "TF_PLUGIN_CACHE_DIR"}, nil)
	// These would point terraform at other state than the session's own.
	for name := range env {
		if name == "TF_WORKSPACE" || name == "TF_DATA_DIR" || strings.HasPrefix(name, "TF_CLI_ARGS") {
			delete(env, name)
		}
	}
	// A clean environment without HOME gets the session's empty one, so that terraform finds no
	// credential files of the user.
	if session.CleanEnv && env["HOME"] == "" && env["URUMI_SESSION_HOME"] != "" {
		env["HOME"] = env["URUMI_SESSION_HOME"]
	}
	env["TF_IN_AUTOMATION"] = "1"
	env["TF_INPUT"] = "0"
	return &terraformCLI{terraformRecord: rec, workDir: workDir, env: driver.BuildEnv(nil, nil, env), log: log}
}

func (c *terraformCLI) run(ctx context.Context, log driver.LogSink, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, c.Binary, args...)
	cmd.Dir = c.workDir
	cmd.Env = c.env
	// Terraform runs the pack's configuration, its providers and their local-exec commands, so it runs
	// in the session's sandbox. Only Terraform may use its work folder, which holds the lab's state.
	if p, ok := sandbox.FromContext(ctx); ok {
		p.Work = c.workDir
		if err := sandbox.CheckProgram(p, c.Binary); err != nil {
			return "", err
		}
		if err := sandbox.WrapWith(cmd, p); err != nil {
			return "", err
		}
	} else if err := sandbox.Wrap(ctx, cmd); err != nil {
		return "", err
	}
	out, err := runcmd.Run(ctx, cmd, runcmd.Options{Grace: terraformGrace, Interrupt: true, OnLine: log})
	if err != nil {
		return "", fmt.Errorf("%s %s failed: %w (%s)", filepath.Base(c.Binary), args[0], err, runcmd.Tail(out.Stderr))
	}
	return out.Stdout, nil
}

func (c *terraformCLI) step(ctx context.Context, args ...string) error {
	if c.log != nil {
		c.log(fmt.Sprintf("[terraform] running %s %s", filepath.Base(c.Binary), args[0]))
	}
	_, err := c.run(ctx, c.log, append(args, "-input=false", "-no-color")...)
	return err
}

func (c *terraformCLI) version(ctx context.Context) string {
	out, err := c.run(ctx, nil, "version", "-json")
	if err != nil {
		return ""
	}
	var v struct {
		Version string `json:"terraform_version"`
	}
	_ = json.Unmarshal([]byte(out), &v)
	return v.Version
}

func (c *terraformCLI) outputs(ctx context.Context) (map[string]terraformOutput, error) {
	raw, err := c.run(ctx, nil, "output", "-json", "-no-color")
	if err != nil {
		return nil, err
	}
	outs := make(map[string]terraformOutput)
	if err := json.Unmarshal([]byte(raw), &outs); err != nil {
		return nil, fmt.Errorf("parse %s output: %w", filepath.Base(c.Binary), err)
	}
	return outs, nil
}

func terraformRecordPath(sessionDir string) string {
	return filepath.Join(sessionDir, "tool.json")
}

func writeTerraformRecord(sessionDir string, rec terraformRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return os.WriteFile(terraformRecordPath(sessionDir), raw, 0o600)
}

// readTerraformRecord returns the tool that built a lab.
func readTerraformRecord(sessionDir string) (terraformRecord, error) {
	raw, err := os.ReadFile(terraformRecordPath(sessionDir))
	if err != nil {
		return terraformRecord{}, err
	}
	var rec terraformRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, fmt.Errorf("read %s: %w", terraformRecordPath(sessionDir), err)
	}
	if _, err := exec.LookPath(rec.Binary); err != nil {
		name := rec.Binary
		if rec.Version != "" {
			name += " (version " + rec.Version + ")"
		}
		return rec, fmt.Errorf("this lab was built with %s, which is not there any more", name)
	}
	return rec, nil
}
