package grader

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/tmpl"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// ResolveEnvFrom loads dynamic credential and configuration variables across host_env, file,
// dotenv, json, yaml, and command sources, registering secret values on scrubber.
func ResolveEnvFrom(
	ctx context.Context,
	sources []schema.EnvSource,
	rc engine.RuntimeContext,
	baseEnv map[string]string,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
	scrubber *Scrubber,
) (map[string]string, error) {
	return ResolveEnvFromWithOptions(ctx, sources, rc, baseEnv, nil, false, drv, targets, scrubber)
}

// ResolveEnvFromWithOptions loads dynamic credential and configuration variables while honoring
// isolated session hostBase and cleanEnv policies for command execution.
func ResolveEnvFromWithOptions(
	ctx context.Context,
	sources []schema.EnvSource,
	rc engine.RuntimeContext,
	baseEnv map[string]string,
	hostBase map[string]string,
	cleanEnv bool,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
	scrubber *Scrubber,
) (map[string]string, error) {
	return resolveEnvFrom(ctx, defaultCheckTimeout, sources, rc, baseEnv, hostBase, cleanEnv, drv, targets, scrubber)
}

// resolveEnvFrom gives each source the time that limit allows, as checks have.
func resolveEnvFrom(
	ctx context.Context,
	limit time.Duration,
	sources []schema.EnvSource,
	rc engine.RuntimeContext,
	baseEnv map[string]string,
	hostBase map[string]string,
	cleanEnv bool,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
	scrubber *Scrubber,
) (_ map[string]string, err error) {
	// The checks that need these values then count as errors, and the rest are graded.
	defer func() {
		if crash := recover(); crash != nil {
			err = fmt.Errorf("Urumi crashed while it loaded the values for this check: %v", crash)
			slog.Error("crash", "doing", "read a check's values", "error", scrubber.ScrubString(err.Error()), "stack", string(debug.Stack()))
		}
	}()
	merged := make(map[string]string, len(rc.Vars)+len(baseEnv))
	for k, v := range rc.Vars {
		merged[k] = v
	}
	for k, v := range baseEnv {
		merged[k] = v
	}

	if len(sources) == 0 {
		return merged, nil
	}

	policy, err := sandbox.CheckPolicy(ctx)
	if err != nil {
		return merged, err
	}

	renderWithVars := func(raw string) (string, error) {
		if raw == "" || !tmpl.Has(raw) {
			return raw, nil
		}
		rcCopy := rc
		varsCopy := make(map[string]string, len(merged))
		for k, v := range merged {
			varsCopy[k] = v
		}
		rcCopy.Vars = varsCopy
		return engine.RenderTemplate("envFrom", raw, rcCopy)
	}

	markedSecret := false // by the author, for the source being read
	recordVar := func(k, v string, isSecret bool) {
		if k == "" {
			return
		}
		merged[k] = v
		switch {
		case !isSecret || scrubber == nil || v == "":
		case len(v) < minSecretLength && !markedSecret:
			scrubber.noteShort(k)
		default:
			scrubber.Add(v)
		}
	}

	for _, src := range sources {
		srcCtx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		// limited explains an error that is there because the source ran out of time.
		limited := func(err error) error {
			if err != nil && ctx.Err() == nil && errors.Is(srcCtx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("it did not finish within %s and was stopped", limit)
			}
			return err
		}
		isSecret := true
		markedSecret = src.Secret != nil && *src.Secret
		if src.Secret != nil {
			isSecret = *src.Secret
		}

		path, err := renderWithVars(src.Path)
		if err != nil {
			return merged, err
		}
		cmdStr, err := renderWithVars(src.Cmd)
		if err != nil {
			return merged, err
		}

		switch strings.ToLower(strings.TrimSpace(src.Type)) {
		case "host_env":
			for _, name := range src.Names {
				if err := policy.AllowsEnv(name); err != nil {
					return merged, err
				}
				val, ok := os.LookupEnv(name)
				if !ok {
					if src.Optional {
						continue
					}
					return merged, fmt.Errorf("required host environment variable %q is not set", name)
				}
				targetKey := name
				if src.As != "" && len(src.Names) == 1 {
					targetKey = src.As
				}
				recordVar(targetKey, val, isSecret)
			}

		case "file":
			raw, found, err := readEnvFileContent(srcCtx, policy, src, path, drv, targets)
			if err != nil {
				return merged, limited(err)
			}
			if !found {
				if src.Optional {
					continue
				}
				return merged, fmt.Errorf("required credential source %s not found on %s", path, locationLabel(src.Where, src.Target))
			}
			val := strings.TrimRight(raw, "\r\n")
			if src.As != "" {
				recordVar(src.As, val, isSecret)
			}

		case "dotenv":
			raw, found, err := readEnvFileContent(srcCtx, policy, src, path, drv, targets)
			if err != nil {
				return merged, limited(err)
			}
			if !found {
				if src.Optional {
					continue
				}
				return merged, fmt.Errorf("required dotenv source %s not found on %s", path, locationLabel(src.Where, src.Target))
			}
			parsed := parseDotenv(raw)
			for k, v := range parsed {
				recordVar(k, v, isSecret)
			}

		case "json", "yaml", "yml":
			raw, found, err := readEnvFileContent(srcCtx, policy, src, path, drv, targets)
			if err != nil {
				return merged, limited(err)
			}
			if !found {
				if src.Optional {
					continue
				}
				return merged, fmt.Errorf("required credential source %s not found on %s", path, locationLabel(src.Where, src.Target))
			}
			format := strings.ToLower(strings.TrimSpace(src.Type))
			doc, err := ParseContent(format, raw)
			if err != nil {
				return merged, fmt.Errorf("parse %s credential source %s: %w", format, path, err)
			}
			if err := applyExtract(doc, src.Extract, src.As, raw, src.Optional, path, recordVar, isSecret); err != nil {
				return merged, err
			}

		case "command":
			execEnv := gradeExecEnv{
				Vars:     merged,
				HostBase: hostBase,
				CleanEnv: cleanEnv,
			}
			stdout, stderr, code, _, err := execCommandRaw(srcCtx, src.Where, src.Target, cmdStr, "", nil, false, execEnv, drv, targets)
			if err = limited(err); err != nil {
				if src.Optional {
					continue
				}
				return merged, fmt.Errorf("credential command %q on %s failed: %w", scrubber.ScrubString(cmdStr), locationLabel(src.Where, src.Target), err)
			}
			if code != 0 {
				if src.Optional {
					continue
				}
				return merged, fmt.Errorf("credential command %q on %s exited %d: %s", scrubber.ScrubString(cmdStr), locationLabel(src.Where, src.Target), code, scrubber.ScrubString(strings.TrimSpace(stderr)))
			}
			if len(src.Extract) > 0 {
				doc, err := ParseContent("json", stdout)
				if err != nil {
					if src.Optional {
						continue
					}
					return merged, fmt.Errorf("parse command output JSON: %w", err)
				}
				if err := applyExtract(doc, src.Extract, src.As, stdout, src.Optional, scrubber.ScrubString(cmdStr), recordVar, isSecret); err != nil {
					return merged, err
				}
			} else if src.As != "" {
				recordVar(src.As, strings.TrimRight(stdout, "\r\n"), isSecret)
			}

		default:
			return merged, fmt.Errorf("unsupported envFrom type %q", src.Type)
		}
	}

	return merged, nil
}

