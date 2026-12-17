package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionArgsOnlyAllowVersionFlags(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packs", "kubernetes-ops-mini", ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	for args, valid := range map[string]bool{
		`["--version"]`:           true,
		`["version", "--client"]`: true,
		`["-c", "reboot"]`:        false,
		`["version; reboot"]`:     false,
	} {
		manifest := strings.Replace(string(raw), "  preflight:\n", "  preflight:\n    binaries:\n      - name: docker\n        versionArgs: "+args+"\n", 1)
		if issues := validateJSONSchema([]byte(manifest)); (len(issues) == 0) != valid {
			t.Errorf("versionArgs %s: valid = %v, issues = %+v", args, !valid, issues)
		}
	}
}
