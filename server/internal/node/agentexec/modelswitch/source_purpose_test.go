package modelswitch_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
)

func TestCodexModelSourcePurposeHeaderOrthogonal(t *testing.T) {
	t.Setenv(modelhttp.SourceHostsEnv, "*.example.com")
	home, cwd, env := sourceCodexFixture(t, sourceCodexProvider)
	source := modelhttp.Source{Role: "background", Purpose: "launcher.check"}
	raw, _ := json.Marshal(source)
	inputEnv := append(modelswitch.WithoutEnv(env, []string{modelswitch.ModelSourceEnv}), modelswitch.ModelSourceEnv+"="+string(raw))

	argv, outEnv := modelswitch.CodexModelSource([]string{"codex", "exec", "-"}, inputEnv, cwd, home)
	cfg, err := modelhttp.CodexConfig(argv, outEnv, cwd, home)
	if err != nil {
		t.Fatal(err)
	}
	provider := cfg["model_providers"].(map[string]any)["custom"].(map[string]any)
	bindings := provider["env_http_headers"].(map[string]any)

	roleVar, _ := bindings[modelhttp.RoleHeader].(string)
	purposeVar, _ := bindings[modelhttp.PurposeHeader].(string)
	if modelhttp.CodexEnvValue(outEnv, roleVar) != "background" {
		t.Fatalf("role header env = %q, want background", modelhttp.CodexEnvValue(outEnv, roleVar))
	}
	if modelhttp.CodexEnvValue(outEnv, purposeVar) != "launcher.check" {
		t.Fatalf("purpose header env = %q, want launcher.check", modelhttp.CodexEnvValue(outEnv, purposeVar))
	}
	if _, hasRoutine := bindings[modelhttp.RoutineHeader]; hasRoutine {
		t.Fatalf("X-Persona-Routine unexpectedly set for background purpose: %v", bindings)
	}
}

func TestBuildClaudeSourceSettingsPurposeAndGuestIsolation(t *testing.T) {
	t.Setenv(modelhttp.SourceHostsEnv, "*.example.com")

	own := map[string]any{
		"hooks": map[string]any{"pre": "owner-hook"},
		"env": map[string]any{
			"ANTHROPIC_BASE_URL":       "https://gw.example.com/v1",
			"ANTHROPIC_CUSTOM_HEADERS": "X-Team: blue\nX-Persona-Routine: stale",
		},
	}
	mine := map[string]any{
		"env": map[string]any{
			"ANTHROPIC_BASE_URL": "https://gw.example.com/v1",
		},
	}
	layers := []map[string]string{
		{"ANTHROPIC_BASE_URL": "https://gw.example.com/v1", "ANTHROPIC_CUSTOM_HEADERS": "X-Team: blue"},
	}
	merge := func(a, b map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range a {
			out[k] = v
		}
		for k, v := range b {
			out[k] = v
		}
		return out
	}

	ownerBundle, _ := json.Marshal(map[string]any{"merged": merge(own, mine), "own": own, "mine": mine})
	raw, applied, err := modelswitch.BuildClaudeSourceSettings(ownerBundle, false, layers, nil, 0, modelhttp.Source{Role: "background", Purpose: "launcher.check"})
	if err != nil || !applied {
		t.Fatalf("BuildClaudeSourceSettings(owner) = (applied=%v, err=%v)", applied, err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	envMap := parsed["env"].(map[string]any)
	headers, _ := envMap["ANTHROPIC_CUSTOM_HEADERS"].(string)
	if !strings.Contains(headers, "X-Persona-Purpose: launcher.check") || strings.Contains(headers, "X-Persona-Routine:") {
		t.Fatalf("unexpected ANTHROPIC_CUSTOM_HEADERS: %q", headers)
	}

	// Guest mode never copies owner hooks from own settings.
	guestBundle, _ := json.Marshal(map[string]any{"merged": mine, "own": own, "mine": mine})
	guestRaw, applied, err := modelswitch.BuildClaudeSourceSettings(guestBundle, true, layers, nil, 0, modelhttp.Source{Role: "task_agent", Todo: "todo_guest"})
	if err != nil || !applied {
		t.Fatalf("BuildClaudeSourceSettings(guest) = (applied=%v, err=%v)", applied, err)
	}
	var guestParsed map[string]any
	if err := json.Unmarshal(guestRaw, &guestParsed); err != nil {
		t.Fatal(err)
	}
	if _, leaked := guestParsed["hooks"]; leaked {
		t.Fatalf("guest settings leaked owner hooks: %v", guestParsed)
	}
}
