package schema

import "slices"

// Scenario is a parsed scenario manifest (urumi.yaml with apiVersion urumi.dev/v1beta1 and kind: Scenario): one
// timed run in a lab, with its questions and lab tasks.
type Scenario struct {
	APIVersion     string         `yaml:"apiVersion" json:"apiVersion"`
	Kind           string         `yaml:"kind" json:"kind"`
	Metadata       Metadata       `yaml:"metadata" json:"metadata"`
	Settings       Settings       `yaml:"settings" json:"settings"`
	Infrastructure Infrastructure `yaml:"infrastructure" json:"infrastructure"`
	Domains        []Domain       `yaml:"domains" json:"domains"`
	Grading        *GradingConfig `yaml:"grading,omitempty" json:"grading,omitempty"`
	Questions      []Question     `yaml:"questions" json:"questions"`
}

// Metadata describes a scenario's identity, authorship, rules and compatibility.
type Metadata struct {
	ID            string      `yaml:"id" json:"id"`
	Title         string      `yaml:"title" json:"title"`
	Version       string      `yaml:"version" json:"version"`
	MinAppVersion string      `yaml:"minAppVersion,omitempty" json:"minAppVersion,omitempty"`
	Difficulty    string      `yaml:"difficulty,omitempty" json:"difficulty,omitempty"`
	Authors       []Author    `yaml:"authors,omitempty" json:"authors,omitempty"`
	License       string      `yaml:"license,omitempty" json:"license,omitempty"`
	Tags          []string    `yaml:"tags,omitempty" json:"tags,omitempty"`
	Summary       string      `yaml:"summary,omitempty" json:"summary,omitempty"`
	Rules         []string    `yaml:"rules,omitempty" json:"rules,omitempty"`
	References    []Reference `yaml:"references,omitempty" json:"references,omitempty"`
	// Unlisted leaves the scenario out when Urumi lists the scenarios in a repository or folder.
	Unlisted bool `yaml:"unlisted,omitempty" json:"unlisted,omitempty"`
}

// Author identifies a pack author.
type Author struct {
	Name string `yaml:"name" json:"name"`
	URL  string `yaml:"url,omitempty" json:"url,omitempty"`
}

// Reference points to permitted documentation or study resources.
type Reference struct {
	Title string `yaml:"title" json:"title"`
	URL   string `yaml:"url" json:"url"`
}

// Settings configures timing, run modes, and preflight checks.
type Settings struct {
	Duration     string     `yaml:"duration" json:"duration"`
	PassingScore float64    `yaml:"passingScore" json:"passingScore"`
	Modes        Modes      `yaml:"modes,omitempty" json:"modes,omitempty"`
	Preflight    *Preflight `yaml:"preflight,omitempty" json:"preflight,omitempty"`
}

// Modes controls whether strict and practice mode are available, and how they behave.
type Modes struct {
	Strict   *StrictModeConfig   `yaml:"strict,omitempty" json:"strict,omitempty"`
	Practice *PracticeModeConfig `yaml:"practice,omitempty" json:"practice,omitempty"`
}

// StrictModeConfig configures strict mode: the clock runs, with no checks, no hints and no kept lab.
type StrictModeConfig struct {
	Enabled          bool   `yaml:"enabled" json:"enabled"`
	AllowPause       bool   `yaml:"allowPause,omitempty" json:"allowPause,omitempty"`
	MaxBreaks        int    `yaml:"maxBreaks,omitempty" json:"maxBreaks,omitempty"`
	MaxBreakDuration string `yaml:"maxBreakDuration,omitempty" json:"maxBreakDuration,omitempty"`
}

// PracticeModeConfig configures interactive practice mode options. The options default to true, so
// read them through the methods, which also accept a pack without a practice section.
type PracticeModeConfig struct {
	Enabled                bool  `yaml:"enabled" json:"enabled"`
	AllowLiveCheck         *bool `yaml:"allowLiveCheck,omitempty" json:"allowLiveCheck,omitempty"`
	AllowHints             *bool `yaml:"allowHints,omitempty" json:"allowHints,omitempty"`
	AllowKeepAliveOnFinish *bool `yaml:"allowKeepAliveOnFinish,omitempty" json:"allowKeepAliveOnFinish,omitempty"`
}

