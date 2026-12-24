package grader

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/tmpl"
	"github.com/Ranjandas/urumi/internal/shellquote"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

type gradeExecEnv struct {
	Vars     map[string]string
	HostBase map[string]string
	CleanEnv bool
	// RawPath is a file check's path as the pack wrote it, before its templates were filled in.
	RawPath string
}

func (g gradeExecEnv) urumiKeys() map[string]string {
	out := make(map[string]string)
	for _, src := range []map[string]string{g.HostBase, g.Vars} {
		for k, v := range src {
			if strings.HasPrefix(k, "URUMI_SESSION_") {
				out[k] = v
			}
		}
	}
	return out
}

func (g gradeExecEnv) mergedHostEnv() map[string]string {
	return driver.BuildEnvMap(nil, nil, g.HostBase, g.Vars, g.urumiKeys())
}

// defaultCheckTimeout limits each check of a question that sets no grading.timeout, so a command that
// hangs, such as a plan waiting on an endpoint that never answers, can't stall grading. Tests shorten it.
var defaultCheckTimeout = 2 * time.Minute

// runCheck runs one check under the question's time limit, or defaultCheckTimeout without one.
func runCheck(
	ctx context.Context,
	packDir string,
	defaultTarget string,
	qTimeout time.Duration,
	chk schema.CheckSpec,
	rc engine.RuntimeContext,
	env map[string]string,
	hostBase map[string]string,
	cleanEnv bool,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
	scrubber *Scrubber,
) CheckResult {
	limit := qTimeout
	if limit <= 0 {
		limit = defaultCheckTimeout
	}
	checkCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	res := runCheckSafely(chk, scrubber, func() CheckResult {
		return runCheckUnscrubbed(checkCtx, packDir, defaultTarget, chk, rc, env, hostBase, cleanEnv, drv, targets, scrubber)
	})
	if ctx.Err() == nil && errors.Is(checkCtx.Err(), context.DeadlineExceeded) && !res.Passed {
		msg := fmt.Sprintf("the check did not finish within %s; it was stopped (set grading.timeout on the question to change the limit)", limit)
		res.Status = CheckStatusError
		res.Score = 0
		res.Got = msg
		res.Error = msg
	}
	if scrubber != nil {
		res = scrubber.ScrubCheckResult(res)
	}
	return res
}

// runCheckSafely turns a crash in a check into an error of that check, so that the others are still graded. Checks
// read files that people write in the lab, and those can have anything in them.
func runCheckSafely(chk schema.CheckSpec, scrubber *Scrubber, run func() CheckResult) (res CheckResult) {
	defer func() {
		crash := recover()
		if crash == nil {
			return
		}
		msg := fmt.Sprintf("Urumi crashed while it ran this check: %v", crash)
		slog.Error("crash", "doing", "run a check", "check", chk.ID, "error", scrubber.ScrubString(msg), "stack", string(debug.Stack()))
		maxScore := chk.Weight
		if maxScore <= 0 {
			maxScore = 100
		}
		res = CheckResult{
			CheckID:     chk.ID,
			Description: chk.Description,
			Status:      CheckStatusError,
			MaxScore:    maxScore,
			Ran:         chk.Probe,
			Expected:    "the check runs",
			Got:         msg,
			Error:       msg,
		}
	}()
	return run()
}

