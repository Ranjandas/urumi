//go:build darwin

package supervisor

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// ReadProcessStartTime returns a stable start-time token for pid on macOS via sysctl kern.proc.pid.
func ReadProcessStartTime(pid int) (string, bool, error) {
	if pid <= 0 {
		return "", false, nil
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		// SysctlKinfoProc reports EIO when the kernel returns no record, i.e. no such process.
		if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.EIO) {
			return "", false, nil
		}
		return "", false, err
	}
	if kp == nil || kp.Proc.P_pid == 0 {
		return "", false, nil
	}
	// BSD SZOMB state is 5.
	if kp.Proc.P_stat == 5 {
		return "", false, nil
	}
	return fmt.Sprintf("darwin:%d.%06d", kp.Proc.P_starttime.Sec, kp.Proc.P_starttime.Usec), true, nil
}
