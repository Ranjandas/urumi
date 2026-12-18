package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/hostinfo"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/Ranjandas/urumi/pkg/version"
)

const (
	versionCheckTimeout = 5 * time.Second
	maxVersionOutput    = 64 << 10
)

var (
	versionInOutput = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

	// safeVersionArg limits versionArgs to asking for a version. These checks run as soon as someone
	// selects a scenario, so a pack must not be able to run anything else here. Keep it in step with
	// the pattern in scenario.v1.schema.json.
	safeVersionArg = regexp.MustCompile(`^(-{0,2}version|-v|-V|--client|--short)$`)
)

// RunPreflight runs every check a profile needs: the driver's own, settings.preflight, and the
// profile's supervised processes. If the driver can't run its checks, the other results are still
// returned with the error.
func RunPreflight(ctx context.Context, drv driver.Driver, cfg driver.DriverConfig, packDir, stateDir string, prof schema.ProfileSpec) ([]driver.PreflightResult, error) {
	results, err := drv.Preflight(ctx, cfg)
	if err != nil {
		results = nil
	}
	if pf := cfg.Preflight; pf != nil {
		for _, bin := range pf.Binaries {
			// The driver already reports its own program, such as docker.
			reported := slices.ContainsFunc(results, func(r driver.PreflightResult) bool { return r.Name == bin.Name })
			if !reported || bin.MinVersion != "" {
				results = append(results, checkBinary(ctx, bin))
			}
		}
		for _, name := range pf.EnvVars {
			results = append(results, checkEnvVar(name))
		}
		if pf.Resources != nil {
			results = append(results, checkResources(ctx, *pf.Resources, cfg.Driver, stateDir)...)
		}
	}
	return append(results, PreflightProcesses(packDir, prof)...), err
}

func checkEnvVar(name string) driver.PreflightResult {
	if _, set := os.LookupEnv(name); !set {
		return driver.PreflightResult{
			Name:    "env." + name,
			Message: "missing required environment variable " + name,
			FixHint: fmt.Sprintf("Export %s in your shell, then start Urumi again from that shell.", name),
		}
	}
	return driver.PreflightResult{Name: "env." + name, OK: true, Message: "environment variable present"}
}

func checkBinary(ctx context.Context, bin schema.BinaryReq) driver.PreflightResult {
	res := driver.PreflightResult{Name: "binary." + bin.Name}
	// A problem blocks the scenario, unless the pack marks the program as optional.
	problem := func(msg, hint string) driver.PreflightResult {
		optional := !bin.IsRequired()
		res.OK, res.Warning, res.Message, res.FixHint = optional, optional, msg, hint
		return res
	}
	warn := func(msg string) driver.PreflightResult {
		res.OK, res.Warning, res.Message = true, true, msg
		return res
	}

	path, err := exec.LookPath(bin.Name)
	if err != nil {
		return problem(bin.Name+" was not found in PATH", fmt.Sprintf("Install %s and make sure it is on your PATH.", bin.Name))
	}
	if bin.MinVersion == "" {
		res.OK, res.Message = true, path
		return res
	}

	found, err := binaryVersion(ctx, bin, path)
	if err != nil {
		return warn(fmt.Sprintf("needs %s %s or newer, but its version could not be read: %v", bin.Name, bin.MinVersion, err))
	}
	ok, err := version.SatisfiesMin(padVersion(found), padVersion(bin.MinVersion))
	if err != nil {
		return warn(fmt.Sprintf("could not compare %s %s with %s: %v", bin.Name, found, bin.MinVersion, err))
	}
	if !ok {
		return problem(
			fmt.Sprintf("found %s %s, but the scenario needs %s or newer", bin.Name, found, bin.MinVersion),
			fmt.Sprintf("Upgrade %s to %s or newer.", bin.Name, bin.MinVersion))
	}
	res.OK, res.Message = true, fmt.Sprintf("%s %s", path, found)
	return res
}