func runCheckUnscrubbed(
	ctx context.Context,
	packDir string,
	defaultTarget string,
	chk schema.CheckSpec,
	rc engine.RuntimeContext,
	env map[string]string,
	hostBase map[string]string,
	cleanEnv bool,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
	scrubber *Scrubber,
) CheckResult {
	start := time.Now()
	maxScore := chk.Weight
	if maxScore <= 0 {
		maxScore = 100
	}

	checkEnv := env
	if len(chk.EnvFrom) > 0 {
		var err error
		checkEnv, err = ResolveEnvFromWithOptions(ctx, chk.EnvFrom, rc, env, hostBase, cleanEnv, drv, targets, scrubber)
		if err != nil {
			return CheckResult{
				CheckID:     chk.ID,
				Description: chk.Description,
				Status:      CheckStatusError,
				MaxScore:    maxScore,
				Ran:         chk.Probe,
				Expected:    "required credentials available",
				Got:         err.Error(),
				Error:       err.Error(),
				DurationMs:  time.Since(start).Milliseconds(),
			}
		}
	}

	renderedChk, err := renderCheckSpec(chk, rc, checkEnv)
	if err != nil {
		return CheckResult{
			CheckID:     chk.ID,
			Description: chk.Description,
			Status:      CheckStatusError,
			MaxScore:    maxScore,
			Ran:         chk.Probe,
			Expected:    "valid check template",
			Got:         err.Error(),
			Error:       err.Error(),
			DurationMs:  time.Since(start).Milliseconds(),
		}
	}

	if renderedChk.Target == "" {
		renderedChk.Target = defaultTarget
	}

	execEnv := gradeExecEnv{
		Vars:     checkEnv,
		HostBase: hostBase,
		CleanEnv: cleanEnv,
		RawPath:  chk.Path,
	}

	// Custom JSON-emitting script probe handles its own score/pass payload.
	if strings.EqualFold(renderedChk.Probe, "script") {
		res := runScriptProbe(ctx, packDir, renderedChk, execEnv, drv, targets, scrubber)
		res.CheckID = chk.ID
		res.Description = chk.Description
		res.MaxScore = maxScore
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	data, ranLabel, err := executeProbe(ctx, renderedChk, execEnv, drv, targets)
	var failed failure
	if errors.As(err, &failed) {
		res := failed.result(ranLabel)
		res.CheckID = chk.ID
		res.Description = chk.Description
		res.MaxScore = maxScore
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}
	if err != nil {
		return CheckResult{
			CheckID:     chk.ID,
			Description: chk.Description,
			Status:      CheckStatusError,
			MaxScore:    maxScore,
			Ran:         ranLabel,
			Expected:    "probe execution succeeds",
			Got:         err.Error(),
			Error:       err.Error(),
			DurationMs:  time.Since(start).Milliseconds(),
		}
	}

	passed, expStr, gotStr, err := evaluateAssertions(ctx, data, renderedChk.Assert, scrubber)
	durMs := time.Since(start).Milliseconds()
	if err != nil {
		return CheckResult{
			CheckID:     chk.ID,
			Description: chk.Description,
			Status:      CheckStatusError,
			MaxScore:    maxScore,
			Ran:         ranLabel,
			Expected:    expStr,
			Got:         gotStr,
			Error:       err.Error(),
			DurationMs:  durMs,
		}
	}

	score := 0.0
	if passed {
		score = maxScore
	} else if strings.EqualFold(renderedChk.Probe, "command") {
		if reason := commandFailureReason(data, renderedChk.Assert, gotStr, scrubber); reason != "" {
			if gotStr != "" {
				gotStr += " — " + reason
			} else {
				gotStr = reason
			}
		}
	}

	return CheckResult{
		CheckID:     chk.ID,
		Description: chk.Description,
		Status:      statusForPassed(passed),
		Passed:      passed,
		Score:       score,
		MaxScore:    maxScore,
		Ran:         ranLabel,
		Expected:    expStr,
		Got:         gotStr,
		DurationMs:  durMs,
	}
}

var ansiEscapeRE = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// commandFailureReason extracts a short, scrubbed tail of stderr/stdout from a failed
// command check so failure reasons printed by pack scripts (e.g. `fail "..."`) appear in
// score reports and exports. Streams already present in the assertion result are omitted,
// and stdout is omitted when parsing succeeded so large structured payloads (e.g. Terraform
// state JSON) are not dumped into Got.
func commandFailureReason(data map[string]any, assertMap map[string]any, gotStr string, scrubber *Scrubber) string {
	skipStderr := assertMentionsStream(assertMap, gotStr, "stderr")
	skipStdout := data["parsed"] != nil || assertMentionsStream(assertMap, gotStr, "stdout") || assertMentionsStream(assertMap, gotStr, "raw_stdout")

	var parts []string
	if !skipStderr {
		if s, ok := data["stderr"].(string); ok {
			if cleaned := cleanFailureStream(s, scrubber); cleaned != "" {
				parts = append(parts, cleaned)
			}
		}
	}
	if !skipStdout {
		if s, ok := data["raw_stdout"].(string); ok {
			if cleaned := cleanFailureStream(s, scrubber); cleaned != "" {
				parts = append(parts, cleaned)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n")
}

func assertMentionsStream(assertMap map[string]any, gotStr, name string) bool {
	if _, ok := assertMap[name]; ok {
		return true
	}
	return strings.Contains(gotStr, name+"=")
}

func cleanFailureStream(s string, scrubber *Scrubber) string {
	// Strip ANSI codes before scrubbing so colour codes inside a secret cannot defeat redaction.
	s = ansiEscapeRE.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if scrubber != nil {
		s = scrubber.ScrubString(s)
	}
	return truncateTail(s, 400)
}

func truncateTail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return "..." + s[start:]
}

func executeProbe(
	ctx context.Context,
	chk schema.CheckSpec,
	env gradeExecEnv,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
) (map[string]any, string, error) {
	switch strings.ToLower(strings.TrimSpace(chk.Probe)) {
	case "command":
		return probeCommand(ctx, chk, env, drv, targets)
	case "file":
		return probeFile(ctx, chk, env, drv, targets)
	case "http":
		return probeHTTP(ctx, chk, targets)
	case "port", "tcp":
		return probePort(ctx, chk, targets)
	case "dns":
		return probeDNS(ctx, chk)
	case "service":
		return probeService(ctx, chk, env, drv, targets)
	case "process":
		return probeProcess(ctx, chk, env, drv, targets)
	case "package":
		return probePackage(ctx, chk, env, drv, targets)
	case "user":
		return probeUser(ctx, chk, env, drv, targets)
	case "group":
		return probeGroup(ctx, chk, env, drv, targets)
	case "env":
		return probeEnv(ctx, chk, env, drv, targets)
	default:
		return nil, chk.Probe, fmt.Errorf("unsupported probe type %q", chk.Probe)
	}
}

func probeCommand(
	ctx context.Context,
	chk schema.CheckSpec,
	env gradeExecEnv,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, chk.Cmd)
	if !IsSupportedParseFormat(chk.Parse) {
		return nil, ran, fmt.Errorf("unsupported parse format %q", chk.Parse)
	}
	stdout, stderr, exitCode, durMs, err := execCommandRaw(
		ctx, chk.Where, chk.Target, chk.Cmd, chk.Workdir, chk.SourceFiles, chk.LoginShell, env, drv, targets,
	)
	if err != nil {
		return nil, ran, err
	}

	var stdoutVal any = stdout
	var parsed any
	if chk.Parse != "" {
		if parsedVal, pErr := ParseContent(chk.Parse, stdout); pErr == nil {
			parsed = parsedVal
			stdoutVal = parsedVal
		}
	}

	return map[string]any{
		"exit_code":   exitCode,
		"stdout":      stdoutVal,
		"raw_stdout":  stdout,
		"parsed":      parsed,
		"stderr":      stderr,
		"duration_ms": durMs,
	}, ran, nil
}

func probeFile(
	ctx context.Context,
	chk schema.CheckSpec,
	env gradeExecEnv,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, "file "+chk.Path)
	out := map[string]any{
		"exists": false,
		"path":   chk.Path,
	}
	if !IsSupportedParseFormat(chk.Parse) {
		return nil, ran, fmt.Errorf("unsupported parse format %q", chk.Parse)
	}

	if chk.Where == "host" || chk.Target == "" {
		return probeLocalFile(ctx, chk, env.RawPath, ran, out)
	}

	if drv == nil {
		return nil, ran, fmt.Errorf("driver required for target %q", chk.Target)
	}
	target, ok := targets[chk.Target]
	if !ok {
		return nil, ran, fmt.Errorf("unknown target %q", chk.Target)
	}

	if target.Transport.Type == "docker-exec" || target.Transport.Type == "ssh" {
		return probeFileViaExec(ctx, chk, env, drv, target, ran, out)
	}
	if driver.IsHostTarget(target) {
		chk.Path = hostTargetPath(target, chk.Path)
		return probeLocalFile(ctx, chk, env.RawPath, ran, out)
	}

	tfs, fsErr := drv.FileSystem(ctx, target)
	if fsErr == nil && tfs != nil {
		st, statErr := tfs.Stat(ctx, chk.Path)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) || strings.Contains(strings.ToLower(statErr.Error()), "no such file") || strings.Contains(strings.ToLower(statErr.Error()), "not found") || strings.Contains(strings.ToLower(statErr.Error()), "does not exist") {
				return out, ran, nil
			}
			return nil, ran, statErr
		}
		out["exists"] = true
		if st.IsDir {
			out["type"] = "dir"
		} else {
			out["type"] = "file"
		}
		out["mode"] = st.Mode
		out["size"] = st.Size
		out["owner"] = st.Owner
		out["group"] = st.Group

		if !st.IsDir {
			rawBytes, readErr := tfs.ReadFile(ctx, chk.Path)
			if readErr != nil {
				return nil, ran, readErr
			}
			if len(rawBytes) > sandbox.MaxCheckedFile {
				sum := sha256.Sum256(rawBytes)
				out["sha256"] = hex.EncodeToString(sum[:])
				if err := tooLargeForCheck(chk); err != nil {
					return nil, ran, err
				}
			} else {
				populateFileContent(out, rawBytes, chk.Parse)
			}
		}
		// Best-effort symlink target lookup when supported on target.
		if linkOut, _, code, _, eErr := execCommandRaw(ctx, "target", chk.Target, fmt.Sprintf("readlink %s", shellquote.Quote(chk.Path)), "", nil, false, env, drv, targets); eErr == nil && code == 0 {
			out["type"] = "symlink"
			out["linked_to"] = strings.TrimSpace(linkOut)
		}
		return out, ran, nil
	}

	return nil, ran, fmt.Errorf("filesystem unavailable on target %q: %v", chk.Target, fsErr)
}

// hostTargetPath is where path is on this computer. A relative path starts in the target's editor folder.
func hostTargetPath(target driver.TargetEndpoint, path string) string {
	if filepath.IsAbs(path) || target.Capabilities.Editor == nil || target.Capabilities.Editor.RootPath == "" {
		return path
	}
	return filepath.Join(target.Capabilities.Editor.RootPath, path)
}

// probeLocalFile looks at a file on this computer, within what the person agreed to.
func probeLocalFile(ctx context.Context, chk schema.CheckSpec, rawPath, ran string, out map[string]any) (map[string]any, string, error) {
	policy, err := sandbox.CheckPolicy(ctx)
	if err != nil {
		return nil, ran, err
	}
	f, err := policy.CheckFile(rawPath, chk.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, ran, nil
		}
		return nil, ran, err
	}
	err = fillLocalFileMetadata(out, f, chk.Parse)
	if errors.Is(err, sandbox.ErrTooLarge) {
		return out, ran, tooLargeForCheck(chk)
	}
	if err != nil && testsContent(chk.Assert) {
		return nil, ran, fmt.Errorf("read file %q: %w", chk.Path, err)
	}
	return out, ran, nil
}

