package supervisor

// supervisorCmd is a single JSON-line command sent from Urumi to `urumi internal-supervise`.
type supervisorCmd struct {
	Type          string   `json:"type"` // start | stop | detach
	Name          string   `json:"name,omitempty"`
	Command       []string `json:"command,omitempty"`
	Workdir       string   `json:"workdir,omitempty"`
	Env           []string `json:"env,omitempty"`
	LogPath       string   `json:"logPath,omitempty"`
	StopSignal    string   `json:"stopSignal,omitempty"`
	StopTimeoutMs int64    `json:"stopTimeoutMs,omitempty"`
}

// supervisorEvent is a single JSON-line event emitted from `urumi internal-supervise` to Urumi.
type supervisorEvent struct {
	Type      string `json:"type"` // ready | started | log | exited | stopped | detached | error
	Name      string `json:"name,omitempty"`
	PID       int    `json:"pid,omitempty"`
	PGID      int    `json:"pgid,omitempty"`
	StartTime string `json:"startTime,omitempty"`
	Line      string `json:"line,omitempty"`
	ExitCode  *int   `json:"exitCode,omitempty"`
	Error     string `json:"error,omitempty"`
}
