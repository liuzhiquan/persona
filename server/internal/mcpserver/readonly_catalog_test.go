package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/node/secgate/readonlyreport"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestReadonlyReportsHelperIgnoresFoldingForCodexReadiness(t *testing.T) {
	tools := make([]proto.Tool, 0, len(assistantwire.ReadonlyReportToolNames))
	for _, name := range assistantwire.ReadonlyReportToolNames {
		tools = append(tools, proto.Tool{Name: name, DeferLoading: true})
	}
	tools = append(tools, proto.Tool{Name: "task_plan"})
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(assistantwire.MCPToolsReply{Tools: tools, Folding: true, SOTASurface: true, ReadHints: []string{"hidden"}})
	})
	t.Setenv("PERSONA_TOOL_SET", assistantwire.ReadonlyReportsToolSet)
	snap, err := listToolsOnce(context.Background(), toolSnapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Tools) != len(assistantwire.ReadonlyReportToolNames) {
		t.Fatalf("readonly helper advertised %d tools: %+v", len(snap.Tools), snap.Tools)
	}
	statusTools := map[string]any{}
	for _, tool := range snap.Tools {
		name, _ := tool["name"].(string)
		if !assistantwire.IsReadonlyReportTool(name) {
			t.Fatalf("readonly helper advertised unauthorized tool %q", name)
		}
		statusTools[name] = map[string]any{}
	}
	raw, err := json.Marshal(map[string]any{"data": []any{map[string]any{
		"name": readonlyreport.ServerName, "runtimeStatus": "connected", "tools": statusTools,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	var reply readonlyreport.PreparedStatusReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if err := reply.Check(); err != nil {
		t.Fatalf("Codex readiness rejected helper catalog: %v", err)
	}
}
