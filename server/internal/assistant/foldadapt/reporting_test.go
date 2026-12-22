package foldadapt

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/toolfold"
)

func TestFilterVisibleKeepsReadonlyReportAllowlist(t *testing.T) {
	alias := "mcp__" + compat.MCPServer + "__report_to_supervisor"
	tools := []proto.Tool{
		{Name: alias, DeferLoading: true},
		{Name: "todo_repositories_get", DeferLoading: true},
		{Name: "todo_decisions", DeferLoading: true},
		{Name: "task_plan", DeferLoading: true},
	}
	visibility := assistantwire.ToolVisibilityDecision{
		Mode:     assistantwire.ToolVisibilityCheck,
		Denylist: []string{"todo_decisions"},
	}
	got := FilterVisible(tools, assistantwire.ReadonlyReportsToolSet, visibility)
	if len(got) != 2 || got[0].Name != "report_to_supervisor" || got[1].Name != "todo_repositories_get" {
		t.Fatalf("FilterVisible = %+v", got)
	}
	for _, tool := range got {
		if tool.DeferLoading {
			t.Fatalf("readonly report tool kept deferred mark: %+v", tool)
		}
	}
	all := FilterVisible(tools[:2], assistantwire.ReadonlyReportsToolSet, assistantwire.ToolVisibilityDecision{Mode: assistantwire.ToolVisibilityOpen})
	if len(all) != 2 {
		t.Fatalf("FilterVisible open = %+v", all)
	}
}

func TestFilterBaselineForToolSetSkipsReadonlyReportCatalog(t *testing.T) {
	tools := []proto.Tool{
		{Name: "secret_run"},
		{Name: "todo_repositories_get"},
	}
	got := FilterBaselineForToolSet(assistantwire.ReadonlyReportsToolSet, true, tools, toolfold.SceneOrdinary, toolfold.SensitiveModeExclude, nil, nil)
	if len(got) != len(tools) {
		t.Fatalf("readonly report catalog was baseline-filtered: %+v", got)
	}
	got = FilterBaselineForToolSet("", true, tools, toolfold.SceneOrdinary, toolfold.SensitiveModeExclude, nil, nil)
	if len(got) != 1 || got[0].Name != "todo_repositories_get" {
		t.Fatalf("ordinary catalog baseline filter = %+v", got)
	}
}