func probeFileViaExec(
	ctx context.Context,
	chk schema.CheckSpec,
	env gradeExecEnv,
	drv driver.Driver,
	target driver.TargetEndpoint,
	ran string,
	out map[string]any,
) (map[string]any, string, error) {
	const statScript = `p=$1
if [ -z "$p" ]; then
  echo "file path is required" >&2
  exit 4
fi
has_tool=0
command -v stat >/dev/null 2>&1 && has_tool=1
command -v ls >/dev/null 2>&1 && has_tool=1
if [ "$has_tool" -eq 0 ]; then
  echo "neither stat nor ls found on target" >&2
  exit 3
fi
meta_err=""
if out=$(stat -c '%F|%a|%s|%U|%G' -- "$p" 2>&1); then
  printf 'STAT|%s\n' "$out"
elif out=$(stat -f '%HT|%Mp%Lp|%z|%Su|%Sg' -- "$p" 2>&1); then
  printf 'STAT|%s\n' "$out"
else
  meta_err="$out"
  if out=$(ls -ld -- "$p" 2>&1); then
    printf 'LS|%s\n' "$out"
  else
    [ -n "$out" ] && meta_err="$out"
    case "$meta_err" in
      *[Pp]ermission\ denied*|*[Oo]peration\ not\ permitted*)
        printf '%s\n' "$meta_err" >&2
        exit 4
        ;;
    esac
    if [ ! -e "$p" ] && [ ! -L "$p" ]; then
      exit 2
    fi
    printf '%s\n' "$meta_err" >&2
    exit 4
  fi
fi
if [ -L "$p" ]; then
  link=""
  if command -v readlink >/dev/null 2>&1; then
    link=$(readlink -- "$p" 2>/dev/null || readlink "$p" 2>/dev/null || true)
  fi
  [ -n "$link" ] && printf 'LINK|%s\n' "$link"
fi
if [ -f "$p" ]; then
  printf 'READABLE|1\n'
fi`

	workdir := chk.Workdir
	if workdir == "" && !strings.HasPrefix(chk.Path, "/") && target.Transport.Workdir == "" && target.Capabilities.Editor != nil {
		workdir = target.Capabilities.Editor.RootPath
	}

	res, err := drv.Exec(ctx, target, driver.ExecRequest{
		Cmd:     "sh",
		Args:    []string{"-c", statScript, "urumi-file", chk.Path},
		Workdir: workdir,
		Env:     env.Vars,
	})
	if err != nil {
		return nil, ran, err
	}
	switch res.ExitCode {
	case 0:
	case 2:
		return out, ran, nil
	case 3:
		return nil, ran, fmt.Errorf("file probe on target %q requires stat or ls", target.ID)
	default:
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", res.ExitCode)
		}
		return nil, ran, fmt.Errorf("file probe %q on target %q failed: %s", chk.Path, target.ID, msg)
	}

	var (
		fileType string
		mode     string
		size     int64
		owner    string
		group    string
		linkedTo string
		readable bool
		gotMeta  bool
	)
	for _, line := range strings.Split(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "STAT|"):
			ft, md, sz, ow, gr, ok := parseStatLine(strings.TrimPrefix(line, "STAT|"))
			if !ok {
				return nil, ran, fmt.Errorf("file probe %q on target %q returned unparseable stat output %q", chk.Path, target.ID, line)
			}
			fileType, mode, size, owner, group, gotMeta = ft, md, sz, ow, gr, true
		case strings.HasPrefix(line, "LS|"):
			ft, md, sz, ow, gr, lnk, ok := parseLSLine(strings.TrimPrefix(line, "LS|"))
			if !ok {
				return nil, ran, fmt.Errorf("file probe %q on target %q returned unparseable ls output %q", chk.Path, target.ID, line)
			}
			fileType, mode, size, owner, group, gotMeta = ft, md, sz, ow, gr, true
			if linkedTo == "" && lnk != "" {
				linkedTo = lnk
			}
		case strings.HasPrefix(line, "LINK|"):
			linkedTo = strings.TrimPrefix(line, "LINK|")
		case line == "READABLE|1":
			readable = true
		}
	}
	if !gotMeta {
		return nil, ran, fmt.Errorf("file probe %q on target %q returned no metadata", chk.Path, target.ID)
	}

	out["exists"] = true
	out["type"] = fileType
	out["mode"] = mode
	out["size"] = size
	out["owner"] = owner
	out["group"] = group
	if fileType == "symlink" || linkedTo != "" {
		out["type"] = "symlink"
		if linkedTo != "" {
			out["linked_to"] = linkedTo
		}
	}

	if readable {
		// The content of a large file would not fit in the output, so only its checksum is read.
		const readScript = `p=$1
if [ "$(wc -c < "$p")" -gt "$2" ]; then
  printf 'SHA\n'
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum < "$p"
  else
    shasum -a 256 < "$p"
  fi
elif command -v base64 >/dev/null 2>&1; then
  printf 'B64\n'
  base64 < "$p"
else
  printf 'RAW\n'
  cat < "$p"
fi`
		readRes, readErr := drv.Exec(ctx, target, driver.ExecRequest{
			Cmd:     "sh",
			Args:    []string{"-c", readScript, "urumi-file", chk.Path, strconv.Itoa(sandbox.MaxCheckedFile)},
			Workdir: workdir,
			Env:     env.Vars,
		})
		if readErr != nil {
			return nil, ran, readErr
		}
		if readRes.ExitCode != 0 && !testsContent(chk.Assert) {
			return out, ran, nil
		}
		if readRes.ExitCode != 0 {
			msg := strings.TrimSpace(readRes.Stderr)
			if msg == "" {
				msg = fmt.Sprintf("exit code %d", readRes.ExitCode)
			}
			return nil, ran, fmt.Errorf("read file %q on target %q failed: %s", chk.Path, target.ID, msg)
		}
		if sum, ok := strings.CutPrefix(readRes.Stdout, "SHA\n"); ok {
			out["sha256"], _, _ = strings.Cut(strings.TrimSpace(sum), " ")
			return out, ran, tooLargeForCheck(chk)
		}
		rawBytes, err := decodeExecFilePayload(readRes.Stdout)
		if err != nil {
			return nil, ran, fmt.Errorf("decode file %q on target %q: %w", chk.Path, target.ID, err)
		}
		populateFileContent(out, rawBytes, chk.Parse)
	}
	return out, ran, nil
}

func decodeExecFilePayload(payload string) ([]byte, error) {
	if strings.HasPrefix(payload, "B64\n") {
		encoded := strings.TrimPrefix(payload, "B64\n")
		encoded = strings.NewReplacer("\r", "", "\n", "").Replace(encoded)
		return base64.StdEncoding.DecodeString(encoded)
	}
	if strings.HasPrefix(payload, "B64\r\n") {
		encoded := strings.TrimPrefix(payload, "B64\r\n")
		encoded = strings.NewReplacer("\r", "", "\n", "").Replace(encoded)
		return base64.StdEncoding.DecodeString(encoded)
	}
	if strings.HasPrefix(payload, "RAW\n") {
		return []byte(strings.TrimPrefix(payload, "RAW\n")), nil
	}
	if strings.HasPrefix(payload, "RAW\r\n") {
		return []byte(strings.TrimPrefix(payload, "RAW\r\n")), nil
	}
	return []byte(payload), nil
}

func populateFileContent(out map[string]any, rawBytes []byte, parseFmt string) {
	sum := sha256.Sum256(rawBytes)
	out["sha256"] = hex.EncodeToString(sum[:])
	rawStr := string(rawBytes)
	out["raw_content"] = rawStr
	if parseFmt != "" {
		if parsed, pErr := ParseContent(parseFmt, rawStr); pErr == nil {
			out["content"] = parsed
			out["parsed"] = parsed
		} else {
			out["content"] = rawStr
		}
	} else {
		out["content"] = rawStr
	}
}

func parseStatLine(line string) (fileType, mode string, size int64, owner, group string, ok bool) {
	parts := strings.Split(line, "|")
	if len(parts) != 5 {
		return "", "", 0, "", "", false
	}
	lowerType := strings.ToLower(strings.TrimSpace(parts[0]))
	switch {
	case strings.Contains(lowerType, "directory"):
		fileType = "dir"
	case strings.Contains(lowerType, "symbolic link"):
		fileType = "symlink"
	default:
		fileType = "file"
	}
	perm, err := strconv.ParseUint(strings.TrimSpace(parts[1]), 8, 32)
	if err != nil {
		return "", "", 0, "", "", false
	}
	mode = fmt.Sprintf("%04o", perm)
	sz, err := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
	if err != nil {
		return "", "", 0, "", "", false
	}
	owner = strings.TrimSpace(parts[3])
	group = strings.TrimSpace(parts[4])
	return fileType, mode, sz, owner, group, true
}