// LiveCheckAllowed reports whether candidates can check a lab task before they submit.
func (p *PracticeModeConfig) LiveCheckAllowed() bool {
	return p == nil || p.AllowLiveCheck == nil || *p.AllowLiveCheck
}

// HintsAllowed reports whether candidates can see hints.
func (p *PracticeModeConfig) HintsAllowed() bool {
	return p == nil || p.AllowHints == nil || *p.AllowHints
}

// KeepAliveAllowed reports whether candidates can keep the lab running after they submit.
func (p *PracticeModeConfig) KeepAliveAllowed() bool {
	return p == nil || p.AllowKeepAliveOnFinish == nil || *p.AllowKeepAliveOnFinish
}

// Preflight declares host requirements and cost warnings.
type Preflight struct {
	Binaries    []BinaryReq  `yaml:"binaries,omitempty" json:"binaries,omitempty"`
	Resources   *ResourceReq `yaml:"resources,omitempty" json:"resources,omitempty"`
	EnvVars     []string     `yaml:"envVars,omitempty" json:"envVars,omitempty"`
	CostWarning string       `yaml:"costWarning,omitempty" json:"costWarning,omitempty"`
}

// ProfilePreflight declares what one profile needs on the computer, on top of settings.preflight, such
// as programs that only its local labs run.
type ProfilePreflight struct {
	Binaries []BinaryReq `yaml:"binaries,omitempty" json:"binaries,omitempty"`
}

// BinaryReq checks for a host CLI binary.
type BinaryReq struct {
	Name        string   `yaml:"name" json:"name"`
	MinVersion  string   `yaml:"minVersion,omitempty" json:"minVersion,omitempty"`
	VersionArgs []string `yaml:"versionArgs,omitempty" json:"versionArgs,omitempty"` // default: --version
	Required    *bool    `yaml:"required,omitempty" json:"required,omitempty"`       // default: true
}

// IsRequired reports whether a missing or outdated program blocks the scenario.
func (b BinaryReq) IsRequired() bool {
	return b.Required == nil || *b.Required
}

// ToolSpec is a program the lab needs, which Urumi downloads and checks when the computer doesn't
// already have a good enough copy that the sandbox can run.
type ToolSpec struct {
	// Name is the program's name, as the lab's commands run it, such as tofu.
	Name string `yaml:"name" json:"name"`
	// Version is the version Urumi downloads, which the pack was tested with.
	Version string `yaml:"version" json:"version"`
	// MinVersion is the oldest installed copy Urumi uses instead of downloading. It defaults to Version.
	MinVersion string `yaml:"minVersion,omitempty" json:"minVersion,omitempty"`
	// VersionArgs ask an installed copy for its version. The default is --version.
	VersionArgs []string `yaml:"versionArgs,omitempty" json:"versionArgs,omitempty"`
	// Files are the downloads, one per platform, keyed as os/arch, such as darwin/arm64.
	Files map[string]ToolFile `yaml:"files" json:"files"`
}

// ToolFile is one platform's download of a tool.
type ToolFile struct {
	// URL is where the file is, over HTTPS. A .tar.gz, .tgz or .zip file is unpacked; any other file is
	// the program itself.
	URL string `yaml:"url" json:"url"`
	// SHA256 is the file's SHA-256, in hex. Urumi refuses a file that doesn't match.
	SHA256 string `yaml:"sha256" json:"sha256"`
	// Size is the file's size in bytes, shown before Start.
	Size int64 `yaml:"size" json:"size"`
	// Path is the program inside an archive, with / between folders. It defaults to the tool's name.
	Path string `yaml:"path,omitempty" json:"path,omitempty"`
}

// MinVersionOrPinned is the oldest installed version Urumi uses instead of downloading.
func (t ToolSpec) MinVersionOrPinned() string {
	if t.MinVersion != "" {
		return t.MinVersion
	}
	return t.Version
}

