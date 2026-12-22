package inboxrun

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
)

type memKV struct{ m map[string]any }

func (k *memKV) Setting(_ context.Context, key string, out any) (bool, error) {
	v, ok := k.m[key]
	if !ok {
		return false, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, out)
}

func (k *memKV) PutSetting(_ context.Context, key string, v any) error {
	k.m[key] = v
	return nil
}

type fakeRunHost struct {
	kv          KV
	rounds      []assistantwire.InboxRound
	exists      map[string]bool
	beforeApply func()
}

func (h *fakeRunHost) Store() KV { return h.kv }
func (h *fakeRunHost) Logf(string, ...any) {
}
func (h *fakeRunHost) ApplyRound(_ context.Context, r assistantwire.InboxRound) error {
	if h.beforeApply != nil {
		h.beforeApply()
	}
	for _, src := range r.Sources {
		for _, thing := range src.Things {
			h.exists[ConnectorItemID(src.ID, thing.Thread, thing.Last)] = true
		}
	}
	h.rounds = append(h.rounds, r)
	return nil
}
func (h *fakeRunHost) Existing(context.Context, []string) (map[string]bool, error) {
	return h.exists, nil
}

func writeExec(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRunSourceMatchesRuleOnInboxSourceID locks the contract that rules match
// the fixed Inbox source "command" (what items are filed under), not the
// per-registration source id. An E2E on the live hub caught the mismatch.
func TestRunSourceMatchesRuleOnInboxSourceID(t *testing.T) {
	srcPath := writeExec(t, "src.sh", `printf '%s\n' '{"key":"k1","title":"[DONE] t","tags":[{"key":"repo","value":"o/r"}]}'`)
	for _, action := range []string{VerdictDone, VerdictFYI, VerdictEscalate} {
		t.Run(action, func(t *testing.T) {
			scriptPath := writeExec(t, "verdict.sh", `echo '{"action":"`+action+`","note":"checked"}'`)
			host := &fakeRunHost{kv: &memKV{m: map[string]any{}}, exists: map[string]bool{}}
			r := NewRunner(host)
			cfg := Config{Enabled: true,
				Sources: []CommandSource{{ID: "src-cfg-id", Name: "n", Enabled: true, Command: srcPath,
					IntervalSeconds: 60, TimeoutSeconds: 10, Format: FormatJSONL, Tier: TierAction}},
				Scripts: []Script{{ID: "sc1", Enabled: true, Path: scriptPath, TimeoutSeconds: 10}},
				// Rule uses the documented Inbox source constant, not "src-cfg-id".
				Rules: []Rule{{ID: "r1", Source: SourceID, Tag: "repo", Value: "o/r", ScriptID: "sc1"}}}
			wantID := ConnectorItemID(SourceID, ThreadFor("src-cfg-id", "k1"), "k1")
			host.beforeApply = func() {
				log, err := LoadAudit(t.Context(), host.kv)
				if err != nil || len(log.Entries) != 2 || log.Entries[0].ItemID != wantID || log.Entries[0].Verdict != action {
					t.Fatalf("published before the script decided: %+v, %v", log, err)
				}
			}
			r.RunSource(t.Context(), cfg, cfg.Sources[0])
			if len(host.rounds) != 1 {
				t.Fatalf("got %d rounds, want one", len(host.rounds))
			}
			got := host.rounds[0].Sources[0].Things[0]
			if (got.Done == connectorwire.DoneRead) != (action == VerdictDone) ||
				(got.Tier == connectorwire.TierAction) != (action == VerdictEscalate) ||
				action != VerdictEscalate && (got.Tier != connectorwire.TierFYI || got.Why != "checked") {
				t.Fatalf("incorrect first publication for %s: %+v", action, got)
			}
		})
	}
}

// TestApplyRoundDropsStaticTierForExistingMoves guards the re-poll overwrite:
// a later source poll must not re-send the static action tier for a record the
// run-script already moved (e.g. action -> fyi). New moves keep the tier so
// first creation skips the model.
func TestApplyRoundDropsStaticTierForExistingMoves(t *testing.T) {
	host := &fakeRunHost{kv: &memKV{m: map[string]any{}}, exists: map[string]bool{}}
	r := NewRunner(host)
	existing := connectorwire.InboxThing{Thread: "t-exist", Last: "k-exist", Tier: connectorwire.TierAction, Why: "static"}
	fresh := connectorwire.InboxThing{Thread: "t-new", Last: "k-new", Tier: connectorwire.TierAction, Why: "static"}
	host.exists[ConnectorItemID(SourceID, existing.Thread, existing.Last)] = true

	if err := r.applyRound(context.Background(), Config{}, "n", []connectorwire.InboxThing{existing, fresh}); err != nil {
		t.Fatal(err)
	}
	things := host.rounds[0].Sources[0].Things
	if len(things) != 1 || things[0].Last != fresh.Last || things[0].Tier != connectorwire.TierAction || things[0].Why != "static" {
		t.Fatalf("only the new move may publish with its static tier: %+v", things)
	}
}

func TestConcurrentCommandPollsFilterOnlyOneMove(t *testing.T) {
	source := writeExec(t, "two.sh", `printf '%s\n' '{"key":"one","title":"First"}' '{"key":"one","title":"Duplicate"}'`)
	filter := writeExec(t, "filter.sh", `echo '{"action":"done","note":"resolved"}'`)
	host := &fakeRunHost{kv: &memKV{m: map[string]any{}}, exists: map[string]bool{}}
	r := NewRunner(host)
	src := CommandSource{ID: "probe", Name: "Probe", Command: source, TimeoutSeconds: 10, Format: FormatJSONL, Tier: TierAction, Tags: []Tag{{Key: "repo", Value: "org/repo"}}}
	cfg := Config{Scripts: []Script{{ID: "filter", Enabled: true, Path: filter, TimeoutSeconds: 10}}, Rules: []Rule{{ID: "rule", Source: SourceID, Tag: "repo", Value: "org/repo", ScriptID: "filter"}}}
	var polls sync.WaitGroup
	for range 2 {
		polls.Go(func() { r.RunSource(t.Context(), cfg, src) })
	}
	polls.Wait()
	log, err := LoadAudit(t.Context(), host.kv)
	if err != nil || len(log.Entries) != 3 || len(host.rounds) != 1 {
		t.Fatalf("duplicate script runs: %+v rounds=%d err=%v", log, len(host.rounds), err)
	}
	if things := host.rounds[0].Sources[0].Things; len(things) != 1 || things[0].Done != connectorwire.DoneRead {
		t.Fatalf("poll replaced a prior decision: %+v", things)
	}
}

func TestCommandFilterFailsOpenAndLeavesUrgentMovesAlone(t *testing.T) {
	for _, script := range []string{"exit 1", "echo invalid", "echo '{}'"} {
		host := &fakeRunHost{kv: &memKV{m: map[string]any{}}, exists: map[string]bool{}}
		path := writeExec(t, "filter.sh", script)
		cfg := Config{Scripts: []Script{{ID: "filter", Enabled: true, Path: path, TimeoutSeconds: 10}}, Rules: []Rule{{ID: "rule", Source: SourceID, Tag: "repo", Value: "org/repo", ScriptID: "filter"}}}
		src := CommandSource{ID: "probe", Name: "Probe", Tier: TierFYI, Tags: []Tag{{Key: "repo", Value: "org/repo"}}}
		things := ToThings(src, []Record{{Key: "first"}, {Key: "urgent"}}, time.Now())
		things[1].Oncall = &connectorwire.OncallSignal{Severity: connectorwire.OncallSeverityP0}
		if err := NewRunner(host).applyRound(t.Context(), cfg, src.Name, things); err != nil {
			t.Fatal(err)
		}
		log, err := LoadAudit(t.Context(), host.kv)
		if err != nil || len(log.Entries) != 1 || log.Entries[0].OK || log.Entries[0].ItemID != ItemID("probe", "first") || log.Entries[0].Verdict != VerdictEscalate {
			t.Fatalf("audit=%+v err=%v", log, err)
		}
		for _, got := range host.rounds[0].Sources[0].Things {
			if got.Tier != connectorwire.TierAction || got.Done != "" || got.Why == "" {
				t.Fatalf("hidden signal: %+v", got)
			}
		}
	}
}