func parseLSLine(line string) (fileType, mode string, size int64, owner, group, linkedTo string, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 6 {
		return "", "", 0, "", "", "", false
	}
	permToken := fields[0]
	if len(permToken) < 10 {
		return "", "", 0, "", "", "", false
	}
	switch permToken[0] {
	case 'd':
		fileType = "dir"
	case 'l':
		fileType = "symlink"
	default:
		fileType = "file"
	}
	perm, err := parseSymbolicMode(permToken[1:10])
	if err != nil {
		return "", "", 0, "", "", "", false
	}
	mode = fmt.Sprintf("%04o", perm)
	owner = fields[2]
	group = fields[3]
	if sz, err := strconv.ParseInt(fields[4], 10, 64); err == nil {
		size = sz
	}
	if fileType == "symlink" {
		if idx := strings.Index(line, " -> "); idx >= 0 {
			linkedTo = line[idx+4:]
		}
	}
	return fileType, mode, size, owner, group, linkedTo, true
}

func parseSymbolicMode(rwx string) (uint64, error) {
	if len(rwx) != 9 {
		return 0, fmt.Errorf("invalid symbolic mode %q", rwx)
	}
	var mode uint64
	if rwx[0] == 'r' {
		mode |= 0o400
	}
	if rwx[1] == 'w' {
		mode |= 0o200
	}
	switch rwx[2] {
	case 'x':
		mode |= 0o100
	case 's':
		mode |= 0o4100
	case 'S':
		mode |= 0o4000
	}
	if rwx[3] == 'r' {
		mode |= 0o040
	}
	if rwx[4] == 'w' {
		mode |= 0o020
	}
	switch rwx[5] {
	case 'x':
		mode |= 0o010
	case 's':
		mode |= 0o2010
	case 'S':
		mode |= 0o2000
	}
	if rwx[6] == 'r' {
		mode |= 0o004
	}
	if rwx[7] == 'w' {
		mode |= 0o002
	}
	switch rwx[8] {
	case 'x':
		mode |= 0o001
	case 't':
		mode |= 0o1001
	case 'T':
		mode |= 0o1000
	}
	return mode, nil
}

// testsContent reports whether an assert tests what is in a file. Only then does a file that can't be read stop the
// check: a task may ask for a file that nobody can read, and check only its mode.
func testsContent(assert map[string]any) bool {
	return mentions(assert, "content", "raw_content", "parsed", "sha256")
}

// fileMode returns a file's permission bits as stat prints them, with setuid, setgid and sticky.
func fileMode(m os.FileMode) string {
	bits := uint32(m.Perm())
	for flag, bit := range map[os.FileMode]uint32{os.ModeSetuid: 0o4000, os.ModeSetgid: 0o2000, os.ModeSticky: 0o1000} {
		if m&flag != 0 {
			bits |= bit
		}
	}
	return fmt.Sprintf("%04o", bits)
}

// tooLargeForCheck returns an error if a check needs the content of a file that is too large to read. The
// checksum is known, so a check that only needs that one goes on.
func tooLargeForCheck(chk schema.CheckSpec) error {
	if !mentions(chk.Assert, "content", "raw_content", "parsed") {
		return nil
	}
	return fmt.Errorf("read file %q: %w. Check its sha256, or search it with a command check", chk.Path, sandbox.ErrTooLarge)
}

// fillLocalFileMetadata fills in out, and returns an error if the file is there but can't be read. For
// sandbox.ErrTooLarge, out has everything but the content.
func fillLocalFileMetadata(out map[string]any, f sandbox.CheckedFile, parseFmt string) error {
	linfo := f.Info
	out["exists"] = true
	out["mode"] = fileMode(linfo.Mode())
	out["size"] = linfo.Size()
	if owner, group := lookupFileOwnerGroup(linfo); owner != "" || group != "" {
		out["owner"] = owner
		out["group"] = group
	}

	switch {
	case linfo.Mode()&os.ModeSymlink != 0:
		out["type"] = "symlink"
		if f.Link != "" {
			out["linked_to"] = f.Link
		}
	case linfo.IsDir():
		out["type"] = "dir"
	default:
		out["type"] = "file"
	}

	rawBytes, err := f.Read()
	if errors.Is(err, sandbox.ErrTooLarge) {
		sum, sumErr := f.SHA256()
		if sumErr != nil {
			return sumErr
		}
		out["sha256"] = sum
		return err
	}
	if errors.Is(err, sandbox.ErrNotRegular) || linfo.Mode()&os.ModeSymlink != 0 && errors.Is(err, os.ErrNotExist) {
		return nil // a folder, a pipe, or a link to one or to nothing, has no content
	}
	if err != nil {
		return err
	}
	populateFileContent(out, rawBytes, parseFmt)
	return nil
}

func probeHTTP(ctx context.Context, chk schema.CheckSpec, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	method := strings.ToUpper(strings.TrimSpace(chk.Method))
	if method == "" {
		method = http.MethodGet
	}
	ran := fmt.Sprintf("%s %s", method, chk.URL)
	if !IsSupportedParseFormat(chk.Parse) {
		return nil, ran, fmt.Errorf("unsupported parse format %q", chk.Parse)
	}

	var bodyReader io.Reader
	if chk.Body != "" {
		bodyReader = strings.NewReader(chk.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, chk.URL, bodyReader)
	if err != nil {
		return nil, ran, err
	}
	if (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.Hostname() == "" {
		return nil, ran, fmt.Errorf("the check's url %q must start with http:// or https:// and name a host", chk.URL)
	}
	for k, v := range chk.Headers {
		req.Header.Set(k, v)
	}

	network, err := checkNetwork(ctx, targets)
	if err != nil {
		return nil, ran, err
	}
	if err := network.CheckHost(req.URL.Hostname()); err != nil {
		return nil, ran, err
	}
	wait := waitWithin(ctx, httpWait)
	client := network.Client(wait)
	start := time.Now()
	// What a check says about an answer can't hold without one, so it fails. Only a check that tests reachable goes on.
	unanswered := func(err error) (map[string]any, string, error) {
		var badAddr *net.AddrError
		if ctx.Err() != nil || errors.Is(err, sandbox.ErrNotAllowed) || errors.As(err, &badAddr) || strings.Contains(err.Error(), "invalid header field") {
			return nil, ran, err
		}
		failed := &unansweredError{host: req.URL.Host, reason: unansweredReason(err, wait)}
		if !mentions(chk.Assert, "reachable") {
			return nil, ran, failed
		}
		return map[string]any{
			"reachable":   false,
			"error":       failed.reason,
			"status":      0,
			"headers":     map[string]any{},
			"body":        "",
			"raw_body":    "",
			"parsed":      nil,
			"duration_ms": time.Since(start).Milliseconds(),
		}, ran, nil
	}
	resp, err := client.Do(req)
	durMs := time.Since(start).Milliseconds()
	if err != nil {
		return unanswered(err)
	}
	defer resp.Body.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return unanswered(err)
	}
	rawBody := string(rawBytes)

	headers := make(map[string]any, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headers[strings.ToLower(k)] = vals[0]
		}
	}

	var bodyVal any = rawBody
	var parsed any
	if chk.Parse != "" {
		if parsedVal, pErr := ParseContent(chk.Parse, rawBody); pErr == nil {
			parsed = parsedVal
			bodyVal = parsedVal
		}
	}

	return map[string]any{
		"reachable":   true,
		"error":       "",
		"status":      resp.StatusCode,
		"headers":     headers,
		"body":        bodyVal,
		"raw_body":    rawBody,
		"parsed":      parsed,
		"duration_ms": durMs,
	}, ran, nil
}

// httpWait is how long an http check waits for the whole answer. Tests shorten it.
var httpWait = 15 * time.Second

