package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/hub/push/app"
	"github.com/nwverse/persona/server/internal/hub/push/rules"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

func mustGradingConfig(t *testing.T, raw string, extension bool) pushburst.GradingConfig {
	t.Helper()
	cfg, err := pushburst.ParseConfig([]byte(raw))
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	if err := cfg.Validate(extension); err != nil {
		t.Fatalf("validate config: %v", err)
	}
	return cfg
}

// gradingMem implements only the narrow settings port; it models revision ownership, not SQL.
type gradingMem struct {
	mu   sync.Mutex
	vals map[string][]byte
}

func newGradingMem() *gradingMem { return &gradingMem{vals: map[string][]byte{}} }
func newGradingMemWith(key string, raw []byte) *gradingMem {
	return &gradingMem{vals: map[string][]byte{key: raw}}
}
func (s *gradingMem) raw(key string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.vals[key]...)
}
func (s *gradingMem) Settings(_ context.Context, keys []string) (map[string]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]json.RawMessage{}
	for _, k := range keys {
		if raw, ok := s.vals[k]; ok {
			out[k] = append(json.RawMessage(nil), raw...)
		}
	}
	return out, nil
}
func (s *gradingMem) PutPushGradingBase(_ context.Context, baseKey, _, mirrorKey string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var base struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &base); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vals[baseKey] = raw
	if base.Enabled != nil {
		v, _ := json.Marshal(*base.Enabled)
		s.vals[mirrorKey] = v
	}
	return nil
}
func (s *gradingMem) SetPushGradingSwitch(_ context.Context, baseKey, mirrorKey string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if raw, ok := s.vals[baseKey]; ok {
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			return err
		}
		obj["enabled"] = enabled
		updated, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		s.vals[baseKey] = updated
	}
	raw, _ := json.Marshal(enabled)
	s.vals[mirrorKey] = raw
	return nil
}
func (s *gradingMem) PutPushGradingLayer(_ context.Context, _, key, _, manager, source string, value any, out any) (bool, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var current map[string]any
	if existing, ok := s.vals[key]; ok {
		if err := json.Unmarshal(existing, &current); err != nil {
			return false, err
		}
		if current["manager"] != manager || current["source"] != source {
			return false, nil
		}
	}
	revision := 1
	if current != nil {
		revision = int(current["revision"].(float64)) + 1
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		return false, err
	}
	object["revision"] = revision
	raw, err = json.Marshal(object)
	if err != nil {
		return false, err
	}
	s.vals[key] = raw
	if out != nil {
		return true, json.Unmarshal(raw, out)
	}
	return true, nil
}
func (s *gradingMem) DeletePushGradingLayer(_ context.Context, _, key, _, manager, source string, revision int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.vals[key]
	if !ok {
		return false, nil
	}
	var current map[string]any
	if err := json.Unmarshal(raw, &current); err != nil {
		return false, err
	}
	if current["manager"] != manager || current["source"] != source || revision > 0 && int64(current["revision"].(float64)) != revision {
		return false, nil
	}
	delete(s.vals, key)
	return true, nil
}
func (s *gradingMem) ClearPushGradingLayer(_ context.Context, key, manager, source string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.vals[key]
	if !ok {
		return false, nil
	}
	var current map[string]any
	if err := json.Unmarshal(raw, &current); err != nil {
		return false, err
	}
	if manager != "" && current["manager"] != manager {
		return false, nil
	}
	if source != "" && current["source"] != source {
		return false, nil
	}
	delete(s.vals, key)
	return true, nil
}
func (s *gradingMem) PrunePushGradingLayer(_ context.Context, key, manager string, keep []string) (bool, error) {
	if manager == "" {
		return false, errors.New("push grading layer prune requires a manager")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.vals[key]
	if !ok {
		return false, nil
	}
	var current map[string]any
	if err := json.Unmarshal(raw, &current); err != nil {
		return false, err
	}
	if current["manager"] != manager {
		return false, nil
	}
	src, _ := current["source"].(string)
	for _, k := range keep {
		if src == k {
			return false, nil
		}
	}
	delete(s.vals, key)
	return true, nil
}

var _ app.GradingStore = (*gradingMem)(nil)
var _ = time.UTC

func TestPushGradingLayerStoreRoundTripAndOwnership(t *testing.T) {
	ctx := context.Background()
	store := newGradingMem()
	base := mustGradingConfig(t, `{"version":1,"enabled":false,"actions":{"P1":"push"}}`, false)
	if err := app.WriteBase(ctx, store, base); err != nil {
		t.Fatal(err)
	}
	layer := rules.Layer{
		Source: "extension:one", Manager: "manager-a", UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Config: mustGradingConfig(t, `{"version":1,"actions":{"P2":"push"}}`, true),
	}
	stored, err := app.WriteLayer(ctx, store, layer)
	if err != nil || stored.Revision != 1 {
		t.Fatalf("first write: stored=%+v err=%v", stored, err)
	}
	stored, err = app.WriteLayer(ctx, store, layer)
	if err != nil || stored.Revision != 2 {
		t.Fatalf("renewal: stored=%+v err=%v", stored, err)
	}
	other := layer
	other.Source = "extension:two"
	if _, err := app.WriteLayer(ctx, store, other); !errors.Is(err, app.ErrLayerTaken) {
		t.Fatalf("competing write error = %v", err)
	}
	snapshot, err := app.ReadSnapshot(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Base == nil || snapshot.Layer == nil || snapshot.Layer.Revision != 2 {
		t.Fatalf("snapshot did not persist: %+v", snapshot)
	}
	if snapshot.Effective.Enabled || snapshot.Effective.Actions.P1 != "push" || snapshot.Effective.Actions.P2 != "push" {
		t.Fatalf("effective config is wrong: %+v", snapshot.Effective)
	}
	if snapshot.Effective.By["actions.P1"] != "base" || snapshot.Effective.By["actions.P2"] != "extension:one" {
		t.Fatalf("effective sources are wrong: %+v", snapshot.Effective.By)
	}
	deleted, err := app.DeleteLayer(ctx, store, "manager-a", "extension:one", 1)
	if err != nil || deleted {
		t.Fatalf("stale delete: deleted=%v err=%v", deleted, err)
	}
	deleted, err = app.DeleteLayer(ctx, store, "manager-a", "extension:one", 2)
	if err != nil || !deleted {
		t.Fatalf("current delete: deleted=%v err=%v", deleted, err)
	}
	snapshot, err = app.ReadSnapshot(ctx, store)
	if err != nil || snapshot.Layer != nil || snapshot.Effective.Enabled {
		t.Fatalf("layer survived physical deletion: %+v err=%v", snapshot, err)
	}
}

func TestPushGradingLayerStorePreservesLegacySwitch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial bool
	}{{"disabled", false}, {"enabled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			raw, _ := json.Marshal(tc.initial)
			store := newGradingMemWith(app.SwitchSettingKey, raw)
			layer := rules.Layer{
				Source: "extension:one", Manager: "manager-a", UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				Config: mustGradingConfig(t, `{"version":1,"actions":{"P2":"push"}}`, true),
			}
			if _, err := app.WriteLayer(ctx, store, layer); err != nil {
				t.Fatal(err)
			}
			if got := string(store.raw(app.SwitchSettingKey)); got != string(raw) {
				t.Fatalf("claim changed legacy switch: got=%s want=%s", got, raw)
			}
			stored, err := app.WriteLayer(ctx, store, layer)
			if err != nil || stored.Revision != 2 {
				t.Fatalf("renewal: stored=%+v err=%v", stored, err)
			}
			if got := string(store.raw(app.SwitchSettingKey)); got != string(raw) {
				t.Fatalf("renewal changed legacy switch: got=%s want=%s", got, raw)
			}
			deleted, err := app.DeleteLayer(ctx, store, "manager-a", "extension:one", 2)
			if err != nil || !deleted {
				t.Fatalf("delete: deleted=%v err=%v", deleted, err)
			}
			if got := string(store.raw(app.SwitchSettingKey)); got != string(raw) {
				t.Fatalf("delete changed legacy switch: got=%s want=%s", got, raw)
			}
			base := mustGradingConfig(t, `{"version":1,"enabled":null}`, false)
			if err := app.WriteBase(ctx, store, base); err != nil {
				t.Fatal(err)
			}
			if got := string(store.raw(app.SwitchSettingKey)); got != string(raw) {
				t.Fatalf("null base enabled changed legacy switch: got=%s want=%s", got, raw)
			}
		})
	}
}

