package nodekit

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestVisitorIsolationHelpers(t *testing.T) {
	if args := VisitorSettingArgs(); !slices.Equal(args, []string{"--setting-sources", ""}) {
		t.Fatalf("VisitorSettingArgs = %v", args)
	}
	s := map[string]any{"autoMemoryDirectory": "/home/owner/.persona/memory"}
	ApplyVisitorIsolation(s, []string{"/home/owner/.persona/assistant/CLAUDE.md"})
	if _, has := s["autoMemoryDirectory"]; has {
		t.Fatalf("ApplyVisitorIsolation kept autoMemoryDirectory: %v", s)
	}
	env, _ := s["env"].(map[string]any)
	if env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] != "1" || env["ENABLE_TOOL_SEARCH"] != "false" {
		t.Fatalf("ApplyVisitorIsolation env = %v", env)
	}
	if excludes, _ := s["claudeMdExcludes"].([]string); !slices.Equal(excludes, []string{"/home/owner/.persona/assistant/CLAUDE.md"}) {
		t.Fatalf("ApplyVisitorIsolation claudeMdExcludes = %v", excludes)
	}

	// Hook allowlist: only Persona MCP tools pass; built-ins and third-party MCPs are denied.
	for _, allowed := range []string{"mcp__persona__kb_search", "mcp__persona__persona_tool_call"} {
		if !VisitorHookAllowsTool(allowed) {
			t.Errorf("VisitorHookAllowsTool(%q) = false, want true", allowed)
		}
	}
	for _, denied := range []string{"", "Bash", "PowerShell", "Read", "Write", "Edit", "Glob", "Grep", "Agent", "Skill", "WebFetch", "WebSearch", "ExitPlanMode", "mcp__owner_secret__read"} {
		if VisitorHookAllowsTool(denied) {
			t.Errorf("VisitorHookAllowsTool(%q) = true, want false", denied)
		}
	}

	if VisitorFrom(context.Background()) || !VisitorFrom(WithVisitor(context.Background())) {
		t.Fatal("WithVisitor / VisitorFrom context flag broken")
	}
	if line := VisitorUnisolatedLog("sess-1", "codex"); !strings.Contains(line, "visitor session runs without isolation: runtime codex has none") || !strings.Contains(line, "sess-1") {
		t.Fatalf("VisitorUnisolatedLog = %q", line)
	}
	filtered := FilterVisitorRuntimeTools([]string{"kb_search", "memory_read", "memory_write", "larkx_guest_reply", "BAD-NAME"}, func(name string) bool {
		return !strings.Contains(name, "-") && name == strings.ToLower(name)
	})
	if !slices.Equal(filtered, []string{"kb_search", "larkx_guest_reply"}) {
		t.Fatalf("FilterVisitorRuntimeTools = %v", filtered)
	}
	if fallback := FilterVisitorRuntimeTools(nil, nil); !slices.Equal(fallback, []string{"larkx_guest_reply"}) {
		t.Fatalf("FilterVisitorRuntimeTools fallback = %v", fallback)
	}
}
