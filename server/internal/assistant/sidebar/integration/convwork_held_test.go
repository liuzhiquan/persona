package integration_test

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestConversationWorkHonorsHeldDecisionSLAAndBriefingClear(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	slaHours := 24
	store := newDirectionTreeStore(t, assistant.Settings{
		MachineID: "box", MainMachineID: "box", Main: "main", TodosV2CanWaitSLAHours: &slaHours,
	})
	store.todos = []db.TodoRow{
		{ID: "held", Title: "Held decision", Origin: "conv-held", CreatedAt: now, UpdatedAt: now},
		{ID: "expired", Title: "Expired decision", Origin: "conv-expired", CreatedAt: now.Add(-25 * time.Hour), UpdatedAt: now},
	}
	store.supervision = []db.TodoSupervisionRow{
		{TodoID: "held", Supervisor: "main", State: "needs_user"},
		{TodoID: "expired", Supervisor: "main", State: "needs_user"},
	}
	ask := func(at time.Time, forBriefing bool) map[string]any {
		return map[string]any{
			"message_id": "", "machine_id": "box", "session_id": "", "changed": "", "how": "",
			"asked_at": at.Format(time.RFC3339Nano), "conclusion": true, "outcome": "decide",
			"recommend": "Wednesday", "why_owner": "timing", "for_briefing": forBriefing,
		}
	}
	setAcceptance := func(heldBriefing bool) {
		t.Helper()
		if err := store.PutSetting(ctx, "assistant.acceptance", map[string]any{
			"held": ask(now, heldBriefing), "expired": ask(now.Add(-25*time.Hour), true),
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[string]proto.Session {
		t.Helper()
		d := &inventory{Devices: devices.New(devices.Options{}), rows: map[string][]proto.Session{
			"box": {
				{MachineID: "box", SessionID: "conv-held", Assistant: true, Title: "Held origin"},
				{MachineID: "box", SessionID: "conv-expired", Assistant: true, Title: "Expired origin"},
			},
		}}
		h := &hub{changed: make(chan struct{}, 1), devices: []assistantwire.Device{{ID: "box", Home: "/home/me"}}}
		svc := assistant.New(assistant.Options{ID: "assistant", Hub: h, Devices: d, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}, Logf: t.Logf})
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "GET", "/api/v1/todos", nil))
		if rec.Code != 200 {
			t.Fatalf("GET /api/v1/todos: %d %s", rec.Code, rec.Body)
		}
		raw, _ := json.Marshal(map[string]string{"machine_id": "box"})
		svc.FleetEvent(ctx, assistantwire.EventFleetSessionsResync, raw)
		sessions, err := svc.Sessions(ctx, "box")
		if err != nil {
			t.Fatal(err)
		}
		byID := map[string]proto.Session{}
		for _, row := range sessions {
			byID[row.SessionID] = row
		}
		return byID
	}

	// Phase 1: the fresh held decision is excluded; the same decision past its SLA is counted.
	setAcceptance(true)
	byID := read()
	if w := byID["conv-held"].Work; w != nil && w.NeedsYou != 0 {
		t.Fatalf("held origin work = %+v, want no needs_you", w)
	}
	if w := byID["conv-expired"].Work; w == nil || w.NeedsYou != 1 {
		t.Fatalf("SLA-expired origin work = %+v, want needs_you=1", w)
	}
	// Phase 2: clearing ForBriefing restores the held decision's needs_you count on the next read.
	setAcceptance(false)
	byID = read()
	if w := byID["conv-held"].Work; w == nil || w.NeedsYou != 1 {
		t.Fatalf("cleared origin work = %+v, want needs_you=1", w)
	}
}
