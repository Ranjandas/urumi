package engine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// TargetExecFunc executes a hook command inside a provisioned target.
type TargetExecFunc func(ctx context.Context, targetID, cmd string, env map[string]string) (stdout, stderr string, exitCode int, err error)

// LogSink receives real-time hook progress and output lines.
type LogSink func(line string)

// HookOutputs aggregates dynamic environment variables and topology outputs emitted by hooks.
type HookOutputs struct {
	Env     map[string]string `json:"env"`
	Outputs map[string]any    `json:"outputs"`
}

// HookRunOptions configures hook execution with optional isolated session environment.
type HookRunOptions struct {
	Phase            string
	SessionID        string
	PackDir          string
	Hooks            []schema.HookSpec
	SessionEnv       map[string]string
	ProfileVars      map[string]string
	CleanEnv         bool
	SessionWorkspace string
	SessionHome      string
	InitialEnv       map[string]string
	InitialOutputs   map[string]any
	TargetExec       TargetExecFunc
	LogSink          LogSink
}

// RunHooks executes a list of lifecycle hooks sequentially with timeout, retry, and file-output support.
func RunHooks(
	ctx context.Context,
	phase string,
	sessionID string,
	packDir string,
	hooks []schema.HookSpec,
	initialEnv map[string]string,
	initialOutputs map[string]any,
	targetExec TargetExecFunc,
	logSink LogSink,
) (*HookOutputs, error) {
	return RunHooksWithOptions(ctx, HookRunOptions{
		Phase:          phase,
		SessionID:      sessionID,
		PackDir:        packDir,
		Hooks:          hooks,
		InitialEnv:     initialEnv,
		InitialOutputs: initialOutputs,
		TargetExec:     targetExec,
		LogSink:        logSink,
	})
}

// RunHooksWithOptions executes lifecycle hooks while honoring CleanEnv and SessionEnv isolation.
func RunHooksWithOptions(ctx context.Context, opts HookRunOptions) (*HookOutputs, error) {
	absPack, err := filepath.Abs(opts.PackDir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack dir: %w", err)
	}

	res := &HookOutputs{
		Env:     make(map[string]string, len(opts.InitialEnv)),
		Outputs: make(map[string]any, len(opts.InitialOutputs)),
	}
	maps.Copy(res.Env, opts.InitialEnv)
	maps.Copy(res.Outputs, opts.InitialOutputs)

	for _, h := range opts.Hooks {
		if err := runSingleHook(ctx, opts, absPack, h, res); err != nil {
			if h.ContinueOnError {
				if opts.LogSink != nil {
					opts.LogSink(fmt.Sprintf("[%s] hook %q failed (continuing): %v", opts.Phase, h.Name, err))
				}
				continue
			}
			return res, err
		}
	}
	return res, nil
}

func runSingleHook(
	ctx context.Context,
	opts HookRunOptions,
	packDir string,
	h schema.HookSpec,
	acc *HookOutputs,
) error {
	timeout := 60 * time.Second
	if h.Timeout != "" {
		parsed, err := time.ParseDuration(h.Timeout)
		if err != nil {
			return fmt.Errorf("hook %q invalid timeout %q: %w", h.Name, h.Timeout, err)
		}
		timeout = parsed
	}

	attempts := 1 + h.Retries
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if opts.LogSink != nil {
			opts.LogSink(fmt.Sprintf("[%s] running hook %q (attempt %d/%d)", opts.Phase, h.Name, attempt, attempts))
		}

		hookCtx, cancel := context.WithTimeout(ctx, timeout)
		err := executeHookAttempt(hookCtx, opts, packDir, h, acc)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("hook %q failed after %d attempt(s): %w", h.Name, attempts, lastErr)
}