// waitWithin returns limit, or a little less than the time ctx has left. A server that doesn't answer in a check with
// a short grading.timeout then fails the check. Running into the check's own limit would make it an error.
func waitWithin(ctx context.Context, limit time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)*9/10)
	}
	return max(limit, time.Millisecond)
}

// unansweredError says that no server gave a whole answer to an http check.
type unansweredError struct {
	host, reason string
}

func (e *unansweredError) Error() string {
	return fmt.Sprintf("no answer from %s: %s", e.host, e.reason)
}

func (e *unansweredError) result(ran string) CheckResult {
	return CheckResult{
		Status:   CheckStatusFailed,
		Ran:      ran,
		Expected: "an answer from " + e.host,
		Got:      e.Error(),
	}
}

// unansweredReason leaves out the address, which the result shows already.
func unansweredReason(err error, wait time.Duration) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Sprintf("it took longer than %s", wait.Round(time.Millisecond))
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return err.Error()
}

// mentions reports whether an assert tests one of the values called names, at any depth.
func mentions(spec any, names ...string) bool {
	switch v := spec.(type) {
	case map[string]any:
		for key, value := range v {
			root := strings.TrimPrefix(key, "$.")
			if i := strings.IndexAny(root, ".["); i >= 0 {
				root = root[:i]
			}
			inCEL := func(name string) bool { return strings.Contains(fmt.Sprint(value), name) }
			if slices.Contains(names, root) || key == "cel" && slices.ContainsFunc(names, inCEL) || mentions(value, names...) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, func(item any) bool { return mentions(item, names...) })
	case []map[string]any:
		return slices.ContainsFunc(v, func(m map[string]any) bool { return mentions(m, names...) })
	}
	return false
}

// checkNetwork returns where the checks that Urumi makes itself may connect.
func checkNetwork(ctx context.Context, targets map[string]driver.TargetEndpoint) (sandbox.CheckNetwork, error) {
	policy, err := sandbox.CheckPolicy(ctx)
	if err != nil {
		return sandbox.CheckNetwork{}, err
	}
	var hosts []string
	for _, t := range targets {
		hosts = append(hosts, t.Host)
	}
	return policy.CheckNetwork(hosts...), nil
}

func probePort(ctx context.Context, chk schema.CheckSpec, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	host := strings.TrimSpace(chk.Host)
	if host == "" && chk.Target != "" {
		if ep, ok := targets[chk.Target]; ok && ep.Host != "" {
			host = ep.Host
		}
	}
	if host == "" {
		host = "127.0.0.1"
	}
	proto := strings.ToLower(strings.TrimSpace(chk.Protocol))
	if proto == "" {
		proto = "tcp"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(chk.Port))
	ran := fmt.Sprintf("%s %s", proto, addr)
	if proto != "tcp" {
		return nil, ran, fmt.Errorf("unsupported port protocol %q: only \"tcp\" is supported", chk.Protocol)
	}

	network, err := checkNetwork(ctx, targets)
	if err != nil {
		return nil, ran, err
	}
	conn, err := network.Dialer(waitWithin(ctx, 3*time.Second))(ctx, proto, addr)
	if errors.Is(err, sandbox.ErrNotAllowed) {
		return nil, ran, err
	}
	listening := err == nil
	if conn != nil {
		_ = conn.Close()
	}

	return map[string]any{
		"listening": listening,
		"reachable": listening,
		"host":      host,
		"port":      chk.Port,
		"protocol":  proto,
	}, ran, nil
}

func probeDNS(ctx context.Context, chk schema.CheckSpec) (map[string]any, string, error) {
	recType := strings.ToUpper(strings.TrimSpace(chk.RecordType))
	if recType == "" {
		recType = "A"
	}
	ran := fmt.Sprintf("dns %s %s", recType, chk.Name)

	network, err := checkNetwork(ctx, nil)
	if err != nil {
		return nil, ran, err
	}
	if err := network.CheckHost(chk.Name); err != nil {
		return nil, ran, err
	}
	resolver := net.DefaultResolver
	var records []any

	switch recType {
	case "A", "AAAA":
		ips, err := resolver.LookupIPAddr(ctx, chk.Name)
		if err == nil {
			for _, ip := range ips {
				if recType == "A" && ip.IP.To4() != nil {
					records = append(records, ip.IP.String())
				} else if recType == "AAAA" && ip.IP.To4() == nil {
					records = append(records, ip.IP.String())
				}
			}
		}
	case "CNAME":
		if cname, err := resolver.LookupCNAME(ctx, chk.Name); err == nil && cname != "" {
			records = append(records, cname)
		}
	case "TXT":
		if txts, err := resolver.LookupTXT(ctx, chk.Name); err == nil {
			for _, t := range txts {
				records = append(records, t)
			}
		}
	case "SRV":
		if _, srvs, err := resolver.LookupSRV(ctx, "", "", chk.Name); err == nil {
			for _, s := range srvs {
				records = append(records, fmt.Sprintf("%s:%d", s.Target, s.Port))
			}
		}
	default:
		return nil, ran, fmt.Errorf("unsupported DNS recordType %q", chk.RecordType)
	}

	if records == nil {
		records = []any{}
	}
	return map[string]any{
		"resolved": len(records) > 0,
		"count":    len(records),
		"records":  records,
	}, ran, nil
}

func probeService(ctx context.Context, chk schema.CheckSpec, env gradeExecEnv, drv driver.Driver, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, "service "+chk.Name)
	cmd := fmt.Sprintf(
		"active=false; enabled=false; if command -v systemctl >/dev/null 2>&1; then systemctl is-active --quiet %s && active=true; systemctl is-enabled --quiet %s && enabled=true; elif command -v service >/dev/null 2>&1; then service %s status >/dev/null 2>&1 && active=true; fi; printf '%%s %%s' \"$active\" \"$enabled\"",
		shellquote.Quote(chk.Name), shellquote.Quote(chk.Name), shellquote.Quote(chk.Name),
	)
	stdout, _, _, _, err := execCommandRaw(ctx, chk.Where, chk.Target, cmd, "", nil, false, env, drv, targets)
	if err != nil {
		return nil, ran, err
	}
	parts := strings.Fields(stdout)
	running := len(parts) > 0 && parts[0] == "true"
	enabled := len(parts) > 1 && parts[1] == "true"
	return map[string]any{
		"name":    chk.Name,
		"running": running,
		"enabled": enabled,
	}, ran, nil
}

const processProbeSentinel = "URUMI_PROC_PROBE=1"

func probeProcess(ctx context.Context, chk schema.CheckSpec, env gradeExecEnv, drv driver.Driver, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, "process "+chk.Name)
	procName := strings.TrimSpace(chk.Name)
	if procName == "" {
		return nil, ran, fmt.Errorf("process check requires non-empty name")
	}

	// Avoid Linux /proc/<pid>/comm 15-char truncation by skipping pgrep -x for longer names.
	usePGrep := len(procName) <= 15
	cmd := fmt.Sprintf(
		"# %s\n"+
			"printf 'SELF=%%s\\nPARENT=%%s\\n' \"$$\" \"$PPID\"\n"+
			"if %t && command -v pgrep >/dev/null 2>&1; then\n"+
			"  printf 'PGREP_USED=1\\n'\n"+
			"  pgrep_out=$(pgrep -x -- %s)\n"+
			"  pgrep_rc=$?\n"+
			"  if [ \"$pgrep_rc\" -gt 1 ]; then\n"+
			"    exit \"$pgrep_rc\"\n"+
			"  fi\n"+
			"  printf -- '---PGREP---\\n'\n"+
			"  if [ \"$pgrep_rc\" -eq 0 ] && [ -n \"$pgrep_out\" ]; then\n"+
			"    printf '%%s\\n' \"$pgrep_out\"\n"+
			"  fi\n"+
			"else\n"+
			"  printf 'PGREP_USED=0\\n'\n"+
			"fi\n"+
			"printf -- '---COMM---\\n'\n"+
			"if ps_comm=$(ps -A -o pid,ppid,comm 2>/dev/null || ps -o pid,ppid,comm 2>/dev/null); then\n"+
			"  printf 'COMM_OK=1\\n%%s\\n' \"$ps_comm\"\n"+
			"else\n"+
			"  printf 'COMM_OK=0\\n'\n"+
			"fi\n"+
			"printf -- '---ARGS---\\n'\n"+
			"if ps_args=$(ps -A -o pid,args 2>/dev/null || ps -o pid,args 2>/dev/null); then\n"+
			"  printf 'ARGS_OK=1\\n%%s\\n' \"$ps_args\"\n"+
			"else\n"+
			"  printf 'ARGS_OK=0\\n'\n"+
			"fi",
		processProbeSentinel,
		usePGrep,
		shellquote.Quote(escapeERE(procName)),
	)

	stdout, stderr, code, _, err := execCommandRaw(ctx, chk.Where, chk.Target, cmd, "", nil, false, env, drv, targets)
	if err != nil {
		return nil, ran, err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = strings.TrimSpace(stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", code)
		}
		return nil, ran, fmt.Errorf("process probe %q failed (exit %d): %s", procName, code, msg)
	}

	parsed := parseProcessProbeOutput(stdout)
	matched, err := filterMatchedProcesses(procName, parsed)
	if err != nil {
		return nil, ran, err
	}

	argsOut := make([]any, len(matched))
	for i, line := range matched {
		argsOut[i] = line
	}
	return map[string]any{
		"name":    chk.Name,
		"running": len(matched) > 0,
		"count":   len(matched),
		"args":    argsOut,
	}, ran, nil
}

