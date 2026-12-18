package version

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestCurrentAndJSON(t *testing.T) {
	info := Current()
	if info.Version == "" {
		t.Fatal("expected non-empty version")
	}
	if info.GoVersion != runtime.Version() {
		t.Fatalf("expected GoVersion %q, got %q", runtime.Version(), info.GoVersion)
	}
	if info.Schemas.Scenario != ScenarioSchema {
		t.Fatalf("unexpected scenario schema: %q", info.Schemas.Scenario)
	}
	if info.PluginProtocol != DriverPluginProtocol {
		t.Fatalf("unexpected pluginProtocol: %q", info.PluginProtocol)
	}

	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if !strings.Contains(string(raw), `"scenario":"urumi.dev/v1beta1"`) {
		t.Fatalf("schemas JSON = %s, want a scenario key", raw)
	}
	var decoded Info
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if decoded != info {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", decoded, info)
	}
}

func TestParseSemVerAndCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.4.0", "0.4.0", 0},
		{"0.5.0", "0.4.9", 1},
		{"1.0.0", "1.0.0-rc.1", 1},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1},
		{"1.0.0-1", "1.0.0-beta", -1},
	}
	for _, tc := range cases {
		sa, err := ParseSemVer(tc.a)
		if err != nil {
			t.Fatalf("ParseSemVer(%q): %v", tc.a, err)
		}
		sb, err := ParseSemVer(tc.b)
		if err != nil {
			t.Fatalf("ParseSemVer(%q): %v", tc.b, err)
		}
		if got := Compare(sa, sb); got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	for _, bad := range []string{"", "1.0", "v1.2.x", "1.0.0-"} {
		if _, err := ParseSemVer(bad); err == nil {
			t.Errorf("expected error parsing %q", bad)
		}
	}
}

func TestSatisfiesMin(t *testing.T) {
	ok, err := SatisfiesMin("0.0.0-dev", "1.2.0")
	if err != nil || !ok {
		t.Fatalf("expected dev build to satisfy valid minVersion, got ok=%v err=%v", ok, err)
	}

	ok, err = SatisfiesMin("v0.4.0", "0.4.0")
	if err != nil || !ok {
		t.Fatalf("expected 0.4.0 to satisfy 0.4.0, got ok=%v err=%v", ok, err)
	}

	ok, err = SatisfiesMin("0.3.9", "0.4.0")
	if err != nil || ok {
		t.Fatalf("expected 0.3.9 not to satisfy 0.4.0, got ok=%v err=%v", ok, err)
	}

	if _, err := SatisfiesMin("0.4.0", "not-a-semver"); err == nil {
		t.Fatal("expected error for invalid minVersion")
	}
}

func TestIsSourceBuild(t *testing.T) {
	for v, want := range map[string]bool{
		"0.0.0-dev":                true,
		"v1.0.0-40-g00d1360":       true,
		"v1.0.0-40-g00d1360-dirty": true,
		"v1.0.0-dirty":             true,
		"00d1360":                  true,
		"v1.0.0":                   false,
		"1.1.0-rc.1":               false,
		"1.1.0-beta.2":             false,
	} {
		if got := IsSourceBuild(v); got != want {
			t.Errorf("IsSourceBuild(%q) = %v, want %v", v, got, want)
		}
	}
	if ok, err := SatisfiesMin("v1.0.0-40-g00d1360", "1.1.0"); err != nil || !ok {
		t.Errorf("a build from source must run newer packs: %v, %v", ok, err)
	}
}