func executeHookAttempt(
	ctx context.Context,
	opts HookRunOptions,
	packDir string,
	h schema.HookSpec,
	acc *HookOutputs,
) error {
	envMap := make(map[string]string, len(acc.Env)+len(acc.Outputs)+6)
	maps.Copy(envMap, acc.Env)
	for k, v := range FormatOutputsEnv(acc.Outputs) {
		envMap[k] = v
	}
	envMap["URUMI_SESSION_ID"] = opts.SessionID
	envMap["URUMI_PACK_DIR"] = packDir
	envMap["URUMI_PHASE"] = opts.Phase
	if opts.SessionWorkspace != "" {
		envMap["URUMI_SESSION_WORKSPACE"] = opts.SessionWorkspace
	}
	if opts.SessionHome != "" {
		envMap["URUMI_SESSION_HOME"] = opts.SessionHome
	}

	if h.Where == "target" {
		return executeTargetHook(ctx, opts, h, envMap, acc)
	}

	policy, hasPolicy := hookPolicy(ctx, opts, packDir)
	tmpDir := ""
	if sandbox.Enabled() && hasPolicy {
		// The sandbox hides the system's temp folder, so the hook's files go in the session's.
		if err := os.MkdirAll(policy.Tmp, 0o700); err != nil {
			return err
		}
		tmpDir = policy.Tmp
	}
	envFile, err := os.CreateTemp(tmpDir, "urumi-env-*")
	if err != nil {
		return fmt.Errorf("create URUMI_ENV_FILE: %w", err)
	}
	envFilePath := envFile.Name()
	_ = envFile.Close()
	defer os.Remove(envFilePath)

	outFile, err := os.CreateTemp(tmpDir, "urumi-out-*")
	if err != nil {
		return fmt.Errorf("create URUMI_OUTPUT_FILE: %w", err)
	}
	outFilePath := outFile.Name()
	_ = outFile.Close()
	defer os.Remove(outFilePath)

	envMap["URUMI_ENV_FILE"] = envFilePath
	envMap["URUMI_OUTPUT_FILE"] = outFilePath

	cmd, err := buildHostHookCmd(ctx, packDir, h.Run)
	if err != nil {
		return err
	}
	cmd.Dir = packDir
	var base []string
	if !opts.CleanEnv {
		base = os.Environ()
	}
	cmd.Env = driver.BuildEnv(base, nil, opts.ProfileVars, opts.SessionEnv, envMap)
	if hasPolicy {
		err = sandbox.WrapWith(cmd, policy)
	} else {
		err = sandbox.Wrap(ctx, cmd)
	}
	if err != nil {
		return err
	}

	out, runErr := runcmd.Run(ctx, cmd, runcmd.Options{Combined: true, OnLine: opts.LogSink})
	if runErr != nil {
		return fmt.Errorf("%w: %s", runErr, runcmd.Tail(out.Stdout))
	}

	if parsedEnv, err := parseKeyValueFile(envFilePath); err != nil {
		return fmt.Errorf("parse URUMI_ENV_FILE: %w", err)
	} else {
		for k, v := range parsedEnv {
			acc.Env[k] = v
		}
	}

	if parsedOut, err := parseOutputsFile(outFilePath); err != nil {
		return fmt.Errorf("parse URUMI_OUTPUT_FILE: %w", err)
	} else {
		for k, v := range parsedOut {
			acc.Outputs[k] = v
		}
	}
	return nil
}