type procEntry struct {
	PID  int
	PPID int
	Comm string
	Args string
}

type parsedProcessProbe struct {
	SelfPID     int
	ParentPID   int
	PGrepUsed   bool
	PGrepPIDs   []int
	CommOK      bool
	ArgsOK      bool
	Entries     map[int]*procEntry
	OrderedPIDs []int
}

func parseProcessProbeOutput(raw string) parsedProcessProbe {
	out := parsedProcessProbe{
		Entries: make(map[int]*procEntry),
	}
	ensureEntry := func(pid int) *procEntry {
		if e, ok := out.Entries[pid]; ok {
			return e
		}
		e := &procEntry{PID: pid}
		out.Entries[pid] = e
		out.OrderedPIDs = append(out.OrderedPIDs, pid)
		return e
	}

	section := ""
	pgrepSeen := make(map[int]struct{})
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		switch trimmed {
		case "---PGREP---":
			section = "pgrep"
			continue
		case "---COMM---":
			section = "comm"
			continue
		case "---ARGS---":
			section = "args"
			continue
		}

		if strings.HasPrefix(trimmed, "SELF=") {
			out.SelfPID, _ = strconv.Atoi(strings.TrimPrefix(trimmed, "SELF="))
			continue
		}
		if strings.HasPrefix(trimmed, "PARENT=") {
			out.ParentPID, _ = strconv.Atoi(strings.TrimPrefix(trimmed, "PARENT="))
			continue
		}
		if trimmed == "PGREP_USED=1" {
			out.PGrepUsed = true
			continue
		}
		if trimmed == "PGREP_USED=0" {
			out.PGrepUsed = false
			continue
		}
		if trimmed == "COMM_OK=1" {
			out.CommOK = true
			continue
		}
		if trimmed == "ARGS_OK=1" {
			out.ArgsOK = true
			continue
		}

		switch section {
		case "pgrep":
			if pid, err := strconv.Atoi(trimmed); err == nil && pid > 0 {
				if _, dup := pgrepSeen[pid]; !dup {
					pgrepSeen[pid] = struct{}{}
					out.PGrepPIDs = append(out.PGrepPIDs, pid)
				}
			}
		case "comm":
			pid, ppid, comm, ok := splitTwoIntsAndRest(trimmed)
			if !ok {
				continue
			}
			e := ensureEntry(pid)
			e.PPID = ppid
			e.Comm = comm
		case "args":
			pid, args, ok := splitIntAndRest(trimmed)
			if !ok {
				continue
			}
			e := ensureEntry(pid)
			e.Args = args
		}
	}
	return out
}

func filterMatchedProcesses(name string, p parsedProcessProbe) ([]string, error) {
	children := make(map[int][]int, len(p.Entries))
	for _, pid := range p.OrderedPIDs {
		e := p.Entries[pid]
		if e.PPID > 0 {
			children[e.PPID] = append(children[e.PPID], pid)
		}
	}

	excluded := make(map[int]bool)
	if p.SelfPID > 0 {
		queue := []int{p.SelfPID}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if excluded[cur] {
				continue
			}
			excluded[cur] = true
			queue = append(queue, children[cur]...)
		}
	}
	if p.ParentPID > 0 {
		if parent, ok := p.Entries[p.ParentPID]; ok && strings.Contains(parent.Args, processProbeSentinel) {
			excluded[p.ParentPID] = true
		}
	}

	var matched []string
	if p.PGrepUsed {
		pids := append([]int(nil), p.PGrepPIDs...)
		sort.Ints(pids)
		for _, pid := range pids {
			if excluded[pid] {
				continue
			}
			if e, ok := p.Entries[pid]; ok {
				line := strings.TrimSpace(e.Args)
				if line == "" {
					line = e.Comm
				}
				if line == "" {
					line = name
				}
				matched = append(matched, line)
			} else {
				matched = append(matched, name)
			}
		}
		return matched, nil
	}

	if !p.CommOK && !p.ArgsOK {
		return nil, fmt.Errorf("process probe requires pgrep or ps on target")
	}

	for _, pid := range p.OrderedPIDs {
		if excluded[pid] {
			continue
		}
		e := p.Entries[pid]
		if matchesProcessName(name, e.Comm, e.Args) {
			line := strings.TrimSpace(e.Args)
			if line == "" {
				line = e.Comm
			}
			matched = append(matched, line)
		}
	}
	return matched, nil
}

func matchesProcessName(name, comm, args string) bool {
	return procTokenMatches(name, comm) || procTokenMatches(name, firstArgToken(args))
}

func procTokenMatches(target, token string) bool {
	target = strings.TrimSpace(target)
	token = strings.TrimSpace(token)
	if target == "" || token == "" {
		return false
	}
	if token == target || posixBase(token) == target {
		return true
	}
	if !strings.HasPrefix(target, "-") && strings.HasPrefix(token, "-") {
		trimmed := strings.TrimPrefix(token, "-")
		if trimmed == target || posixBase(trimmed) == target {
			return true
		}
	}
	return false
}

func posixBase(p string) string {
	p = strings.TrimSpace(p)
	if idx := strings.LastIndexByte(p, '\\'); idx >= 0 {
		p = p[idx+1:]
	}
	return path.Base(strings.ReplaceAll(p, "\\", "/"))
}