// ResourceReq checks host memory and disk thresholds.
type ResourceReq struct {
	MinMemoryMB int `yaml:"minMemoryMB,omitempty" json:"minMemoryMB,omitempty"`
	MinDiskMB   int `yaml:"minDiskMB,omitempty" json:"minDiskMB,omitempty"`
}

// Infrastructure declares named driver profiles for the scenario environment.
type Infrastructure struct {
	DefaultProfile string                 `yaml:"defaultProfile" json:"defaultProfile"`
	Profiles       map[string]ProfileSpec `yaml:"profiles" json:"profiles"`
}

// EnvPolicy configures host environment inheritance and injected variables for a profile.
type EnvPolicy struct {
	Inherit string            `yaml:"inherit,omitempty" json:"inherit,omitempty"`
	Allow   []string          `yaml:"allow,omitempty" json:"allow,omitempty"`
	Set     map[string]string `yaml:"set,omitempty" json:"set,omitempty"`
}

// ProfileSpec defines one infrastructure provisioning profile.
type ProfileSpec struct {
	Driver    string            `yaml:"driver" json:"driver"`
	Config    map[string]any    `yaml:"config,omitempty" json:"config,omitempty"`
	Vars      map[string]string `yaml:"vars,omitempty" json:"vars,omitempty"`
	Env       *EnvPolicy        `yaml:"env,omitempty" json:"env,omitempty"`
	Sandbox   *SandboxSpec      `yaml:"sandbox,omitempty" json:"sandbox,omitempty"`
	Preflight *ProfilePreflight `yaml:"preflight,omitempty" json:"preflight,omitempty"`
	// Platforms lists the computers, as os/arch, that the profile's lab works on. Empty means all of
	// them.
	Platforms     []string          `yaml:"platforms,omitempty" json:"platforms,omitempty"`
	Tools         []ToolSpec        `yaml:"tools,omitempty" json:"tools,omitempty"`
	Processes     []ProcessSpec     `yaml:"processes,omitempty" json:"processes,omitempty"`
	Outputs       []string          `yaml:"outputs,omitempty" json:"outputs,omitempty"`
	OutputMapping map[string]string `yaml:"outputMapping,omitempty" json:"outputMapping,omitempty"`
	TopologyFile  string            `yaml:"topologyFile,omitempty" json:"topologyFile,omitempty"`
	Targets       []TargetSpec      `yaml:"targets" json:"targets"`
	Hooks         HookGroups        `yaml:"hooks,omitempty" json:"hooks,omitempty"`
}

// RunsOn reports whether the profile's lab works on platform, given as os/arch.
func (p ProfileSpec) RunsOn(platform string) bool {
	return len(p.Platforms) == 0 || slices.Contains(p.Platforms, platform)
}

// ProcessSpec configures a foreground local lab process managed by Urumi's supervisor.
type ProcessSpec struct {
	Name        string              `yaml:"name" json:"name"`
	Command     []string            `yaml:"command" json:"command"`
	Ports       []string            `yaml:"ports,omitempty" json:"ports,omitempty"`
	Workdir     string              `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Env         map[string]string   `yaml:"env,omitempty" json:"env,omitempty"`
	Target      string              `yaml:"target,omitempty" json:"target,omitempty"`
	Port        string              `yaml:"port,omitempty" json:"port,omitempty"`
	Healthcheck *ProcessHealthcheck `yaml:"healthcheck,omitempty" json:"healthcheck,omitempty"`
	Stop        *ProcessStopSpec    `yaml:"stop,omitempty" json:"stop,omitempty"`
}

// ProcessHealthcheck configures readiness checks for a supervised lab process.
type ProcessHealthcheck struct {
	HTTP     string   `yaml:"http,omitempty" json:"http,omitempty"`
	TCP      string   `yaml:"tcp,omitempty" json:"tcp,omitempty"`
	Command  []string `yaml:"command,omitempty" json:"command,omitempty"`
	Interval string   `yaml:"interval,omitempty" json:"interval,omitempty"`
	Timeout  string   `yaml:"timeout,omitempty" json:"timeout,omitempty"`
}

// ProcessStopSpec configures graceful signal termination and escalation timeout.
type ProcessStopSpec struct {
	Signal  string `yaml:"signal,omitempty" json:"signal,omitempty"`
	Timeout string `yaml:"timeout,omitempty" json:"timeout,omitempty"`
}

// TargetSpec describes a lab connection target (terminal, editor, or web tab).
type TargetSpec struct {
	ID           string             `yaml:"id" json:"id"`
	Label        string             `yaml:"label" json:"label"`
	Default      bool               `yaml:"default,omitempty" json:"default,omitempty"`
	Transport    TransportSpec      `yaml:"transport" json:"transport"`
	Capabilities TargetCapabilities `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
}

