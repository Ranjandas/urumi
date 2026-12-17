//go:build linux

package supervisor

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// ReadProcessStartTime returns field 22 (starttime in clock ticks) from /proc/<pid>/stat on Linux.
func ReadProcessStartTime(pid int) (string, bool, error) {
	if pid <= 0 {
		return "", false, nil
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	text := string(raw)
	rparen := strings.LastIndexByte(text, ')')
	if rparen < 0 || rparen+2 >= len(text) {
		return "", false, fmt.Errorf("malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(text[rparen+2:])
	if len(fields) < 20 {
		return "", false, fmt.Errorf("truncated /proc/%d/stat (%d fields)", pid, len(fields))
	}
	// fields[0] is state (field 3), fields[19] is starttime (field 22).
	if fields[0] == "Z" || fields[0] == "X" {
		return "", false, nil
	}
	return "linux:" + fields[19], true, nil
}
