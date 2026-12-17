package hostinfo

import (
	"path/filepath"
	"testing"
)

func TestHostInfo(t *testing.T) {
	if mem, err := TotalMemory(); err != nil || mem < 64<<20 {
		t.Errorf("TotalMemory() = %d, %v", mem, err)
	}
	if free, err := FreeDisk(filepath.Join(t.TempDir(), "not", "there", "yet")); err != nil || free == 0 {
		t.Errorf("FreeDisk() = %d, %v", free, err)
	}
}