func applyExtract(
	doc any,
	extract map[string]string,
	as string,
	raw string,
	optional bool,
	sourceLabel string,
	record func(k, v string, isSecret bool),
	isSecret bool,
) error {
	if len(extract) == 0 {
		if as != "" {
			record(as, strings.TrimRight(raw, "\r\n"), isSecret)
		}
		return nil
	}
	for envKey, expr := range extract {
		val, ok := resolveField(doc, expr)
		if !ok || val == nil {
			if optional {
				continue
			}
			return fmt.Errorf("required credential key %q (%s) not found in %s", envKey, expr, sourceLabel)
		}
		record(envKey, fmt.Sprint(val), isSecret)
	}
	return nil
}

func readEnvFileContent(
	ctx context.Context,
	policy sandbox.Policy,
	src schema.EnvSource,
	path string,
	drv driver.Driver,
	targets map[string]driver.TargetEndpoint,
) (string, bool, error) {
	targetID := src.Target
	if src.Where == "host" || targetID == "" {
		return readLocalEnvFile(policy, src, path)
	}

	if drv == nil {
		return "", false, fmt.Errorf("driver required for credential target %q", targetID)
	}
	ep, ok := targets[targetID]
	if !ok {
		return "", false, fmt.Errorf("unknown credential target %q", targetID)
	}
	if driver.IsHostTarget(ep) {
		return readLocalEnvFile(policy, src, hostTargetPath(ep, path))
	}
	tfs, err := drv.FileSystem(ctx, ep)
	if err != nil {
		return "", false, fmt.Errorf("target filesystem %q unavailable: %w", targetID, err)
	}
	rawBytes, err := tfs.ReadFile(ctx, path)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if errors.Is(err, os.ErrNotExist) || strings.Contains(lower, "no such file") || strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist") {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read credential file %s on %s: %w", path, targetID, err)
	}
	return string(rawBytes), true, nil
}

// readLocalEnvFile reads a file on this computer. path is the source's path with its templates filled in.
func readLocalEnvFile(policy sandbox.Policy, src schema.EnvSource, path string) (string, bool, error) {
	f, err := policy.CheckFile(src.Path, path)
	if err == nil {
		var b []byte
		if b, err = f.Read(); err == nil {
			return string(b), true, nil
		}
	}
	// An optional file that may not be read counts as missing, whether or not it exists. A path from an
	// output can be in the lab's folders in one profile, and inside a container in another.
	if errors.Is(err, os.ErrNotExist) || src.Optional && errors.Is(err, sandbox.ErrNotAllowed) {
		return "", false, nil
	}
	return "", false, fmt.Errorf("read credential file %s: %w", path, err)
}

func parseDotenv(raw string) map[string]string {
	out := make(map[string]string)
	for line := range strings.Lines(raw) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if len(val) >= 2 && ((strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`)) || (strings.HasPrefix(val, `'`) && strings.HasSuffix(val, `'`))) {
			val = val[1 : len(val)-1]
		}
		out[key] = val
	}
	return out
}

func locationLabel(where, target string) string {
	if where == "host" || target == "" {
		return "host"
	}
	return target
}