func TestPushGradingLayerStoreClearAndPrune(t *testing.T) {
	ctx := context.Background()
	rawSwitch, _ := json.Marshal(true)
	store := newGradingMemWith(app.SwitchSettingKey, rawSwitch)
	layer := rules.Layer{
		Source: "extension:one", Manager: "manager-a", UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Config: mustGradingConfig(t, `{"version":1,"actions":{"P1":"hold"}}`, true),
	}
	if _, err := app.WriteLayer(ctx, store, layer); err != nil {
		t.Fatal(err)
	}
	// Wrong manager or wrong source leaves layer untouched.
	if deleted, err := app.ClearLayer(ctx, store, "manager-b", ""); err != nil || deleted {
		t.Fatalf("clear wrong manager: deleted=%v err=%v", deleted, err)
	}
	if deleted, err := app.ClearLayer(ctx, store, "", "extension:two"); err != nil || deleted {
		t.Fatalf("clear wrong source: deleted=%v err=%v", deleted, err)
	}
	if deleted, err := app.PruneLayer(ctx, store, "manager-b", nil); err != nil || deleted {
		t.Fatalf("prune other manager: deleted=%v err=%v", deleted, err)
	}
	if deleted, err := app.PruneLayer(ctx, store, "manager-a", []string{"one"}); err != nil || deleted {
		t.Fatalf("prune active owner: deleted=%v err=%v", deleted, err)
	}
	// Dropping "one" prunes the layer while keeping hub.ln_mode intact.
	if deleted, err := app.PruneLayer(ctx, store, "manager-a", []string{"two"}); err != nil || !deleted {
		t.Fatalf("prune dropped owner: deleted=%v err=%v", deleted, err)
	}
	if snap, err := app.ReadSnapshot(ctx, store); err != nil || snap.Layer != nil {
		t.Fatalf("layer survived prune: %+v err=%v", snap, err)
	}
	if got := string(store.raw(app.SwitchSettingKey)); got != string(rawSwitch) {
		t.Fatalf("prune mutated legacy switch: got=%s want=%s", got, rawSwitch)
	}
	// Re-claim and verify unfiltered clear deletes it without touching hub.ln_mode.
	if _, err := app.WriteLayer(ctx, store, layer); err != nil {
		t.Fatal(err)
	}
	if deleted, err := app.ClearLayer(ctx, store, "", ""); err != nil || !deleted {
		t.Fatalf("clear all: deleted=%v err=%v", deleted, err)
	}
	if got := string(store.raw(app.SwitchSettingKey)); got != string(rawSwitch) {
		t.Fatalf("clear mutated legacy switch: got=%s want=%s", got, rawSwitch)
	}
}
