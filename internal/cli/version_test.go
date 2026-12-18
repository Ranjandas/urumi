package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/version"
)

func TestVersionText(t *testing.T) {
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("urumi version failed: %v", err)
	}
	got := out.String()
	for _, want := range []string{"Urumi:", version.ScenarioSchema, version.DriverPluginProtocol, "Drivers:"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in output:\n%s", want, got)
		}
	}
}

func TestVersionJSON(t *testing.T) {
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"version", "--json"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("urumi version --json failed: %v", err)
	}

	var info struct {
		version.Info
		Drivers []driver.DriverMetadata `json:"drivers"`
	}
	if err := json.Unmarshal(out.Bytes(), &info); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}
	if info.Schemas.Catalog != version.CatalogSchema || info.Schemas.Report != version.ReportSchema {
		t.Fatalf("unexpected schemas in JSON: %+v", info.Schemas)
	}
	if len(info.Drivers) < 3 {
		t.Fatalf("expected at least 3 built-in drivers, got %+v", info.Drivers)
	}
}
