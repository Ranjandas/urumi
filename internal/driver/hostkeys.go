package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/Ranjandas/urumi/pkg/driver"
	"golang.org/x/crypto/ssh"
)

const (
	// metaHostKeyFile names the file that remembers the host keys of a session's SSH targets.
	metaHostKeyFile = "sshKnownHostsFile"
	// metaHostKey holds the public host key that the pack's outputs promise for a target.
	metaHostKey = "sshHostKey"
)

// hostKeys maps a file name to the fingerprint of each target in it. Targets without a file are
// remembered for as long as Urumi runs.
var (
	hostKeysMu sync.Mutex
	hostKeys   = map[string]map[string]string{}
)

func hostKeyFile(target driver.TargetEndpoint) string {
	file, _ := target.Metadata[metaHostKeyFile].(string)
	return file
}

func loadHostKeysLocked(file string) (map[string]string, error) {
	if file == "" {
		if hostKeys[file] == nil {
			hostKeys[file] = map[string]string{}
		}
		return hostKeys[file], nil
	}
	known := map[string]string{}
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return known, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &known)
	}
	if err != nil {
		return nil, fmt.Errorf("read known SSH host keys: %w", err)
	}
	return known, nil
}

func hostKeyID(target driver.TargetEndpoint, addr string) string {
	if target.ID != "" && hostKeyFile(target) != "" {
		return target.ID
	}
	return target.ID + "@" + addr
}

func rememberHostKey(target driver.TargetEndpoint, addr, fingerprint string) error {
	hostKeysMu.Lock()
	defer hostKeysMu.Unlock()
	return rememberHostKeyLocked(target, addr, fingerprint)
}

func rememberHostKeyLocked(target driver.TargetEndpoint, addr, fingerprint string) error {
	file := hostKeyFile(target)
	known, err := loadHostKeysLocked(file)
	if err != nil {
		return err
	}
	known[hostKeyID(target, addr)] = fingerprint
	if file == "" {
		return nil
	}
	raw, err := json.Marshal(known)
	if err != nil {
		return err
	}
	if err := os.WriteFile(file+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

// checkHostKey accepts a target's first host key and then only that one. If the pack's outputs give
// a key, the first one must match it.
func checkHostKey(target driver.TargetEndpoint, addr string, key ssh.PublicKey) error {
	hostKeysMu.Lock()
	defer hostKeysMu.Unlock()
	known, err := loadHostKeysLocked(hostKeyFile(target))
	if err != nil {
		return err
	}
	got := ssh.FingerprintSHA256(key)
	want, seen := known[hostKeyID(target, addr)]
	if !seen {
		if promised, _ := target.Metadata[metaHostKey].(string); strings.TrimSpace(promised) != "" {
			pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(promised))
			if err != nil {
				return fmt.Errorf("the pack's SSH host key for target %q is not valid: %w", target.ID, err)
			}
			want, seen = ssh.FingerprintSHA256(pub), true
		}
	}
	if seen && want != got {
		return &driver.HostKeyChangedError{TargetID: target.ID, Want: want, Got: got}
	}
	if seen && known[hostKeyID(target, addr)] == got {
		return nil
	}
	return rememberHostKeyLocked(target, addr, got)
}
