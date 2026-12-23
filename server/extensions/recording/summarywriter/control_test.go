package summarywriter_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	sw "github.com/nwverse/persona/server/extensions/recording/summarywriter"
)

func TestArmMinutesMarksPendingWithoutCallingModel(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	seedMeeting(t, st, testRecID, nil)
	model := newFakeModel()
	svc := newTestService(t, st, model, nil)
	if err := svc.ArmMinutes(ctx, testRecID); err != nil {
		t.Fatalf("arm: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(st.partBytes(kbdoc.DomainID(testRecID), kbdoc.DocMeta), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["minutes_state"] != "pending" || meta["minutes_asked"] != true {
		t.Fatalf("meta minutes = %v/%v", meta["minutes_state"], meta["minutes_asked"])
	}
	model.mu.Lock()
	calls := len(model.calls)
	model.mu.Unlock()
	if calls != 0 {
		t.Fatalf("model calls = %d, want 0", calls)
	}
}

func TestSetDayRecapTodosRemembersTasksAndBumpsVersionDoc(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	const id = "00000000-0000-4000-8000-000000000009"
	meta := map[string]any{
		"id": id, "name": "Day", "revision": float64(2), "started_at": "2026-11-11T08:00:00Z",
		"duration": 3600.0, "device": "phone", "complete": true, "kind": "day",
		"day": "2026-11-11", "tz": "Asia/Shanghai", "base": float64(2),
	}
	recap := map[string]any{
		"version": 3, "revision": float64(2), "generated_at": "2026-11-11T20:00:00Z",
		"day": "2026-11-11", "covers": map[string]any{"from": 0.0, "to": 3600.0},
		"summary": "summary", "markdown": "# recap",
		"actions": []map[string]any{{"id": "a1", "who": "Bo", "what": "Fix it", "at": 120.0}},
	}
	rawMeta, _ := json.Marshal(meta)
	rawRecap, _ := json.Marshal(recap)
	if _, err := st.Commit(ctx, kbdoc.Commit{
		DomainID: kbdoc.DomainID(id),
		Docs: []kbdoc.DocPart{
			{Kind: kbdoc.DocMeta, Content: rawMeta},
			{Kind: kbdoc.DocRecap, Content: rawRecap},
		},
	}); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, st, newFakeModel(), nil)
	doc, err := svc.SetDayRecapTodos(ctx, id, 3, []sw.RecapAction{{
		ID: "a1", Who: "Bo", What: "Fix it", At: 120, TodoID: "todo_day_abc",
	}})
	if err != nil {
		t.Fatalf("set todos: %v", err)
	}
	if len(doc.Actions) != 1 || doc.Actions[0].TodoID != "todo_day_abc" {
		t.Fatalf("recap actions = %+v", doc.Actions)
	}
	var metaAfter struct {
		RecapTodos []struct {
			Task string  `json:"task"`
			At   float64 `json:"at"`
			Todo string  `json:"todo"`
		} `json:"recap_todos"`
	}
	if err := json.Unmarshal(st.partBytes(kbdoc.DomainID(id), kbdoc.DocMeta), &metaAfter); err != nil {
		t.Fatal(err)
	}
	if len(metaAfter.RecapTodos) != 1 || metaAfter.RecapTodos[0].Todo != "todo_day_abc" || metaAfter.RecapTodos[0].Task == "" {
		t.Fatalf("recap_todos = %+v", metaAfter.RecapTodos)
	}
	read, err := svc.ReadRecap(ctx, id)
	if err != nil {
		t.Fatalf("read recap: %v", err)
	}
	if read.Version != 3 {
		t.Fatalf("read version = %d, want 3 (before re-render)", read.Version)
	}
}