func firstArgToken(args string) string {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func splitIntAndRest(line string) (int, string, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return 0, "", false
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || (i < len(line) && line[i] != ' ' && line[i] != '\t') {
		return 0, "", false
	}
	val, err := strconv.Atoi(line[:i])
	if err != nil {
		return 0, "", false
	}
	return val, strings.TrimSpace(line[i:]), true
}

func splitTwoIntsAndRest(line string) (int, int, string, bool) {
	first, rest, ok := splitIntAndRest(line)
	if !ok {
		return 0, 0, "", false
	}
	second, tail, ok := splitIntAndRest(rest)
	if !ok {
		return 0, 0, "", false
	}
	return first, second, tail, true
}

func escapeERE(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\', '.', '^', '$', '*', '+', '?', '(', ')', '[', ']', '{', '}', '|':
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

func probePackage(ctx context.Context, chk schema.CheckSpec, env gradeExecEnv, drv driver.Driver, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, "package "+chk.Name)
	cmd := fmt.Sprintf(
		"if command -v dpkg-query >/dev/null 2>&1; then dpkg-query -W -f='${Status}\\t${Version}\\n' %s 2>/dev/null; elif command -v rpm >/dev/null 2>&1; then rpm -q --qf 'installed\\t%%{VERSION}-%%{RELEASE}\\n' %s 2>/dev/null; elif command -v apk >/dev/null 2>&1; then apk info -v %s 2>/dev/null; fi",
		shellquote.Quote(chk.Name), shellquote.Quote(chk.Name), shellquote.Quote(chk.Name),
	)
	stdout, _, _, _, err := execCommandRaw(ctx, chk.Where, chk.Target, cmd, "", nil, false, env, drv, targets)
	if err != nil {
		return nil, ran, err
	}
	trimmed := strings.TrimSpace(stdout)
	installed := trimmed != "" && (!strings.Contains(trimmed, "deinstall") || strings.Contains(trimmed, "install ok installed"))
	ver := ""
	if installed {
		fields := strings.Split(trimmed, "\t")
		ver = fields[len(fields)-1]
	}
	return map[string]any{
		"name":      chk.Name,
		"installed": installed,
		"version":   ver,
	}, ran, nil
}

func probeUser(ctx context.Context, chk schema.CheckSpec, env gradeExecEnv, drv driver.Driver, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, "user "+chk.Name)
	cmd := fmt.Sprintf(
		"if uid=$(id -u %s 2>/dev/null); then gid=$(id -g %s 2>/dev/null); groups=$(id -Gn %s 2>/dev/null); shell=$(awk -F: -v u=%s '$1==u{print $7}' /etc/passwd 2>/dev/null | head -n1); printf '1\\t%%s\\t%%s\\t%%s\\t%%s\\n' \"$uid\" \"$gid\" \"$shell\" \"$groups\"; fi",
		shellquote.Quote(chk.Name), shellquote.Quote(chk.Name), shellquote.Quote(chk.Name), shellquote.Quote(chk.Name),
	)
	stdout, _, _, _, err := execCommandRaw(ctx, chk.Where, chk.Target, cmd, "", nil, false, env, drv, targets)
	if err != nil {
		return nil, ran, err
	}
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return map[string]any{"name": chk.Name, "exists": false}, ran, nil
	}
	fields := strings.Split(trimmed, "\t")
	uid, _ := strconv.Atoi(getSliceIdx(fields, 1))
	gid, _ := strconv.Atoi(getSliceIdx(fields, 2))
	shell := getSliceIdx(fields, 3)
	groups := strings.Fields(getSliceIdx(fields, 4))
	return map[string]any{
		"name":   chk.Name,
		"exists": true,
		"uid":    uid,
		"gid":    gid,
		"shell":  shell,
		"groups": groups,
	}, ran, nil
}

func probeGroup(ctx context.Context, chk schema.CheckSpec, env gradeExecEnv, drv driver.Driver, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, "group "+chk.Name)
	cmd := fmt.Sprintf(
		"if command -v getent >/dev/null 2>&1; then getent group %s || true; else grep -E '^'%s':' /etc/group || true; fi",
		shellquote.Quote(chk.Name), shellquote.Quote(chk.Name),
	)
	stdout, _, _, _, err := execCommandRaw(ctx, chk.Where, chk.Target, cmd, "", nil, false, env, drv, targets)
	if err != nil {
		return nil, ran, err
	}
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return map[string]any{"name": chk.Name, "exists": false}, ran, nil
	}
	parts := strings.Split(trimmed, ":")
	gid, _ := strconv.Atoi(getSliceIdx(parts, 2))
	var members []any
	if rawM := strings.TrimSpace(getSliceIdx(parts, 3)); rawM != "" {
		for _, m := range strings.Split(rawM, ",") {
			members = append(members, m)
		}
	}
	return map[string]any{
		"name":    chk.Name,
		"exists":  true,
		"gid":     gid,
		"members": members,
	}, ran, nil
}

func probeEnv(ctx context.Context, chk schema.CheckSpec, env gradeExecEnv, drv driver.Driver, targets map[string]driver.TargetEndpoint) (map[string]any, string, error) {
	ran := formatExecTargetLabel(chk.Where, chk.Target, "env "+chk.Name)
	hostVars := env.mergedHostEnv()
	if v, ok := hostVars[chk.Name]; ok && (chk.Where == "host" || chk.Target == "") {
		return map[string]any{"name": chk.Name, "exists": true, "value": v}, ran, nil
	}
	if chk.Where == "host" || chk.Target == "" {
		if env.CleanEnv {
			return map[string]any{"name": chk.Name, "exists": false, "value": ""}, ran, nil
		}
		policy, err := sandbox.CheckPolicy(ctx)
		if err != nil {
			return nil, ran, err
		}
		if err := policy.AllowsEnv(chk.Name); err != nil {
			return nil, ran, err
		}
		v, ok := os.LookupEnv(chk.Name)
		return map[string]any{"name": chk.Name, "exists": ok, "value": v}, ran, nil
	}
	if v, ok := env.Vars[chk.Name]; ok {
		return map[string]any{"name": chk.Name, "exists": true, "value": v}, ran, nil
	}
	cmd := fmt.Sprintf("printenv %s", shellquote.Quote(chk.Name))
	stdout, _, code, _, err := execCommandRaw(ctx, chk.Where, chk.Target, cmd, chk.Workdir, chk.SourceFiles, chk.LoginShell, env, drv, targets)
	if err != nil {
		return nil, ran, err
	}
	return map[string]any{
		"name":   chk.Name,
		"exists": code == 0,
		"value":  strings.TrimSuffix(stdout, "\n"),
	}, ran, nil
}

