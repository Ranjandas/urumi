package hostinfo

import "golang.org/x/sys/unix"

// TotalMemory returns the physical memory in bytes.
func TotalMemory() (uint64, error) {
	return unix.SysctlUint64("hw.memsize")
}