// executeTargetHook runs a hook in a target. Like a host hook, it can set variables for later hooks in
// $URUMI_ENV_FILE and outputs in $URUMI_OUTPUT_FILE: both are new files in the target's temporary
// folder, which Urumi reads back and removes after the hook.
func executeTargetHook(ctx context.Context, opts HookRunOptions, h schema.HookSpec, envMap map[string]string, acc *HookOutputs) error {
	if opts.TargetExec == nil {
		return fmt.Errorf("target hook %q requires targetExec", h.Name)
	}
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	id := hex.EncodeToString(nonce)
	files := `d="${TMPDIR:-/tmp}"; URUMI_OUTPUT_FILE="$d/urumi-out-` + id + `"; URUMI_ENV_FILE="$d/urumi-env-` + id + `"; `
	prelude := files + `export URUMI_OUTPUT_FILE URUMI_ENV_FILE; : > "$URUMI_OUTPUT_FILE" && : > "$URUMI_ENV_FILE" || exit 1` + "\n"
	separator := "--urumi-" + id + "--"
	collect := files + `cat "$URUMI_OUTPUT_FILE" 2>/dev/null; echo; echo '` + separator + `'; cat "$URUMI_ENV_FILE" 2>/dev/null; rm -f "$URUMI_OUTPUT_FILE" "$URUMI_ENV_FILE"`

	targetEnv := driver.BuildEnvMap(nil, nil, opts.ProfileVars, envMap)
	stdout, stderr, exitCode, err := opts.TargetExec(ctx, h.Target, prelude+h.Run, targetEnv)
	if opts.LogSink != nil {
		emitLines(opts.LogSink, stdout)
		emitLines(opts.LogSink, stderr)
	}
	// Read the files back, and remove them, whether or not the hook worked.
	reply, _, collectExit, collectErr := opts.TargetExec(ctx, h.Target, collect, targetEnv)
	if err != nil {
		return err
	}
	if exitCode != 0 {
		return fmt.Errorf("target hook exited with status %d", exitCode)
	}
	if collectErr != nil || collectExit != 0 {
		return fmt.Errorf("read the target hook's outputs: exit %d %v", collectExit, collectErr)
	}
	out, env, ok := strings.Cut(reply, "\n"+separator+"\n")
	if !ok {
		return fmt.Errorf("read the target hook's outputs: unexpected reply")
	}
	parsedEnv, err := parseKeyValue([]byte(env))
	if err != nil {
		return fmt.Errorf("parse URUMI_ENV_FILE: %w", err)
	}
	parsedOut, err := parseOutputs([]byte(out))
	if err != nil {
		return fmt.Errorf("parse URUMI_OUTPUT_FILE: %w", err)
	}
	maps.Copy(acc.Env, parsedEnv)
	maps.Copy(acc.Outputs, parsedOut)
	return nil
}

// hookPolicy returns the sandbox policy for a host hook: the one in ctx, or one made from the
// session's folders.
func hookPolicy(ctx context.Context, opts HookRunOptions, packDir string) (sandbox.Policy, bool) {
	if p, ok := sandbox.FromContext(ctx); ok {
		return p, true
	}
	if opts.SessionWorkspace == "" {
		return sandbox.Policy{}, false
	}
	return sandbox.ForSession(filepath.Dir(opts.SessionWorkspace), packDir), true
}

func buildHostHookCmd(ctx context.Context, packDir, rawRun string) (*exec.Cmd, error) {
	trimmed := strings.TrimSpace(rawRun)
	if strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, "../") {
		cleaned := filepath.Clean(filepath.Join(packDir, trimmed))
		rel, err := filepath.Rel(packDir, cleaned)
		if err != nil || strings.HasPrefix(rel, "..") {
			return nil, fmt.Errorf("hook script %q escapes pack directory", rawRun)
		}
		return driver.ScriptCommand(ctx, cleaned), nil
	}
	return exec.CommandContext(ctx, "sh", "-c", trimmed), nil
}

// readHookFile reads a file that a hook wrote for Urumi. The hook can replace it with a link, which must
// not lead to a file that the hook can't read itself.
func readHookFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(filepath.Base(path))
}

func parseKeyValueFile(path string) (map[string]string, error) {
	raw, err := readHookFile(path)
	if err != nil {
		return nil, err
	}
	return parseKeyValue(raw)
}

func parseKeyValue(raw []byte) (map[string]string, error) {
	res := make(map[string]string)
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			return nil, fmt.Errorf("invalid KEY=VALUE line %q", line)
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		res[key] = val
	}
	return res, sc.Err()
}

func parseOutputsFile(path string) (map[string]any, error) {
	raw, err := readHookFile(path)
	if err != nil {
		return nil, err
	}
	return parseOutputs(raw)
}

func parseOutputs(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	if trimmed[0] == '{' {
		var obj map[string]any
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, err
		}
		return obj, nil
	}
	kv, err := parseKeyValue(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(kv))
	for k, v := range kv {
		out[k] = v
	}
	return out, nil
}

func emitLines(sink LogSink, text string) {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		sink(sc.Text())
	}
}
