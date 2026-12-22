package panebind

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestChannelSpecScopeSerialization(t *testing.T) {
	spec := NewChannelSpec("gw-agy", "r1", map[string]string{
		"GOOGLE_GEMINI_BASE_URL": "http://127.0.0.1:42000/p/0123456789abcdef0123456789abcdef01234567",
		"GEMINI_API_KEY":         "example-key",
	})
	spec.Scope = "0123456789abcdef0123456789abcdef01234567"

	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ChannelSpec
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Scope != spec.Scope || decoded.ID != "gw-agy" || decoded.AuthMode != "gemini-api-key" {
		t.Fatalf("decoded=%+v, want scope %q", decoded, spec.Scope)
	}
}

func TestResolveAgyPaneStartModelAndLaunchSettings(t *testing.T) {
	catalog := []proto.AgentModel{
		{ID: "gemini-pro-orchestrator", Name: "Gemini Pro Orchestrator"},
		{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon High"},
	}
	got, err := ResolveAgyPaneStartModel("gemini-4-neon-high", "", "", catalog, nil)
	if err != nil || got != "gemini-4-neon-high" {
		t.Fatalf("ResolveAgyPaneStartModel = (%q, %v)", got, err)
	}
	settings := AgyLaunchSettingsJSON("gemini", &proto.OrchestratorConfig{Planner: "gemini-4-neon-high"}, catalog)
	if settings == "" {
		t.Fatal("expected non-empty launch settings JSON")
	}
}
