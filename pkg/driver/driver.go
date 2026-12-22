package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// LogSink receives streaming provisioning or teardown log lines.
type LogSink func(line string)

// CapabilityCleanEnv indicates that a driver honors CleanEnv on SessionContext,
// ExecRequest, and PTYOptions instead of unconditionally inheriting host env.
const CapabilityCleanEnv = "clean_env"

// DriverMetadata describes a built-in or external infrastructure driver.
type DriverMetadata struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Builtin      bool     `json:"builtin"`
	Description  string   `json:"description,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// HasCapability reports whether m advertises the named capability.
func (m DriverMetadata) HasCapability(cap string) bool {
	for _, c := range m.Capabilities {
		if c == cap {
			return true
		}
	}
	return false
}

// PreflightResult reports the outcome of one prerequisite check.
type PreflightResult struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`                // false blocks the scenario
	Warning bool   `json:"warning,omitempty"` // with OK: a problem that doesn't block the scenario
	Message string `json:"message,omitempty"`
	FixHint string `json:"fixHint,omitempty"`
	// Download is set when Urumi will download a tool for the lab at Start, instead of using an
	// installed copy.
	Download *ToolDownload `json:"download,omitempty"`
}

// ToolDownload is a tool Urumi will download for a lab.
type ToolDownload struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Host is the server it comes from, such as github.com.
	Host string `json:"host"`
	// Size is the download's size in bytes.
	Size int64 `json:"size"`
}

// SessionContext carries session and pack identifiers passed to drivers.
type SessionContext struct {
	SessionID string `json:"sessionId"`
	PackID    string `json:"packId"`
	// ScenarioID is the scenario in the pack. It is empty when the scenario is its own pack.
	ScenarioID string            `json:"scenarioId,omitempty"`
	PackDir    string            `json:"packDir"`
	Profile    string            `json:"profile"`
	StateDir   string            `json:"stateDir"`
	Env        map[string]string `json:"env,omitempty"`
	CleanEnv   bool              `json:"cleanEnv,omitempty"`
}

// DriverConfig provides driver-specific configuration and target declarations.
type DriverConfig struct {
	Driver        string              `json:"driver"`
	Config        map[string]any      `json:"config,omitempty"`
	Targets       []schema.TargetSpec `json:"targets,omitempty"`
	OutputMapping map[string]string   `json:"outputMapping,omitempty"`
	Preflight     *schema.Preflight   `json:"preflight,omitempty"`
}

// TargetEndpoint describes a resolved runtime connection target.
type TargetEndpoint struct {
	ID           string                    `json:"id"`
	Label        string                    `json:"label"`
	Default      bool                      `json:"default,omitempty"`
	Host         string                    `json:"host"`
	PublicHost   string                    `json:"publicHost,omitempty"`
	Ports        map[string]int            `json:"ports,omitempty"`
	URLs         map[string]string         `json:"urls,omitempty"`
	Metadata     map[string]any            `json:"metadata,omitempty"`
	Transport    schema.TransportSpec      `json:"transport"`
	Capabilities schema.TargetCapabilities `json:"capabilities"`
}

// ProvisionResult contains resolved targets and outputs produced by Provision.
type ProvisionResult struct {
	Targets          map[string]TargetEndpoint `json:"targets"`
	Outputs          map[string]any            `json:"outputs"`
	SensitiveOutputs []string                  `json:"sensitiveOutputs,omitempty"`
}

// EnvironmentStatus summarizes live environment health.
type EnvironmentStatus struct {
	Ready   bool              `json:"ready"`
	Phase   string            `json:"phase"`
	Message string            `json:"message,omitempty"`
	Targets map[string]string `json:"targets,omitempty"`
}

// ExecRequest configures a non-interactive command execution on a target.
type ExecRequest struct {
	Cmd      string            `json:"cmd"`
	Args     []string          `json:"args,omitempty"`
	Workdir  string            `json:"workdir,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	CleanEnv bool              `json:"cleanEnv,omitempty"`
	Timeout  time.Duration     `json:"timeout,omitempty"`
}

// ExecResult captures stdout, stderr, and exit code from Exec.
type ExecResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exitCode"`
}