func binaryVersion(ctx context.Context, bin schema.BinaryReq, path string) (string, error) {
	if strings.ContainsAny(bin.Name, `/\`) {
		return "", errors.New("name must be a program name, not a path")
	}
	args := bin.VersionArgs
	if len(args) == 0 {
		args = []string{"--version"}
	}
	for _, arg := range args {
		if !safeVersionArg.MatchString(arg) {
			return "", fmt.Errorf("versionArgs value %q is not allowed", arg)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, versionCheckTimeout)
	defer cancel()
	// Run it in an empty folder. A version check runs before the person trusts the pack, and an argument
	// such as "version" would otherwise make python3 or node run a file of that name from the folder
	// Urumi was started in, which may be the pack.
	emptyDir, err := os.MkdirTemp("", "urumi-version-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(emptyDir)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = emptyDir
	cmd.WaitDelay = time.Second
	out := &versionOutput{stop: cancel}
	cmd.Stdout, cmd.Stderr = out, out
	err = cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", errors.New("the version command timed out")
	}
	if found := versionInOutput.Find(out.buf.Bytes()); found != nil {
		return string(found), nil
	}
	if out.full {
		return "", fmt.Errorf("the first %d KB of output have no version number", maxVersionOutput>>10)
	}
	if err != nil {
		return "", err
	}
	return "", errors.New("the output has no version number")
}

// versionOutput keeps the first maxVersionOutput bytes and then stops the command. The pack chooses the
// command and it runs before anyone trusts the pack, so it must not be able to fill the memory.
type versionOutput struct {
	buf  bytes.Buffer
	full bool
	stop context.CancelFunc
}

func (o *versionOutput) Write(p []byte) (int, error) {
	room := maxVersionOutput - o.buf.Len()
	if len(p) <= room {
		return o.buf.Write(p)
	}
	o.buf.Write(p[:room])
	o.full = true
	o.stop()
	return room, io.ErrShortWrite
}

// padVersion turns MAJOR or MAJOR.MINOR into a full version. Suffixes are dropped, because tools use
// them for builds and platforms, not only for prereleases.
func padVersion(v string) string {
	core, _, _ := strings.Cut(strings.TrimSpace(v), "-")
	for strings.Count(core, ".") < 2 {
		core += ".0"
	}
	return core
}

// checkResources only warns, because the minimums are the author's estimates.
func checkResources(ctx context.Context, req schema.ResourceReq, driverName, stateDir string) []driver.PreflightResult {
	row := func(name, what string, needMB int, have uint64, err error, hint string) driver.PreflightResult {
		res := driver.PreflightResult{Name: "resources." + name, OK: true}
		haveMB := have / (1 << 20)
		switch {
		case err != nil:
			res.Warning = true
			res.Message = fmt.Sprintf("the scenario needs %d MB of %s, but it could not be measured: %v", needMB, what, err)
		case haveMB < uint64(needMB):
			res.Warning = true
			res.Message = fmt.Sprintf("%d MB of %s; the scenario needs about %d MB", haveMB, what, needMB)
			res.FixHint = hint
		default:
			res.Message = fmt.Sprintf("%d MB of %s (needs %d MB)", haveMB, what, needMB)
		}
		return res
	}

	var out []driver.PreflightResult
	if req.MinMemoryMB > 0 {
		what, hint := "memory", "Close other programs, or use a computer with more memory."
		mem, err := hostinfo.TotalMemory()
		if driverName == "docker-compose" {
			// Docker Desktop runs in a virtual machine with its own memory limit.
			if dockerMem, dErr := dockerMemory(ctx); dErr == nil {
				mem, err = dockerMem, nil
				what, hint = "memory for Docker", "Give Docker more memory in its settings."
			}
		}
		out = append(out, row("memory", what, req.MinMemoryMB, mem, err, hint))
	}
	if req.MinDiskMB > 0 {
		free, err := hostinfo.FreeDisk(stateDir)
		out = append(out, row("disk", "free disk space", req.MinDiskMB, free, err, "Free up some disk space."))
	}
	return out
}

func dockerMemory(ctx context.Context) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, versionCheckTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.MemTotal}}").Output()
	if err != nil {
		return 0, err
	}
	mem, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err == nil && mem == 0 {
		err = errors.New("docker reported no memory")
	}
	return mem, err
}
