package driver

import (
	"maps"
	"slices"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestBuildEnvTable(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/alice",
		"AWS_SECRET_ACCESS_KEY=real-host-secret",
		"AWS_PROFILE=prod",
		"AWS_PROFILE=prod-dup",
		"LANG=en_US.UTF-8",
		"=empty-key",
		"NO_EQUALS",
	}

	tests := []struct {
		name      string
		base      []string
		policy    *schema.EnvPolicy
		layers    []map[string]string
		wantMap   map[string]string
		wantSlice []string
	}{
		{
			name:   "nil policy inherits all base entries and deduplicates",
			base:   base,
			policy: nil,
			layers: []map[string]string{
				{"FOO": "layer1", "LANG": "C.UTF-8"},
				{"FOO": "layer2"},
			},
			wantMap: map[string]string{
				"AWS_PROFILE":           "prod-dup",
				"AWS_SECRET_ACCESS_KEY": "real-host-secret",
				"FOO":                   "layer2",
				"HOME":                  "/Users/alice",
				"LANG":                  "C.UTF-8",
				"PATH":                  "/usr/bin:/bin",
			},
			wantSlice: []string{
				"AWS_PROFILE=prod-dup",
				"AWS_SECRET_ACCESS_KEY=real-host-secret",
				"FOO=layer2",
				"HOME=/Users/alice",
				"LANG=C.UTF-8",
				"PATH=/usr/bin:/bin",
			},
		},
		{
			name:   "explicit inherit all behaves identically to nil policy",
			base:   base,
			policy: &schema.EnvPolicy{Inherit: "all"},
			layers: []map[string]string{{"HOME": "/tmp/home"}},
			wantMap: map[string]string{
				"AWS_PROFILE":           "prod-dup",
				"AWS_SECRET_ACCESS_KEY": "real-host-secret",
				"HOME":                  "/tmp/home",
				"LANG":                  "en_US.UTF-8",
				"PATH":                  "/usr/bin:/bin",
			},
			wantSlice: []string{
				"AWS_PROFILE=prod-dup",
				"AWS_SECRET_ACCESS_KEY=real-host-secret",
				"HOME=/tmp/home",
				"LANG=en_US.UTF-8",
				"PATH=/usr/bin:/bin",
			},
		},
		{
			name: "allowlist filters base and preserves precedence across layers",
			base: base,
			policy: &schema.EnvPolicy{
				Inherit: "allowlist",
				Allow:   []string{" PATH ", "LANG"},
			},
			layers: []map[string]string{
				{"HOME": "/session/home", "VAR": "from-set"},
				{"VAR": "from-hook", "HOOK_ONLY": "1"},
				{"URUMI_SESSION_ID": "sess-1"},
			},
			wantMap: map[string]string{
				"URUMI_SESSION_ID": "sess-1",
				"HOME":             "/session/home",
				"HOOK_ONLY":        "1",
				"LANG":             "en_US.UTF-8",
				"PATH":             "/usr/bin:/bin",
				"VAR":              "from-hook",
			},
			wantSlice: []string{
				"HOME=/session/home",
				"HOOK_ONLY=1",
				"LANG=en_US.UTF-8",
				"PATH=/usr/bin:/bin",
				"URUMI_SESSION_ID=sess-1",
				"VAR=from-hook",
			},
		},
		{
			name: "empty allowlist produces empty non-nil slice",
			base: base,
			policy: &schema.EnvPolicy{
				Inherit: "allowlist",
				Allow:   []string{},
			},
			layers:    nil,
			wantMap:   map[string]string{},
			wantSlice: []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotMap := BuildEnvMap(tc.base, tc.policy, tc.layers...)
			if !maps.Equal(gotMap, tc.wantMap) {
				t.Fatalf("BuildEnvMap mismatch:\ngot:  %#v\nwant: %#v", gotMap, tc.wantMap)
			}
			gotSlice := BuildEnv(tc.base, tc.policy, tc.layers...)
			if gotSlice == nil {
				t.Fatal("BuildEnv must always return a non-nil slice so exec.Cmd does not inherit host env")
			}
			if !slices.Equal(gotSlice, tc.wantSlice) {
				t.Fatalf("BuildEnv mismatch:\ngot:  %#v\nwant: %#v", gotSlice, tc.wantSlice)
			}
		})
	}
}

func TestIsHostTarget(t *testing.T) {
	cases := []struct {
		transportType string
		want          bool
	}{
		{"", true},
		{"local-pty", true},
		{"docker-exec", false},
		{"ssh", false},
		{"http-proxy", false},
	}
	for _, tc := range cases {
		ep := TargetEndpoint{Transport: schema.TransportSpec{Type: tc.transportType}}
		if got := IsHostTarget(ep); got != tc.want {
			t.Errorf("IsHostTarget(%q) = %v, want %v", tc.transportType, got, tc.want)
		}
	}
}
