package supervisor

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type managedProc struct {
	name        string
	cmd         *exec.Cmd
	pid         int
	pgid        int
	startTime   string
	stopSignal  string
	stopTimeout time.Duration
	logger      *cappedLogWriter
	pumpDone    chan struct{}
	done        chan struct{}

	stoppedExplicit atomic.Bool
}

// RunDaemon executes the `urumi internal-supervise` protocol over stdin/stdout.
// It runs detached from Urumi's terminal, with each child in its own process group (Unix) or Job
// Object (Windows).
func RunDaemon(stdin io.Reader, stdout io.Writer) error {
	surviveHangup()

	var writeMu sync.Mutex
	enc := json.NewEncoder(stdout)
	emit := func(ev supervisorEvent) {
		writeMu.Lock()
		_ = enc.Encode(ev)
		writeMu.Unlock()
	}

	var detached atomic.Bool
	var procsMu sync.Mutex
	var procs []*managedProc

	selfPID, selfPGID, selfStart := currentProcessInfo()
	emit(supervisorEvent{
		Type:      "ready",
		PID:       selfPID,
		PGID:      selfPGID,
		StartTime: selfStart,
	})

	cmdCh := make(chan supervisorCmd, 16)
	go func() {
		defer close(cmdCh)
		sc := bufio.NewScanner(stdin)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var c supervisorCmd
			if err := json.Unmarshal([]byte(line), &c); err != nil {
				emit(supervisorEvent{Type: "error", Error: fmt.Sprintf("decode command: %v", err)})
				continue
			}
			cmdCh <- c
		}
	}()

	sigCh := make(chan struct{}, 1)
	rawSig := make(chan osSignalAlias, 2)
	signal.Notify(rawSig, stopSignals()...)
	defer signal.Stop(rawSig)
	go func() {
		for range rawSig {
			select {
			case sigCh <- struct{}{}:
			default:
			}
		}
	}()

	stopOne := func(mp *managedProc) {
		if mp == nil {
			return
		}
		mp.stoppedExplicit.Store(true)
		select {
		case <-mp.done:
			return
		default:
		}
		waitOrEscalateDone(mp.pid, mp.pgid, mp.stopSignal, mp.stopTimeout, mp.done)
	}

	stopByName := func(name string) {
		procsMu.Lock()
		var targets []*managedProc
		for _, mp := range procs {
			if mp.name == name {
				targets = append(targets, mp)
			}
		}
		procsMu.Unlock()
		for i := len(targets) - 1; i >= 0; i-- {
			stopOne(targets[i])
		}
	}

	stopAll := func() {
		procsMu.Lock()
		snapshot := make([]*managedProc, len(procs))
		copy(snapshot, procs)
		procsMu.Unlock()
		for i := len(snapshot) - 1; i >= 0; i-- {
			stopOne(snapshot[i])
		}
	}

	waitAll := func() {
		procsMu.Lock()
		snapshot := make([]*managedProc, len(procs))
		copy(snapshot, procs)
		procsMu.Unlock()
		for _, mp := range snapshot {
			<-mp.done
		}
	}

	handleStart := func(req supervisorCmd) {
		if req.Name == "" || len(req.Command) == 0 {
			emit(supervisorEvent{Type: "error", Name: req.Name, Error: "start requires name and command"})
			return
		}

		logger, err := newCappedLogWriter(req.LogPath, defaultTailLines, func(line string) {
			if !detached.Load() {
				emit(supervisorEvent{Type: "log", Name: req.Name, Line: line})
			}
		})
		if err != nil {
			emit(supervisorEvent{Type: "error", Name: req.Name, Error: err.Error()})
			return
		}

		cmd := exec.Command(req.Command[0], req.Command[1:]...)
		if req.Workdir != "" {
			cmd.Dir = req.Workdir
		}
		// Never inherit supervisor's stdin into lab children.
		cmd.Stdin = nil
		if req.Env != nil {
			cmd.Env = req.Env
		} else {
			cmd.Env = []string{}
		}
		setChildSysProcAttr(cmd)

		rPipe, wPipe, err := createPipe()
		if err != nil {
			_ = logger.Close()
			emit(supervisorEvent{Type: "error", Name: req.Name, Error: fmt.Sprintf("create output pipe: %v", err)})
			return
		}
		cmd.Stdout = wPipe
		cmd.Stderr = wPipe

		if err := cmd.Start(); err != nil {
			_ = wPipe.Close()
			_ = rPipe.Close()
			_ = logger.Close()
			emit(supervisorEvent{Type: "error", Name: req.Name, Error: fmt.Sprintf("start %q: %v", req.Command[0], err)})
			return
		}
		_ = wPipe.Close()

		pid := cmd.Process.Pid
		if err := adoptChild(pid); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = rPipe.Close()
			_ = logger.Close()
			emit(supervisorEvent{Type: "error", Name: req.Name, Error: fmt.Sprintf("start %q: %v", req.Command[0], err)})
			return
		}
		pgid := childProcessGroup(pid)
		startTime, _, _ := ReadProcessStartTime(pid)
		stopTimeout := time.Duration(req.StopTimeoutMs) * time.Millisecond
		if stopTimeout <= 0 {
			stopTimeout = 10 * time.Second
		}

		mp := &managedProc{
			name:        req.Name,
			cmd:         cmd,
			pid:         pid,
			pgid:        pgid,
			startTime:   startTime,
			stopSignal:  req.StopSignal,
			stopTimeout: stopTimeout,
			logger:      logger,
			pumpDone:    make(chan struct{}),
			done:        make(chan struct{}),
		}

		procsMu.Lock()
		procs = append(procs, mp)
		procsMu.Unlock()

		go func() {
			defer close(mp.pumpDone)
			_, _ = io.Copy(logger, rPipe)
			_ = rPipe.Close()
			_ = logger.Close()
		}()

		emit(supervisorEvent{
			Type:      "started",
			Name:      req.Name,
			PID:       pid,
			PGID:      pgid,
			StartTime: startTime,
		})

		go func() {
			waitErr := cmd.Wait()
			if !mp.stoppedExplicit.Load() {
				// The process died by itself. Children left in its group would leak, and any
				// holding the output pipe would delay the exit event.
				killGroup(pgid)
			}
			<-mp.pumpDone
			code := 0
			errText := ""
			if waitErr != nil {
				var exitErr *exec.ExitError
				if errors.As(waitErr, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					code = -1
				}
				errText = waitErr.Error()
			}
			close(mp.done)
			if !detached.Load() {
				emit(supervisorEvent{
					Type:     "exited",
					Name:     req.Name,
					PID:      pid,
					ExitCode: &code,
					Error:    errText,
				})
			}
		}()
	}

	for {
		select {
		case c, ok := <-cmdCh:
			if !ok {
				if detached.Load() {
					waitAll()
					return nil
				}
				stopAll()
				return nil
			}
			switch c.Type {
			case "start":
				handleStart(c)
			case "stop":
				if c.Name != "" {
					stopByName(c.Name)
					emit(supervisorEvent{Type: "stopped", Name: c.Name})
				} else {
					stopAll()
					emit(supervisorEvent{Type: "stopped"})
					return nil
				}
			case "detach":
				detached.Store(true)
				emit(supervisorEvent{Type: "detached"})
			}
		case <-sigCh:
			if !detached.Load() {
				stopAll()
				return nil
			}
		}
	}
}