// TransportSpec configures how Urumi connects to a target.
type TransportSpec struct {
	Type    string   `yaml:"type" json:"type"`
	Service string   `yaml:"service,omitempty" json:"service,omitempty"`
	Host    string   `yaml:"host,omitempty" json:"host,omitempty"`
	User    string   `yaml:"user,omitempty" json:"user,omitempty"`
	Port    int      `yaml:"port,omitempty" json:"port,omitempty"`
	Path    string   `yaml:"path,omitempty" json:"path,omitempty"`
	Shell   []string `yaml:"shell,omitempty" json:"shell,omitempty"`
	Workdir string   `yaml:"workdir,omitempty" json:"workdir,omitempty"`
}

// TargetCapabilities declares enabled workbench capabilities for a target.
type TargetCapabilities struct {
	Terminal bool        `yaml:"terminal,omitempty" json:"terminal"`
	WebTab   bool        `yaml:"webTab,omitempty" json:"webTab,omitempty"`
	Editor   *EditorSpec `yaml:"editor,omitempty" json:"editor,omitempty"`
}

// EditorSpec configures TargetFS editing for a target.
type EditorSpec struct {
	Enabled  bool   `yaml:"enabled" json:"enabled"`
	RootPath string `yaml:"rootPath,omitempty" json:"rootPath,omitempty"`
}

// HookGroups groups lifecycle hooks by phase.
type HookGroups struct {
	PreStart  []HookSpec `yaml:"pre_start,omitempty" json:"pre_start,omitempty"`
	PostStart []HookSpec `yaml:"post_start,omitempty" json:"post_start,omitempty"`
	PreStop   []HookSpec `yaml:"pre_stop,omitempty" json:"pre_stop,omitempty"`
	PostStop  []HookSpec `yaml:"post_stop,omitempty" json:"post_stop,omitempty"`
}

