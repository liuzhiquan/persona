//go:build !assistant_shard || assistant_conversation

package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// boundedService is a hub with main conversation "main" and background supervisor "back" on machine "server", a model
// profile in use whose tier says what it is for, and a snapshot already read.
func boundedService(t *testing.T) (*Service, *downStore) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.ownModels = true
	f.settings = &Settings{MachineID: "server", Main: "main", BackgroundSupervisor: "back", BackgroundSupervisorMachineID: "server"}
	f.setSessions("server", []proto.Session{{SessionID: "main", Assistant: true}, {SessionID: "back", Assistant: true}, {SessionID: "side", Assistant: true}}...)
	st := &downStore{memStore: &memStore{}}
	s := newServiceOn(t, f, st)
	ctx := context.Background()
	profiles := models.ModelProfiles{Revision: 1, Profiles: []models.ModelProfile{{ID: "performance", Name: "Performance", Tiers: map[string]models.ModelTier{
		"review": {Launcher: "gw", Model: "gw/model-x", Effort: "high", Description: "Code review and design"},
		"dev":    {Launcher: "claude", Description: "Development and debugging"}}}}}
	if err := st.PutSetting(ctx, models.ModelProfilesKey, profiles); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(ctx, models.ModelProfileStateKey, models.ModelProfileState{Active: "performance"}); err != nil {
		t.Fatal(err)
	}
	s.live.mu.Lock()
	s.live.snap, s.live.at = &prompts.Snapshot{Now: time.Now(), Zone: "UTC"}, time.Now()
	s.live.mu.Unlock()
	return s, st
}

// Whether a conversation's snapshot says what each tier is for goes by its tool list: with a lookup in it the line
// names the tiers and the tool, and a list without one (a background supervisor's round, which lists only
// roundToolNames; a conversation whose visibility rules hide the lookups) keeps the purposes it picks a tier by.
func TestTierLookupFollowsTheToolList(t *testing.T) {
	s, st := boundedService(t)
	ctx := context.Background()
	for _, name := range tierLookupTools {
		if !toolListed(s.ToolsFor(ctx, "server", "main"), name) {
			t.Fatalf("the assistant's tool list has no %s: tierLookupTools names a tool that is gone", name)
		}
	}
	if got := s.tierLookup(ctx, "server", "main", false); got != "model_profiles_list" {
		t.Errorf("the main conversation's lookup = %q, want model_profiles_list", got)
	}
	if got := s.tierLookup(ctx, "server", "side", false); got != "model_profiles_list" {
		t.Errorf("a side conversation's lookup = %q, want model_profiles_list", got)
	}
	// A round lists roundToolNames only, no lookup among them: its snapshot keeps the purposes.
	for _, name := range tierLookupTools {
		if toolListed(roundTools(s.ToolsFor(ctx, "server", "back")), name) {
			t.Fatalf("a round now lists %s, so its snapshot goes short by itself: update the round halves of this test and of TestContextTiersByToolList", name)
		}
	}
	if got := s.tierLookup(ctx, "server", "back", true); got != "" {
		t.Errorf("the background supervisor's lookup = %q, and its round lists none", got)
	}
	// With every round kept in context its process has every tool (supervise_round.go), the lookups too.
	on := true
	setSettings(t, s, func(v *Settings) { v.BackgroundSupervisorKeepsContext = &on })
	if got := s.tierLookup(ctx, "server", "back", true); got != "model_profiles_list" {
		t.Errorf("the background supervisor that keeps its context: lookup = %q, want model_profiles_list", got)
	}
	// The owner's visibility rules take tools out of one conversation's list: the answer follows that list.
	hide := func(names ...string) {
		t.Helper()
		policy := assistantwire.ToolVisibilityPolicies{Sessions: []assistantwire.SessionToolVisibility{{
			AgentRef:           wireids.AgentRef{Machine: "server", Session: "side"},
			ToolVisibilityRule: assistantwire.ToolVisibilityRule{Denylist: names}}}}
		if err := st.PutSetting(ctx, toolVisibilityKey, policy); err != nil {
			t.Fatal(err)
		}
		s.toolVisibility.current.Store(nil) // read again
	}
	hide("model_profiles_list")
	if got := s.tierLookup(ctx, "server", "side", false); got != "model_profile_get" {
		t.Errorf("with model_profiles_list hidden: lookup = %q, want model_profile_get", got)
	}
	hide("model_profiles_list", "model_profile_get")
	if got := s.tierLookup(ctx, "server", "side", false); got != "" {
		t.Errorf("with both lookups hidden: lookup = %q, want none", got)
	}
	if got := s.tierLookup(ctx, "server", "main", false); got != "model_profiles_list" {
		t.Errorf("another conversation's rule changed the main conversation's lookup to %q", got)
	}
}

