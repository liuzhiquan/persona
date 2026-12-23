package models_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/models"
)

// The speed field is part of a valid tier only under the three presets; the settings/approval path is covered by the
// root's acceptance test (#11141).
func TestModelTierSpeedValidation11141(t *testing.T) {
	for _, speed := range []string{"", "standard", "fast", "ultrafast"} {
		tiers := map[string]models.ModelTier{"standard": {Launcher: "codex", Model: "gpt-tier", Speed: speed}}
		if err := models.CheckModelTiers(tiers); err != nil {
			t.Errorf("valid speed %q: %v", speed, err)
		}
	}
	tiers := map[string]models.ModelTier{"standard": {Launcher: "codex", Speed: "ludicrous"}}
	if models.CheckModelTiers(tiers) == nil {
		t.Error("an invalid preset speed passed validation")
	}
}
