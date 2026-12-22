package models

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/launch/launchadapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/devices"
)

func TestKeepsTier(t *testing.T) {
	p := &ModelProfile{Tiers: map[string]ModelTier{"core": {Launcher: "claude", Aliases: []string{"strong"}}, "dev": {Launcher: "codex"}}}
	prev := TaskDispatch{Tier: "core", Launcher: "claude"}
	for _, c := range []struct {
		params map[string]any
		want   bool
	}{
		{map[string]any{}, true},
		{map[string]any{"tier": "core"}, true},
		{map[string]any{"tier": "strong"}, true},
		{map[string]any{"tier": "dev"}, false},
		{map[string]any{"launcher": "claude"}, false},
		{map[string]any{"model": "m"}, false},
		{map[string]any{"effort": "high"}, true}, // effort alone lays over the kept candidate field by field
	} {
		if got := KeepsTier(p, c.params, prev); got != c.want {
			t.Errorf("keepsTier(%v) = %v, want %v", c.params, got, c.want)
		}
	}
}

func TestResolveTaskPlacementKeepHonorsKeepsTierAndEmptyPreset(t *testing.T) {
	ctx := t.Context()
	c, _, _ := quotaRoutingService(t, devices.UsageQuotaDocument{})
	putTierProfilesL3(t, c, "economy", map[string]ModelTier{
		"dev": {
			CandidatePolicy: CandidatePolicyOrdered,
			Candidates: []TierCandidate{
				{Launcher: "claude", Model: "m-claude"},
				{Launcher: "codex", Model: "m-codex"},
			},
		},
		"review": {Launcher: "claude", Model: "m-review"},
	}, nil)
	keep := &TierKeep{Prev: TaskDispatch{Tier: "dev", Candidate: 1, Of: 2, Launcher: "codex", Model: "m-codex"}}
	base := func(draft assistantwire.LaunchDraftInput) LaunchResolveReq {
		draft.Machine, draft.Workdir = "server", "/code/app"
		return LaunchResolveReq{
			DraftFn:      launchadapt.DraftFromTaskPlan,
			TaskDispatch: true,
			Draft:        draft,
			Keep:         keep,
			Caller:       assistantwire.LaunchCallerInput{Ceiling: "full", Outbound: "allowed"},
		}
	}

	// Same tier with no explicit launcher/model keeps the secondary candidate.
	wire, pick, err := c.ResolveTaskPlacement(ctx, base(assistantwire.LaunchDraftInput{Preset: "dev"}))
	if err != nil || pick == nil || pick.Reason != DispatchKept || wire.LegacyLauncher != "codex" || wire.EffectiveModel() != "m-codex" {
		t.Fatalf("same-tier keep: wire=%+v pick=%+v err=%v", wire, pick, err)
	}

	// Empty preset inherits the previous tier and keeps the secondary candidate.
	wire, pick, err = c.ResolveTaskPlacement(ctx, base(assistantwire.LaunchDraftInput{}))
	if err != nil || pick == nil || pick.Reason != DispatchKept || wire.Preset != "dev" || wire.LegacyLauncher != "codex" || wire.EffectiveModel() != "m-codex" {
		t.Fatalf("empty-preset keep: wire=%+v pick=%+v err=%v", wire, pick, err)
	}

	// Explicit launcher override bypasses keep.
	wire, pick, err = c.ResolveTaskPlacement(ctx, base(assistantwire.LaunchDraftInput{Preset: "dev", Launcher: "claude", Model: "m-claude"}))
	if err != nil || wire.LegacyLauncher != "claude" || wire.EffectiveModel() != "m-claude" || (pick != nil && pick.Reason == DispatchKept) {
		t.Fatalf("explicit launcher override: wire=%+v pick=%+v err=%v", wire, pick, err)
	}

	// Switching to a different tier bypasses keep.
	wire, pick, err = c.ResolveTaskPlacement(ctx, base(assistantwire.LaunchDraftInput{Preset: "review"}))
	if err != nil || wire.LegacyLauncher != "claude" || wire.EffectiveModel() != "m-review" || (pick != nil && pick.Reason == DispatchKept) {
		t.Fatalf("different tier override: wire=%+v pick=%+v err=%v", wire, pick, err)
	}
}