func TestContextOnlyIncludesLiveRolesWhenEnabled(t *testing.T) {
	s, st := boundedService(t)
	ctx := context.Background()
	req := ContextParams{MachineID: "server", SessionID: "main"}
	if text := s.Context(ctx, req).Text; strings.Contains(text, "@supervise") || !strings.Contains(text, "model_profiles_list") {
		t.Fatalf("default context must keep the older profile lookup: %s", text)
	}
	setCollaborationRoles(t, s, true)
	for _, session := range []string{"main", "back"} {
		text := s.Context(ctx, ContextParams{MachineID: "server", SessionID: session}).Text
		for _, want := range []string{"@dev", "@review", "Code review and design", "Development and debugging", "gw/model-x"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s snapshot is missing %q:\n%s", session, want, text)
			}
		}
	}
	if err := st.PutSetting(ctx, models.ModelProfileStateKey, models.ModelProfileState{}); err != nil {
		t.Fatal(err)
	}
	text := s.contextSnapshot(ctx, "", false, func() string {
		t.Error("the snapshot read the tool list for standalone roles")
		return ""
	})
	for _, role := range []string{"@fast", "@daily", "@dev", "@review", "@writing"} {
		if !strings.Contains(text, role) {
			t.Errorf("snapshot without a profile is missing %q:\n%s", role, text)
		}
	}
	setCollaborationRoles(t, s, false)
	if text := s.Context(ctx, req).Text; strings.Contains(text, "@supervise") || strings.Contains(text, "@daily") {
		t.Fatalf("disabled roles leaked into the cached snapshot: %s", text)
	}
}

// What reading a conversation's tool list adds to a message's context request while the profile in use has tiers: one
// iteration reads it for the main conversation and for a round.
func BenchmarkTierLookup(b *testing.B) {
	f := newFakeHub().withMachine()
	f.settings = &Settings{MachineID: "server", Main: "main", BackgroundSupervisor: "back", BackgroundSupervisorMachineID: "server"}
	s := newServiceOn(b, f, &downStore{memStore: &memStore{}})
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if s.tierLookup(ctx, "server", "main", false) == "" || s.tierLookup(ctx, "server", "back", true) != "" {
			b.Fatal("the lookups changed")
		}
	}
}

// A message's context waits on many locks that a database write can hold for seconds (here the schedule's). It still
// answers far inside the computer's own 8 second wait, with the last context.
func TestContextAnswersWhileALockIsHeld(t *testing.T) {
	s, _ := boundedService(t)
	ask := func() (ContextResult, time.Duration) {
		start := time.Now()
		out, ok, err := s.logicalHistory().AnswerNode(t.Context(), "server", assistantwire.MethodContext, []byte(`{"session_id":"main"}`), s.machineTrust)
		if err != nil || !ok {
			t.Fatalf("context: %v %v", ok, err)
		}
		return out.(ContextResult), time.Since(start)
	}
	if first, _ := ask(); first.Text == "" || first.Revision == 0 {
		t.Fatalf("no context to begin with: %+v", first)
	}
	s.schedule().SchedState().Mu.Lock()
	if held, took := ask(); took > 3500*time.Millisecond || held.Text == "" || held.Revision != 0 {
		t.Errorf("behind a held lock: %s, revision %d, %q", took, held.Revision, held.Text)
	}
	s.schedule().SchedState().Mu.Unlock()
	for fresh, _ := ask(); fresh.Revision == 0; fresh, _ = ask() { // the held read ends, and new ones start again
		<-time.After(5 * time.Millisecond)
	}
}
