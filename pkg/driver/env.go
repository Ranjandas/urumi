package driver

import (
	"runtime"
	"sort"
	"strings"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// BuildEnvMap merges base ("KEY=VALUE" entries filtered according to policy when
// policy.Inherit is "allowlist") with overlaid layers in order into a deduplicated map.
func BuildEnvMap(base []string, policy *schema.EnvPolicy, layers ...map[string]string) map[string]string {
	out := make(map[string]string)
	allowlist := policy != nil && strings.EqualFold(strings.TrimSpace(policy.Inherit), "allowlist")

	var allowSet map[string]struct{}
	if allowlist {
		allowSet = make(map[string]struct{}, len(policy.Allow))
		for _, name := range policy.Allow {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				allowSet[trimmed] = struct{}{}
			}
		}
	}

	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		if runtime.GOOS == "windows" && strings.EqualFold(k, "PATH") {
			// Windows calls it Path. Packs and lookups in the result use PATH.
			k = "PATH"
		}
		if allowlist {
			if _, allowed := allowSet[k]; !allowed {
				continue
			}
		}
		out[k] = v
	}

	for _, layer := range layers {
		for k, v := range layer {
			if k == "" {
				continue
			}
			out[k] = v
		}
	}
	return out
}

// BuildEnv constructs a sorted, deduplicated, non-nil KEY=VALUE slice suitable for exec.Cmd.Env.
// Returning a non-nil slice even when empty prevents exec.Cmd from falling back to os.Environ().
func BuildEnv(base []string, policy *schema.EnvPolicy, layers ...map[string]string) []string {
	m := BuildEnvMap(base, policy, layers...)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

// IsHostTarget reports whether ep runs directly on the Urumi host machine.
func IsHostTarget(ep TargetEndpoint) bool {
	return ep.Transport.Type == "" || ep.Transport.Type == "local-pty"
}
