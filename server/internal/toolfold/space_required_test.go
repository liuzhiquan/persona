package toolfold

import (
	"slices"
	"testing"
)

func TestMissingSpaceTools(t *testing.T) {
	const prefix = "mcp__persona__"
	check := func(name string, names, want []string) {
		if got := MissingSpaceTools(names, prefix); !slices.Equal(got, want) {
			t.Errorf("%s: missing = %v, want %v", name, got, want)
		}
	}
	all := []string{"kb_search", "kb_get", "decisions_query"}
	check("all direct", all, nil)
	check("prefixed", []string{prefix + "kb_search", prefix + "kb_get", prefix + "decisions_query"}, nil)
	check("nothing", nil, all)
	check("decisions folded", []string{"kb_search", "kb_get", "persona_tools_search", "persona_tool_call"}, nil)
	check("kb missing when folded", []string{"kb_get", "persona_tools_search", "persona_tool_call"}, []string{"kb_search"})
	check("compact leader", []string{prefix + "leader_progress", prefix + "persona_tools_search", prefix + "persona_tool_call"}, nil)
	check("leader without a pair", []string{"leader_progress", "persona_tools_search"}, all)
}