// HookSpec defines a single lifecycle hook step.
type HookSpec struct {
	Name            string `yaml:"name" json:"name"`
	Run             string `yaml:"run" json:"run"`
	Where           string `yaml:"where,omitempty" json:"where,omitempty"`
	Target          string `yaml:"target,omitempty" json:"target,omitempty"`
	Timeout         string `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Retries         int    `yaml:"retries,omitempty" json:"retries,omitempty"`
	ContinueOnError bool   `yaml:"continueOnError,omitempty" json:"continueOnError,omitempty"`
}

// Domain groups questions for score reporting.
type Domain struct {
	ID    string `yaml:"id" json:"id"`
	Title string `yaml:"title" json:"title"`
}

// GradingConfig defines scenario-wide credential and variable bindings.
type GradingConfig struct {
	EnvFrom []EnvSource `yaml:"envFrom,omitempty" json:"envFrom,omitempty"`
}

// EnvSource binds dynamic credentials or variables at grading time.
type EnvSource struct {
	Type     string            `yaml:"type" json:"type"`
	Where    string            `yaml:"where,omitempty" json:"where,omitempty"`
	Target   string            `yaml:"target,omitempty" json:"target,omitempty"`
	Names    []string          `yaml:"names,omitempty" json:"names,omitempty"`
	Path     string            `yaml:"path,omitempty" json:"path,omitempty"`
	Cmd      string            `yaml:"cmd,omitempty" json:"cmd,omitempty"`
	As       string            `yaml:"as,omitempty" json:"as,omitempty"`
	Extract  map[string]string `yaml:"extract,omitempty" json:"extract,omitempty"`
	Secret   *bool             `yaml:"secret,omitempty" json:"secret,omitempty"`
	Optional bool              `yaml:"optional,omitempty" json:"optional,omitempty"`
}

// Question defines a single scenario question or hands-on lab scenario.
type Question struct {
	ID             string           `yaml:"id" json:"id"`
	Type           string           `yaml:"type" json:"type"`
	Domain         string           `yaml:"domain" json:"domain"`
	Title          string           `yaml:"title" json:"title"`
	Weight         float64          `yaml:"weight" json:"weight"`
	Target         string           `yaml:"target,omitempty" json:"target,omitempty"`
	ConnectionHint string           `yaml:"connectionHint,omitempty" json:"connectionHint,omitempty"`
	PromptFile     string           `yaml:"promptFile" json:"promptFile"`
	SolutionFile   string           `yaml:"solutionFile,omitempty" json:"solutionFile,omitempty"`
	Hints          []string         `yaml:"hints,omitempty" json:"hints,omitempty"`
	Steps          []string         `yaml:"steps,omitempty" json:"steps,omitempty"`
	Options        []QuestionOption `yaml:"options,omitempty" json:"options,omitempty"`
	Answer         *AnswerSpec      `yaml:"answer,omitempty" json:"answer,omitempty"`
	Grading        *QuestionGrading `yaml:"grading,omitempty" json:"grading,omitempty"`
}

// QuestionOption defines a choice for single_choice or multi_choice questions.
type QuestionOption struct {
	ID   string `yaml:"id" json:"id"`
	Text string `yaml:"text" json:"text"`
}

// AnswerSpec defines expected answers for objective question types.
type AnswerSpec struct {
	Correct       []string `yaml:"correct,omitempty" json:"correct,omitempty"`
	Accepted      []string `yaml:"accepted,omitempty" json:"accepted,omitempty"`
	CaseSensitive bool     `yaml:"caseSensitive,omitempty" json:"caseSensitive,omitempty"`
	Explanation   string   `yaml:"explanation,omitempty" json:"explanation,omitempty"`
}

// QuestionGrading configures automated checks for a lab question.
type QuestionGrading struct {
	Timeout string      `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	EnvFrom []EnvSource `yaml:"envFrom,omitempty" json:"envFrom,omitempty"`
	Checks  []CheckSpec `yaml:"checks,omitempty" json:"checks,omitempty"`
}

// CheckSpec defines a universal probe and assertion rule.
type CheckSpec struct {
	ID          string            `yaml:"id" json:"id"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Weight      float64           `yaml:"weight" json:"weight"`
	Probe       string            `yaml:"probe" json:"probe"`
	Target      string            `yaml:"target,omitempty" json:"target,omitempty"`
	Where       string            `yaml:"where,omitempty" json:"where,omitempty"`
	Workdir     string            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Cmd         string            `yaml:"cmd,omitempty" json:"cmd,omitempty"`
	Path        string            `yaml:"path,omitempty" json:"path,omitempty"`
	URL         string            `yaml:"url,omitempty" json:"url,omitempty"`
	Method      string            `yaml:"method,omitempty" json:"method,omitempty"`
	Headers     map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Body        string            `yaml:"body,omitempty" json:"body,omitempty"`
	Host        string            `yaml:"host,omitempty" json:"host,omitempty"`
	Port        int               `yaml:"port,omitempty" json:"port,omitempty"`
	Protocol    string            `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	Name        string            `yaml:"name,omitempty" json:"name,omitempty"`
	RecordType  string            `yaml:"recordType,omitempty" json:"recordType,omitempty"`
	Run         string            `yaml:"run,omitempty" json:"run,omitempty"`
	SourceFiles []string          `yaml:"sourceFiles,omitempty" json:"sourceFiles,omitempty"`
	LoginShell  bool              `yaml:"loginShell,omitempty" json:"loginShell,omitempty"`
	Parse       string            `yaml:"parse,omitempty" json:"parse,omitempty"`
	EnvFrom     []EnvSource       `yaml:"envFrom,omitempty" json:"envFrom,omitempty"`
	Assert      map[string]any    `yaml:"assert" json:"assert"`
}
