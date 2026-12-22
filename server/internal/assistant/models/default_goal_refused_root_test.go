//go:build !assistant_shard || assistant_conversation

package models_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// What the hub already knows refuses a goal: a runtime host (machine or requested) and non-terminal launcher sources.
func TestDefaultGoalRefusedOn(t *testing.T) {
	term, paseo := assistantwire.Device{ID: "box"}, assistantwire.Device{ID: "box", Engine: proto.EnginePaseo}
	if models.DefaultGoalRefusedOn(term, map[string]any{}, models.StartAgent{Agent: "codex", Source: "zshrc"}) ||
		!models.DefaultGoalRefusedOn(term, map[string]any{}, models.StartAgent{Agent: "codex", Source: "codex_app"}) ||
		!models.DefaultGoalRefusedOn(paseo, map[string]any{}, models.StartAgent{Agent: "codex", Source: "zshrc"}) ||
		!models.DefaultGoalRefusedOn(term, map[string]any{"host": proto.EngineCindy}, models.StartAgent{Agent: "codex"}) {
		t.Fatal("defaultGoalRefusedOn mismatch")
	}
}
