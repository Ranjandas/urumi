//go:build linux && !amd64 && !arm64

package sandbox

// The sandbox's filter is written for amd64 and arm64. On other architectures available() says so.
const (
	auditArch = 0
	hasX32    = false
)