// PTYOptions configures an interactive terminal session.
type PTYOptions struct {
	Rows     uint16            `json:"rows"`
	Cols     uint16            `json:"cols"`
	Shell    []string          `json:"shell,omitempty"`
	Workdir  string            `json:"workdir,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	CleanEnv bool              `json:"cleanEnv,omitempty"`
}

// PTYSession represents a live bidirectional interactive terminal stream.
type PTYSession interface {
	io.ReadWriteCloser
	Resize(rows, cols uint16) error
	Wait() error
}

// FileEntry describes a file or directory within TargetFS.
type FileEntry struct {
	Name  string    `json:"name"`
	Path  string    `json:"path"`
	IsDir bool      `json:"isDir"`
	Size  int64     `json:"size"`
	Mode  string    `json:"mode"`
	ModAt time.Time `json:"modAt"`
}

// FileStat describes file metadata within TargetFS.
type FileStat struct {
	Path  string    `json:"path"`
	IsDir bool      `json:"isDir"`
	Size  int64     `json:"size"`
	Mode  string    `json:"mode"`
	Owner string    `json:"owner,omitempty"`
	Group string    `json:"group,omitempty"`
	ModAt time.Time `json:"modAt"`
}

// TargetFS provides root-jailed file inspection and editing on a lab target.
type TargetFS interface {
	List(ctx context.Context, path string) ([]FileEntry, error)
	Stat(ctx context.Context, path string) (*FileStat, error)
	ReadFile(ctx context.Context, path string) ([]byte, error)
	WriteFile(ctx context.Context, path string, data []byte, perm uint32) error
	MkdirAll(ctx context.Context, path string) error
}

// ExclusiveWriter is an optional interface implemented by TargetFS backends
// that support atomic create-only file writes. Implementations must return
// an error wrapping os.ErrExist when the path already exists.
type ExclusiveWriter interface {
	WriteFileExclusive(ctx context.Context, path string, data []byte, perm uint32) error
}

// FileMover is an optional interface implemented by TargetFS backends that
// can delete and rename files. Remove deletes a file, or a directory with
// everything in it. Rename moves a file or directory and must fail with an
// error wrapping os.ErrExist when the destination already exists. Neither
// may touch the root of the file system.
type FileMover interface {
	Remove(ctx context.Context, path string) error
	Rename(ctx context.Context, from, to string) error
}

// ErrRootPath is returned when a delete or rename names the root of a TargetFS.
var ErrRootPath = errors.New("the top folder of the editor cannot be deleted or renamed")

// OrphanResource identifies infrastructure left behind by a crashed or uncleaned session.
type OrphanResource struct {
	Driver    string `json:"driver"`
	SessionID string `json:"sessionId"`
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	// Unverified marks a resource that looks like an Urumi lab but carries no proof of ownership.
	// Cleanup removes it only if the session is in its own database.
	Unverified bool `json:"unverified,omitempty"`
}

// HostKeyChangedError reports that an SSH target now identifies itself with another host key.
type HostKeyChangedError struct {
	TargetID string
	Want     string
	Got      string
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("the SSH host key of %q changed from %s to %s. This is expected if the machine was rebuilt. "+
		"Otherwise another machine may be answering in its place", e.TargetID, e.Want, e.Got)
}

// HostKeyTruster is implemented by drivers that remember SSH host keys.
type HostKeyTruster interface {
	TrustHostKey(target TargetEndpoint, fingerprint string) error
}

// Driver defines the uniform lifecycle contract for all infrastructure drivers.
type Driver interface {
	Metadata(ctx context.Context) (DriverMetadata, error)
	Preflight(ctx context.Context, cfg DriverConfig) ([]PreflightResult, error)
	Provision(ctx context.Context, session SessionContext, cfg DriverConfig, log LogSink) (*ProvisionResult, error)
	Status(ctx context.Context, session SessionContext) (*EnvironmentStatus, error)
	Targets(ctx context.Context, session SessionContext) ([]TargetEndpoint, error)
	Exec(ctx context.Context, target TargetEndpoint, req ExecRequest) (*ExecResult, error)
	OpenPTY(ctx context.Context, target TargetEndpoint, opts PTYOptions) (PTYSession, error)
	FileSystem(ctx context.Context, target TargetEndpoint) (TargetFS, error)
	Teardown(ctx context.Context, session SessionContext, log LogSink) error
	// DiscoverOrphans finds labs that were never removed. If it can't look, for example because a service it asks
	// isn't running, it must return an error, so that urumi cleanup can say that labs may be left.
	DiscoverOrphans(ctx context.Context) ([]OrphanResource, error)
}

// Registry stores the built-in drivers, and the plugins that can be started.
type Registry struct {
	mu      sync.RWMutex
	drivers map[string]Driver
	lazy    map[string]*lazyDriver
}

type lazyDriver struct {
	once sync.Once
	load func() (Driver, error)
	err  error
}

// NewRegistry creates an empty driver registry.
func NewRegistry() *Registry {
	return &Registry{
		drivers: make(map[string]Driver),
		lazy:    make(map[string]*lazyDriver),
	}
}

// Register registers a driver by its Metadata().Name.
func (r *Registry) Register(d Driver) error {
	meta, err := d.Metadata(context.Background())
	if err != nil {
		return fmt.Errorf("read driver metadata: %w", err)
	}
	if meta.Name == "" {
		return fmt.Errorf("driver metadata missing name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drivers[meta.Name] = d
	return nil
}

// RegisterLazy adds a driver that load starts the first time it is needed.
// load runs at most once, and reports its own errors to the user.
func (r *Registry) RegisterLazy(name string, load func() (Driver, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lazy[name] = &lazyDriver{load: load}
}

// Get retrieves a driver by name, and starts it if needed.
func (r *Registry) Get(name string) (Driver, bool) {
	r.mu.RLock()
	d, ok := r.drivers[name]
	lz := r.lazy[name]
	r.mu.RUnlock()
	if ok || lz == nil {
		return d, ok
	}
	lz.once.Do(func() {
		d, err := lz.load()
		r.mu.Lock()
		defer r.mu.Unlock()
		if err != nil {
			lz.err = err
			return
		}
		r.drivers[name] = d
	})
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok = r.drivers[name]
	return d, ok
}

// LoadAll starts every driver that has not been started.
func (r *Registry) LoadAll() {
	r.mu.RLock()
	names := make([]string, 0, len(r.lazy))
	for name := range r.lazy {
		names = append(names, name)
	}
	r.mu.RUnlock()
	sort.Strings(names)
	for _, name := range names {
		r.Get(name)
	}
}

// Failed returns the drivers that failed to start, and why.
func (r *Registry) Failed() map[string]error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	failed := make(map[string]error)
	for name, lz := range r.lazy {
		if lz.err != nil {
			failed[name] = lz.err
		}
	}
	return failed
}

// List returns metadata for all drivers sorted by name. A plugin that has not
// been started only has a name. One that failed to start is left out.
func (r *Registry) List() []DriverMetadata {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]DriverMetadata, 0, len(r.drivers)+len(r.lazy))
	for _, d := range r.drivers {
		if meta, err := d.Metadata(context.Background()); err == nil {
			out = append(out, meta)
		}
	}
	for name, lz := range r.lazy {
		if _, started := r.drivers[name]; !started && lz.err == nil {
			out = append(out, DriverMetadata{Name: name})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
