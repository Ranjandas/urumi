package terminal

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/Ranjandas/urumi/internal/winjob"
	"golang.org/x/sys/windows"
)

type session struct {
	in, out *os.File // our ends of the terminal's input and output
	process windows.Handle
	job     windows.Handle // holds everything started in the terminal; ends it when closed
	done    chan struct{}
	waitErr error

	mu      sync.Mutex
	console windows.Handle // 0 once closed
	closed  bool
}

// HostShell returns the command for a host terminal. Packs name shells by their Unix path, such as
// /bin/sh, so those are looked up by name on PATH. If shell is empty, it is sh, or PowerShell when
// there is no sh.
func HostShell(shell []string) []string {
	if len(shell) == 0 {
		if _, err := exec.LookPath("sh"); err != nil {
			return []string{"powershell.exe"}
		}
		return []string{"sh"}
	}
	if strings.HasPrefix(shell[0], "/") {
		return append([]string{path.Base(shell[0])}, shell[1:]...)
	}
	return shell
}

// start uses CreateProcess directly, because os/exec cannot attach a process to a pseudoconsole.
func start(cmd *exec.Cmd, rows, cols uint16) (_ *session, err error) {
	// conIn and conOut are the terminal's ends of the pipes.
	conIn, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer conIn.Close()
	out, conOut, err := os.Pipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	defer conOut.Close()
	defer func() {
		if err != nil {
			_ = in.Close()
			_ = out.Close()
		}
	}()

	var console windows.Handle
	size := windows.Coord{X: int16(cols), Y: int16(rows)}
	if err := windows.CreatePseudoConsole(size, windows.Handle(conIn.Fd()), windows.Handle(conOut.Fd()), 0, &console); err != nil {
		return nil, fmt.Errorf("create pseudoconsole: %w", err)
	}
	job, err := winjob.New()
	if err != nil {
		windows.ClosePseudoConsole(console)
		return nil, err
	}
	process, err := createProcess(cmd, console, job)
	if err != nil {
		_ = windows.CloseHandle(job)
		// Nothing has been written, so this cannot block on undrained output.
		windows.ClosePseudoConsole(console)
		return nil, err
	}

	s := &session{in: in, out: out, process: process, job: job, console: console, done: make(chan struct{})}
	go s.wait()
	return s, nil
}

func createProcess(cmd *exec.Cmd, console, job windows.Handle) (windows.Handle, error) {
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	// The attribute's value is the handle itself, not a pointer to it.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		*(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)); err != nil {
		return 0, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// With empty handles, the program uses the terminal even if Urumi's own output is redirected.
	si.Flags = windows.STARTF_USESTDHANDLES

	app, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmd.Args))
	if err != nil {
		return 0, err
	}
	var dir *uint16
	if cmd.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(cmd.Dir); err != nil {
			return 0, err
		}
	}
	// An environment block is a list of NUL-terminated strings with an extra NUL at the end.
	var env []uint16
	for _, kv := range cmd.Environ() {
		if strings.ContainsRune(kv, 0) {
			return 0, fmt.Errorf("environment variable contains NUL")
		}
		env = append(append(env, utf16.Encode([]rune(kv))...), 0)
	}
	env = append(env, 0, 0)

	var pi windows.ProcessInformation
	if err := windows.CreateProcess(app, line, nil, nil, false,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_SUSPENDED,
		&env[0], dir, &si.StartupInfo, &pi); err != nil {
		return 0, fmt.Errorf("start %s: %w", cmd.Path, err)
	}
	defer windows.CloseHandle(pi.Thread)
	// The program starts suspended, so that nothing it starts can be outside the job.
	err = windows.AssignProcessToJobObject(job, pi.Process)
	if err == nil {
		_, err = windows.ResumeThread(pi.Thread)
	}
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Process)
		return 0, fmt.Errorf("start %s in a job object: %w", cmd.Path, err)
	}
	return pi.Process, nil
}

// wait closes the pseudoconsole when the program exits. Only that ends the output, so without it
// readers would wait forever. It also ends anything the program left running in the terminal.
func (s *session) wait() {
	var code uint32
	_, err := windows.WaitForSingleObject(s.process, windows.INFINITE)
	if err == nil {
		err = windows.GetExitCodeProcess(s.process, &code)
	}
	if err == nil && code != 0 {
		err = fmt.Errorf("exit status %d", code)
	}

	s.mu.Lock()
	console := s.console
	s.console = 0
	_ = windows.CloseHandle(s.process)
	s.process = 0
	_ = windows.CloseHandle(s.job)
	s.mu.Unlock()
	s.waitErr = err
	close(s.done)
	// This can block until the rest of the output has been read.
	windows.ClosePseudoConsole(console)
}

func (s *session) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *session) Write(p []byte) (int, error) { return s.in.Write(p) }

func (s *session) Resize(rows, cols uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.console == 0 {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(s.console, windows.Coord{X: int16(cols), Y: int16(rows)})
}

func (s *session) Wait() error {
	<-s.done
	return s.waitErr
}

func (s *session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.process != 0 {
		_ = windows.TerminateJobObject(s.job, 1)
	}
	// Read what is left in case nobody else does, so that closing the pseudoconsole can finish.
	go func() {
		_, _ = io.Copy(io.Discard, s.out)
		_ = s.out.Close()
		_ = s.in.Close()
	}()
	return nil
}
