package sandbox

import "golang.org/x/sys/unix"

const (
	auditArch = unix.AUDIT_ARCH_X86_64
	// hasX32 is true where the x32 ABI's calls, marked with a high bit, must be refused.
	hasX32 = true
)
