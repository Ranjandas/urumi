package pack

import (
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/toolcache"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func toolsScenario(tools ...schema.ToolSpec) *schema.Scenario {
	return &schema.Scenario{Infrastructure: schema.Infrastructure{
		DefaultProfile: "local",
		Profiles: map[string]schema.ProfileSpec{"local": {
			Driver: "exec",
			Config: map[string]any{"up": "true", "down": "true"},
			Tools:  tools,
		}},
	}}
}

func tofuTool(sha string) schema.ToolSpec {
	return schema.ToolSpec{Name: "tofu", Version: "1.11.2", Files: map[string]schema.ToolFile{
		toolcache.Platform(): {URL: "https://example.com/tofu.tar.gz", SHA256: sha, Size: 31892527},
		"plan9/amd64":        {URL: "https://example.com/other", SHA256: strings.Repeat("c", 64), Size: 1},
	}}
}

func TestToolsInTheTrustQuestion(t *testing.T) {
	sha := strings.Repeat("a", 64)
	p := toolsScenario(tofuTool(sha), schema.ToolSpec{Name: "only-elsewhere", Version: "1", Files: map[string]schema.ToolFile{
		"plan9/amd64": {URL: "https://example.com/x", SHA256: sha, Size: 1},
	}})

	rv := Review(t.TempDir(), p, "local", true)
	var item *HostItem
	for i := range rv.Items {
		if strings.HasPrefix(rv.Items[i].Text, "Downloads") {
			item = &rv.Items[i]
		}
	}
	if item == nil {
		t.Fatalf("the review doesn't list the downloads: %+v", rv.Items)
	}
	if item.Area != AreaPrograms || len(item.Details) != 1 || item.Details[0] != "tofu 1.11.2 from example.com, 30 MB" {
		t.Errorf("downloads item = %+v; want only this computer's download, with its size and host", item)
	}
	if rv.State != StateMore || !strings.Contains(strings.Join(rv.Asks, ";"), "download tofu") {
		t.Errorf("state %q, asks %v; want the downloads asked for", rv.State, rv.Asks)
	}

	asked := GrantFor(p.Infrastructure.Profiles["local"])
	if !asked.Extra() || len(asked.Tools) != 1 {
		t.Fatalf("GrantFor = %+v; want one tool to agree to", asked)
	}
	agreed := Grant{}.Merge(asked)
	if !agreed.Covers(asked) {
		t.Error("what was agreed doesn't cover the same tools")
	}
	changed := GrantFor(toolsScenario(tofuTool(strings.Repeat("b", 64))).Infrastructure.Profiles["local"])
	if agreed.Covers(changed) {
		t.Error("a tool whose file changed was not asked about again")
	}
	more := GrantFor(toolsScenario(tofuTool(sha), schema.ToolSpec{Name: "jq", Version: "1.7", Files: map[string]schema.ToolFile{
		toolcache.Platform(): {URL: "https://example.com/jq", SHA256: sha, Size: 10},
	}}).Infrastructure.Profiles["local"])
	if agreed.Covers(more) {
		t.Error("a new tool was not asked about")
	}
	if fewer := GrantFor(toolsScenario().Infrastructure.Profiles["local"]); !agreed.Covers(fewer) {
		t.Error("a profile without tools needs asking again")
	}
}
