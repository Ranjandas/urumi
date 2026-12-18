package version

import (
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// Build-time metadata populated via -ldflags.
var (
	Version   = "0.0.0-dev"
	Commit    = "none"
	BuildDate = "unknown"
)

// Contract and schema version constants.
const (
	ScenarioSchema       = "urumi.dev/v1beta1"
	DriverPluginProtocol = "driver.v0"
	CatalogSchema        = "urumi.dev/v1beta1"
	ReportSchema         = "report.v1"
)

// Schemas lists supported manifest, catalog, and report schemas.
type Schemas struct {
	// Scenario is the apiVersion of a scenario manifest (urumi.yaml, kind: Scenario).
	Scenario string `json:"scenario"`
	Catalog  string `json:"catalog"`
	Report   string `json:"report"`
}

// Info describes the Urumi binary build and supported contract versions.
type Info struct {
	Version        string  `json:"version"`
	Commit         string  `json:"commit"`
	BuildDate      string  `json:"buildDate"`
	GoVersion      string  `json:"goVersion"`
	Platform       string  `json:"platform"`
	PluginProtocol string  `json:"pluginProtocol"`
	Schemas        Schemas `json:"schemas"`
}

// Current returns the build and contract metadata for the running binary.
func Current() Info {
	return Info{
		Version:        Version,
		Commit:         Commit,
		BuildDate:      BuildDate,
		GoVersion:      runtime.Version(),
		Platform:       fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		PluginProtocol: DriverPluginProtocol,
		Schemas: Schemas{
			Scenario: ScenarioSchema,
			Catalog:  CatalogSchema,
			Report:   ReportSchema,
		},
	}
}

// SemVer represents a parsed semantic version.
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
}

// ParseSemVer parses a semantic version string with an optional leading "v".
func ParseSemVer(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return SemVer{}, fmt.Errorf("empty version string")
	}

	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}

	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		if pre == "" {
			return SemVer{}, fmt.Errorf("invalid prerelease in version %q", raw)
		}
		s = s[:idx]
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("invalid semver %q: expected MAJOR.MINOR.PATCH", raw)
	}

	major, err := parseUintPart(parts[0], raw)
	if err != nil {
		return SemVer{}, err
	}
	minor, err := parseUintPart(parts[1], raw)
	if err != nil {
		return SemVer{}, err
	}
	patch, err := parseUintPart(parts[2], raw)
	if err != nil {
		return SemVer{}, err
	}

	return SemVer{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: pre,
	}, nil
}

func parseUintPart(part, full string) (int, error) {
	if part == "" {
		return 0, fmt.Errorf("invalid semver %q: empty numeric component", full)
	}
	v, err := strconv.Atoi(part)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid semver %q: non-numeric component %q", full, part)
	}
	return v, nil
}

// Compare compares two semantic versions, returning -1, 0, or 1.
func Compare(a, b SemVer) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}
	return comparePrerelease(a.Prerelease, b.Prerelease)
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	return 1
}

func comparePrerelease(a, b string) int {
	ap := strings.Split(a, ".")
	bp := strings.Split(b, ".")
	n := len(ap)
	if len(bp) < n {
		n = len(bp)
	}
	for i := 0; i < n; i++ {
		if ap[i] == bp[i] {
			continue
		}
		ai, aErr := strconv.Atoi(ap[i])
		bi, bErr := strconv.Atoi(bp[i])
		switch {
		case aErr == nil && bErr == nil:
			return cmpInt(ai, bi)
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		default:
			if ap[i] < bp[i] {
				return -1
			}
			return 1
		}
	}
	if len(ap) == len(bp) {
		return 0
	}
	if len(ap) < len(bp) {
		return -1
	}
	return 1
}

// gitDescribeRe matches what "git describe --dirty --always" prints for a commit that is not a clean tag:
// v1.0.0-40-g00d1360, v1.0.0-dirty or 00d1360.
var gitDescribeRe = regexp.MustCompile(`(-\d+-g[0-9a-f]{7,40})(-dirty)?$|-dirty$|^[0-9a-f]{7,40}$`)

// IsSourceBuild reports whether v is a version that "make build" gives to unreleased code.
func IsSourceBuild(v string) bool {
	v = strings.TrimSpace(v)
	return strings.HasPrefix(strings.TrimPrefix(v, "v"), "0.0.0-dev") || gitDescribeRe.MatchString(v)
}

// SatisfiesMin checks whether current meets or exceeds minVersion.
// Builds from source satisfy any valid minimum version, because nobody knows which release they become.
func SatisfiesMin(current, minVersion string) (bool, error) {
	if strings.TrimSpace(minVersion) == "" {
		return true, nil
	}
	minSV, err := ParseSemVer(minVersion)
	if err != nil {
		return false, err
	}
	curTrim := strings.TrimSpace(current)
	if IsSourceBuild(curTrim) {
		return true, nil
	}
	curSV, err := ParseSemVer(curTrim)
	if err != nil {
		return false, err
	}
	return Compare(curSV, minSV) >= 0, nil
}