func runScriptProbe(
	ctx context.Context,
	packDir string,
	chk schema.CheckSpec,
	env gradeExecEnv,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
	scrubber *Scrubber,
) CheckResult {
	scriptCmd := strings.TrimSpace(chk.Run)
	if (chk.Where == "host" || chk.Target == "") && (strings.HasPrefix(scriptCmd, "./") || strings.HasPrefix(scriptCmd, "../")) && packDir != "" {
		scriptCmd = filepath.Clean(filepath.Join(packDir, scriptCmd))
	}
	ran := formatExecTargetLabel(chk.Where, chk.Target, scriptCmd)

	stdout, stderr, code, _, err := execCommandRaw(ctx, chk.Where, chk.Target, scriptCmd, chk.Workdir, chk.SourceFiles, chk.LoginShell, env, drv, targets)
	var noWorkdir *workdirError
	if errors.As(err, &noWorkdir) {
		return noWorkdir.result(ran)
	}
	if err != nil {
		return CheckResult{
			Status:   CheckStatusError,
			Ran:      ran,
			Expected: "valid JSON check payload",
			Got:      err.Error(),
			Error:    err.Error(),
		}
	}

	var payload struct {
		Passed   bool    `json:"passed"`
		Score    float64 `json:"score"`
		MaxScore float64 `json:"maxScore"`
		Message  string  `json:"message"`
		Details  any     `json:"details"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload); err != nil {
		return CheckResult{
			Status:   CheckStatusError,
			Ran:      ran,
			Expected: "valid JSON check payload",
			Got:      fmt.Sprintf("exit=%d stdout=%q stderr=%q", code, scrubAndSummarize(scrubber, stdout), scrubAndSummarize(scrubber, stderr)),
			Error:    fmt.Sprintf("parse script output JSON: %v", err),
		}
	}
	weight := chk.Weight
	if weight <= 0 {
		weight = 100
	}
	// The script's own maximum says what its score is out of. The check's weight says what that is worth.
	outOf := payload.MaxScore
	if outOf <= 0 {
		outOf = weight
	}
	score := payload.Score
	if payload.Passed && score == 0 {
		score = outOf
	}
	warning := ""
	if score < 0 || score > outOf {
		warning = fmt.Sprintf("the script's score is %v, which is not between 0 and %v", score, outOf)
		score = min(max(score, 0), outOf)
	}
	return CheckResult{
		Status:   statusForPassed(payload.Passed),
		Passed:   payload.Passed,
		Score:    round2(weight * score / outOf),
		MaxScore: weight,
		Warning:  warning,
		Ran:      ran,
		Expected: "passed == true",
		Got:      fmt.Sprintf("passed=%v (%s)", payload.Passed, payload.Message),
	}
}

func execCommandRaw(
	ctx context.Context,
	where, targetID, command, workdir string,
	sourceFiles []string,
	loginShell bool,
	env gradeExecEnv,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
) (stdout, stderr string, exitCode int, durationMs int64, err error) {
	wrapped := buildShellCommand(command, workdir, sourceFiles)
	shellFlag := "-c"
	if loginShell {
		shellFlag = "-lc"
	}

	start := time.Now()
	if where == "host" || targetID == "" {
		cmd := exec.CommandContext(ctx, "sh", shellFlag, wrapped)
		hostMerged := env.mergedHostEnv()
		var base []string
		if !env.CleanEnv {
			base = os.Environ()
		}
		if env.CleanEnv || len(hostMerged) > 0 {
			cmd.Env = driver.BuildEnv(base, nil, hostMerged)
		}
		if err := sandbox.Wrap(ctx, cmd); err != nil {
			return "", "", 1, time.Since(start).Milliseconds(), err
		}
		out, runErr := runcmd.Run(ctx, cmd, runcmd.Options{})
		code := 0
		if runErr != nil {
			if ctx.Err() != nil {
				return out.Stdout, out.Stderr, 1, time.Since(start).Milliseconds(), ctx.Err()
			}
			var exitErr *exec.ExitError
			if errors.As(runErr, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				return "", "", 1, time.Since(start).Milliseconds(), runErr
			}
		}
		return out.Stdout, out.Stderr, code, time.Since(start).Milliseconds(), workdirFailure(workdir, code, out.Stderr)
	}

	if drv == nil {
		return "", "", 1, 0, fmt.Errorf("driver required for target %q", targetID)
	}
	ep, ok := targets[targetID]
	if !ok {
		return "", "", 1, 0, fmt.Errorf("unknown target %q", targetID)
	}
	reqEnv := env.Vars
	reqClean := false
	if driver.IsHostTarget(ep) {
		reqEnv = env.mergedHostEnv()
		reqClean = env.CleanEnv
	}
	res, err := drv.Exec(ctx, ep, driver.ExecRequest{
		Cmd:      "sh",
		Args:     []string{shellFlag, wrapped},
		Env:      reqEnv,
		CleanEnv: reqClean,
	})
	dur := time.Since(start).Milliseconds()
	if err != nil {
		return "", "", 1, dur, err
	}
	if ctx.Err() != nil {
		return res.Stdout, res.Stderr, 1, dur, ctx.Err()
	}
	return res.Stdout, res.Stderr, res.ExitCode, dur, workdirFailure(workdir, res.ExitCode, res.Stderr)
}

// A command that can't start in its working folder exits with this code, after this line on stderr.
const (
	noWorkdirCode = 125
	noWorkdirMark = "urumi: the check's working folder can't be used"
)

// failure is an error of a probe that fails its check, because what is wrong is in the lab and not in the check.
// Any other error means that the check couldn't tell, and makes the report incomplete.
type failure interface {
	error
	result(ran string) CheckResult
}

// workdirError says that a check's working folder is missing or can't be opened. The task often asks the person to
// make that folder, so it fails the check and isn't an error of the check.
type workdirError struct {
	workdir, reason string
}

func (e *workdirError) Error() string {
	msg := fmt.Sprintf("the folder %s doesn't exist or can't be opened, so nothing was run", e.workdir)
	if e.reason != "" {
		msg += " (" + e.reason + ")"
	}
	return msg
}

func (e *workdirError) result(ran string) CheckResult {
	return CheckResult{
		Status:   CheckStatusFailed,
		Ran:      ran,
		Expected: "the folder " + e.workdir + " exists",
		Got:      e.Error(),
	}
}

func workdirFailure(workdir string, code int, stderr string) error {
	reason, ok := strings.CutSuffix(strings.TrimSpace(stderr), noWorkdirMark)
	if code != noWorkdirCode || !ok {
		return nil
	}
	return &workdirError{workdir: workdir, reason: strings.TrimSpace(reason)}
}

// buildShellCommand puts the steps before a check's command on lines of their own that stop the shell when they
// fail. Joined with &&, the part of a command after a ; or || would still run.
func buildShellCommand(cmd, workdir string, sourceFiles []string) string {
	var lines []string
	if strings.TrimSpace(workdir) != "" {
		lines = append(lines, fmt.Sprintf("cd %s || { echo %s >&2; exit %d; }", shellquote.Quote(workdir), shellquote.Quote(noWorkdirMark), noWorkdirCode))
	}
	for _, sf := range sourceFiles {
		sf = strings.TrimSpace(sf)
		if sf != "" {
			lines = append(lines, fmt.Sprintf("if [ -f %s ]; then . %s; fi || exit", shellquote.Quote(sf), shellquote.Quote(sf)))
		}
	}
	return strings.Join(append(lines, cmd), "\n")
}

func renderCheckSpec(chk schema.CheckSpec, rc engine.RuntimeContext, extraVars map[string]string) (schema.CheckSpec, error) {
	if len(extraVars) > 0 {
		vars := make(map[string]string, len(rc.Vars)+len(extraVars))
		for k, v := range rc.Vars {
			vars[k] = v
		}
		for k, v := range extraVars {
			vars[k] = v
		}
		rc.Vars = vars
	}

	renderStr := func(raw string) (string, error) {
		if raw == "" || !tmpl.Has(raw) {
			return raw, nil
		}
		return engine.RenderTemplate(chk.ID+".field", raw, rc)
	}

	var err error
	out := chk
	if out.Cmd, err = renderStr(chk.Cmd); err != nil {
		return out, err
	}
	if out.Path, err = renderStr(chk.Path); err != nil {
		return out, err
	}
	if out.URL, err = renderStr(chk.URL); err != nil {
		return out, err
	}
	if out.Body, err = renderStr(chk.Body); err != nil {
		return out, err
	}
	if out.Workdir, err = renderStr(chk.Workdir); err != nil {
		return out, err
	}
	if out.Host, err = renderStr(chk.Host); err != nil {
		return out, err
	}
	if out.Name, err = renderStr(chk.Name); err != nil {
		return out, err
	}
	if out.Run, err = renderStr(chk.Run); err != nil {
		return out, err
	}
	if len(chk.Headers) > 0 {
		out.Headers = make(map[string]string, len(chk.Headers))
		for k, v := range chk.Headers {
			rv, err := renderStr(v)
			if err != nil {
				return out, err
			}
			out.Headers[k] = rv
		}
	}
	if len(chk.SourceFiles) > 0 {
		out.SourceFiles = make([]string, len(chk.SourceFiles))
		for i, sf := range chk.SourceFiles {
			if out.SourceFiles[i], err = renderStr(sf); err != nil {
				return out, err
			}
		}
	}
	if chk.Assert != nil {
		renderedAssert, err := renderAnyTemplates(chk.Assert, rc)
		if err != nil {
			return out, err
		}
		if m, ok := renderedAssert.(map[string]any); ok {
			out.Assert = m
		}
	}
	return out, nil
}

func renderAnyTemplates(v any, rc engine.RuntimeContext) (any, error) {
	switch x := v.(type) {
	case string:
		if !tmpl.Has(x) {
			return x, nil
		}
		return engine.RenderTemplate("assert.field", x, rc)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			rv, err := renderAnyTemplates(val, rc)
			if err != nil {
				return nil, err
			}
			out[k] = rv
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			rv, err := renderAnyTemplates(item, rc)
			if err != nil {
				return nil, err
			}
			out[i] = rv
		}
		return out, nil
	default:
		return v, nil
	}
}

func formatExecTargetLabel(where, targetID, detail string) string {
	if where == "host" || targetID == "" {
		return fmt.Sprintf("[host] %s", detail)
	}
	return fmt.Sprintf("[%s] %s", targetID, detail)
}

func getSliceIdx(parts []string, idx int) string {
	if idx < 0 || idx >= len(parts) {
		return ""
	}
	return parts[idx]
}
