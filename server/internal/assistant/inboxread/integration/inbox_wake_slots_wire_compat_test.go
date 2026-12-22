package integration_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
)

// inboxWakeSlotsWireLegacyAgent is the public agent shape an old client decodes.
// It deliberately has none of the deferred-wake bookkeeping fields.
type inboxWakeSlotsWireLegacyAgent struct {
	State      string                `json:"state"`
	Task       string                `json:"task"`
	Reason     string                `json:"reason"`
	MachineID  string                `json:"machine_id"`
	SessionID  string                `json:"session_id"`
	Draft      string                `json:"draft"`
	Note       string                `json:"note"`
	Changes    []assistant.DocChange `json:"changes"`
	Error      string                `json:"error"`
	Of         string                `json:"of"`
	TodoID     string                `json:"todo_id"`
	StartedAt  *time.Time            `json:"started_at"`
	DraftedAt  *time.Time            `json:"drafted_at"`
	Attempts   int                   `json:"attempts"`
	RetryAfter *time.Time            `json:"retry_after"`
}

func TestInboxWakeSlotsWireCompatibility(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	tests := []struct {
		name            string
		deferredAt      bool
		wakeSlot        bool
		deferredPending bool
	}{
		{name: "deferred_at", deferredAt: true},
		{name: "wake_slot", wakeSlot: true},
		{name: "pending_deferred", deferredPending: true},
		{name: "all_internal_fields", deferredAt: true, wakeSlot: true, deferredPending: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actualItem := inboxWakeSlotsWirePublicItem(now)
			if tc.deferredAt {
				deferredAt := now.Add(-2 * time.Minute)
				actualItem.Agent.DeferredAt = &deferredAt
			}
			actualItem.Agent.WakeSlot = tc.wakeSlot
			if tc.deferredPending {
				if err := json.Unmarshal([]byte(`{"pending":[{"name":"new_messages","text":"Held until admitted","deferred":true}]}`), actualItem.Agent); err != nil {
					t.Fatal(err)
				}
			}

			// The control is a separate item and a separate service, not another listed copy of the actual fixture.
			actualHub := inboxWakeSlotsWireHub(t, actualItem)
			controlHub := inboxWakeSlotsWireHub(t, inboxWakeSlotsWirePublicItem(now))
			for _, endpoint := range []struct {
				name string
				path string
				list bool
			}{
				{name: "list", path: "/api/v1/inbox?sources=all", list: true},
				{name: "detail", path: "/api/v1/inbox/" + actualItem.ID},
			} {
				t.Run(endpoint.name, func(t *testing.T) {
					actual := inboxWakeSlotsWireResponseItem(t, actualHub, endpoint.path, endpoint.list)
					control := inboxWakeSlotsWireResponseItem(t, controlHub, endpoint.path, endpoint.list)
					inboxWakeSlotsWireAssertInternalFieldsAbsent(t, actual)
					inboxWakeSlotsWireAssertSamePublicJSON(t, actual, control)
					inboxWakeSlotsWireAssertLegacyAgent(t, actual, now)
				})
			}
		})
	}
}

// inboxWakeSlotsWirePublicItem returns only fields that were already public before deferred wake slots.
func inboxWakeSlotsWirePublicItem(now time.Time) *assistant.InboxItem {
	startedAt := now.Add(-30 * time.Minute)
	draftedAt := now.Add(-20 * time.Minute)
	retryAfter := now.Add(5 * time.Minute)
	return &assistant.InboxItem{
		ID:          "wire-compat-item",
		Source:      "lark",
		Kind:        assistant.KindDM,
		Account:     "primary",
		AccountName: "Example account",
		Title:       "Quarterly plan",
		Sender:      "A colleague",
		Preview:     "Please review the plan",
		Count:       3,
		StartedAt:   now.Add(-time.Hour),
		UpdatedAt:   now.Add(-time.Minute),
		Tier:        assistant.TierAction,
		Summary:     "Review requested",
		Reason:      "A reply is needed",
		Last:        "message-7",
		Context:     "Colleague: please review the plan",
		Lark:        &assistant.InboxLark{FeedID: "feed-wire", StartPosition: "7"},
		Agent: &assistant.InboxAgent{
			State:      assistant.AgentDrafted,
			Task:       "Draft a reply",
			Reason:     "The sender asked a question",
			MachineID:  "server",
			SessionID:  "session-wire",
			Draft:      "I will review it today.",
			Note:       "The draft answers the question.",
			Changes:    []assistant.DocChange{{Ref: "row-wire", Field: "status", Value: "approved"}},
			Error:      "The previous attempt needs a retry",
			Of:         "message-7",
			TodoID:     "todo-wire",
			StartedAt:  &startedAt,
			DraftedAt:  &draftedAt,
			Attempts:   1,
			RetryAfter: &retryAfter,
		},
	}
}

func inboxWakeSlotsWireHub(t *testing.T, item *assistant.InboxItem) http.Handler {
	t.Helper()
	service, _, store := newReadService(t)
	seedItem(t, store, item)
	return service
}

func inboxWakeSlotsWireResponseItem(t *testing.T, handler http.Handler, path string, list bool) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set(assistant.RoleHeader, "full")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", path, response.Code, response.Body.String())
	}
	if list {
		var envelope struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode the list response: %v", err)
		}
		if len(envelope.Items) != 1 {
			t.Fatalf("list contains %d items, want the one fixture item: %s", len(envelope.Items), response.Body.String())
		}
		return envelope.Items[0]
	}
	var item map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &item); err != nil {
		t.Fatalf("decode the detail response: %v", err)
	}
	return item
}

func inboxWakeSlotsWireAssertInternalFieldsAbsent(t *testing.T, item map[string]any) {
	t.Helper()
	agent, ok := item["agent"].(map[string]any)
	if !ok {
		t.Fatalf("public agent is missing or has the wrong shape: %#v", item["agent"])
	}
	for _, key := range []string{"deferred_at", "wake_slot", "pending"} {
		if value, exists := agent[key]; exists {
			t.Fatalf("internal agent.%s leaked into the response: %#v", key, value)
		}
	}
	// No pending array means no pending[].deferred member can reach an old client either.
}

func inboxWakeSlotsWireAssertSamePublicJSON(t *testing.T, actual, control map[string]any) {
	t.Helper()
	for key, want := range control {
		got, exists := actual[key]
		if !exists {
			t.Errorf("public field %q is missing: want %#v", key, want)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("public field %q changed: got %#v, want %#v", key, got, want)
		}
	}
	for key, got := range actual {
		if _, exists := control[key]; !exists {
			t.Errorf("unexpected public field %q: %#v", key, got)
		}
	}
}

func inboxWakeSlotsWireAssertLegacyAgent(t *testing.T, item map[string]any, now time.Time) {
	t.Helper()
	raw, err := json.Marshal(item["agent"])
	if err != nil {
		t.Fatalf("encode the response agent for the legacy decode: %v", err)
	}
	var got inboxWakeSlotsWireLegacyAgent
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("old client cannot decode the public agent: %v", err)
	}
	startedAt := now.Add(-30 * time.Minute)
	draftedAt := now.Add(-20 * time.Minute)
	retryAfter := now.Add(5 * time.Minute)
	want := inboxWakeSlotsWireLegacyAgent{
		State:      assistant.AgentDrafted,
		Task:       "Draft a reply",
		Reason:     "The sender asked a question",
		MachineID:  "server",
		SessionID:  "session-wire",
		Draft:      "I will review it today.",
		Note:       "The draft answers the question.",
		Changes:    []assistant.DocChange{{Ref: "row-wire", Field: "status", Value: "approved"}},
		Error:      "The previous attempt needs a retry",
		Of:         "message-7",
		TodoID:     "todo-wire",
		StartedAt:  &startedAt,
		DraftedAt:  &draftedAt,
		Attempts:   1,
		RetryAfter: &retryAfter,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ordinary public agent content changed:\ngot:  %#v\nwant: %#v", got, want)
	}
}

// The compatibility control must independently cover the ordinary public Agent
// fields whose survival it claims to prove. A same-listed() actual/control
// comparison cannot catch both sides losing a field that its legacy shape and
// fixtures omit.
func inboxWakeSlotsListedCompatFixture(t *testing.T, withDeferredAt, withWakeSlot, withDeferredPending bool) *assistant.InboxItem {
	t.Helper()
	at := time.Date(2026, time.November, 14, 10, 30, 0, 123000000, time.UTC)
	retryAfter := at.Add(5 * time.Minute)
	item := &assistant.InboxItem{
		ID:        "listed-compat",
		Source:    "example",
		Kind:      assistant.KindDM,
		Title:     "A public title",
		Preview:   "A public preview",
		Count:     3,
		Tier:      assistant.TierAction,
		Last:      "position-1",
		UpdatedAt: at,
		Agent: &assistant.InboxAgent{
			State:      assistant.AgentRunning,
			Task:       "Review the update",
			Reason:     "A reply is needed",
			MachineID:  "server",
			SessionID:  "session-1",
			Draft:      "A public draft",
			Note:       "A public note",
			Changes:    []assistant.DocChange{{Ref: "row-listed", Field: "status", Value: "done"}},
			Error:      "A public agent error",
			Of:         "position-1",
			Attempts:   2,
			RetryAfter: &retryAfter,
		},
	}
	if withDeferredAt {
		item.Agent.DeferredAt = &at
	}
	item.Agent.WakeSlot = withWakeSlot
	if withDeferredPending {
		if err := json.Unmarshal([]byte(`{"pending":[{"name":"agent_stopped","text":"The agent result","machine":"server","session":"session-1","deferred":true}]}`), item.Agent); err != nil {
			t.Fatal(err)
		}
	}
	return item
}

func TestInboxWakeSlotsLegacyAgentCoverage(t *testing.T) {
	legacy := reflect.TypeOf(inboxWakeSlotsWireLegacyAgent{})
	for _, name := range []string{"Changes", "Error", "RetryAfter"} {
		if _, ok := legacy.FieldByName(name); !ok {
			t.Errorf("the independent legacy Agent omits existing public field %s", name)
		}
	}

	for _, tc := range []struct {
		name string
		item *assistant.InboxItem
	}{
		{name: "listed fixture", item: inboxWakeSlotsListedCompatFixture(t, true, true, true)},
		{name: "wire fixture", item: inboxWakeSlotsWirePublicItem(time.Now().UTC())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.item.Agent.Changes) == 0 {
				t.Error("fixture leaves public Agent.Changes empty, so its survival is not checked")
			}
			if tc.item.Agent.Error == "" {
				t.Error("fixture leaves public Agent.Error empty, so its survival is not checked")
			}
			if tc.item.Agent.RetryAfter == nil {
				t.Error("fixture leaves public Agent.RetryAfter nil, so its survival is not checked")
			}
		})
	}
}

func TestInboxWakeSlotsListedCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name                string
		withDeferredAt      bool
		withWakeSlot        bool
		withDeferredPending bool
	}{
		{name: "deferred_at", withDeferredAt: true},
		{name: "wake_slot", withWakeSlot: true},
		{name: "pending_deferred", withDeferredPending: true},
		{name: "all", withDeferredAt: true, withWakeSlot: true, withDeferredPending: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := inboxWakeSlotsListedCompatFixture(t, tc.withDeferredAt, tc.withWakeSlot, tc.withDeferredPending)
			if tc.withDeferredAt && item.Agent.DeferredAt == nil {
				t.Fatal("the fixture did not set deferred_at")
			}
			if tc.withWakeSlot && !item.Agent.WakeSlot {
				t.Fatal("the fixture did not set wake_slot")
			}
			if tc.withDeferredPending && (len(item.Agent.Pending) != 1 || !item.Agent.Pending[0].Deferred) {
				t.Fatalf("the fixture did not set a deferred pending note: %+v", item.Agent.Pending)
			}
			before, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			wantAgent := *item.Agent
			wantAgent.Pending = nil
			wantAgent.DeferredAt = nil
			wantAgent.WakeSlot = false

			listed := item.Listed()
			afterListed, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(afterListed, before) {
				t.Fatalf("listed mutated the original item:\nbefore %s\n after %s", before, afterListed)
			}
			if listed.Agent == nil {
				t.Fatal("listed dropped the public Agent")
			}
			if listed.Agent.Pending != nil || listed.Agent.DeferredAt != nil || listed.Agent.WakeSlot {
				t.Fatalf("listed exposed deferred bookkeeping: %+v", listed.Agent)
			}
			wantChanges := []assistant.DocChange{{Ref: "row-listed", Field: "status", Value: "done"}}
			if !reflect.DeepEqual(listed.Agent.Changes, wantChanges) {
				t.Fatalf("listed changed public Agent.Changes: want %+v, got %+v", wantChanges, listed.Agent.Changes)
			}
			if got, want := listed.Agent.Error, "A public agent error"; got != want {
				t.Fatalf("listed changed public Agent.Error: want %q, got %q", want, got)
			}
			wantRetryAfter := time.Date(2026, time.November, 14, 10, 35, 0, 123000000, time.UTC)
			if listed.Agent.RetryAfter == nil || !listed.Agent.RetryAfter.Equal(wantRetryAfter) {
				t.Fatalf("listed changed public Agent.RetryAfter: want %v, got %v", wantRetryAfter, listed.Agent.RetryAfter)
			}
			if !reflect.DeepEqual(*listed.Agent, wantAgent) {
				t.Fatalf("listed changed public Agent fields:\nwant %+v\n got %+v", wantAgent, *listed.Agent)
			}
			if listed.ID != item.ID || listed.Title != item.Title || listed.Preview != item.Preview || listed.Count != item.Count || listed.Tier != item.Tier {
				t.Fatalf("listed changed ordinary item fields: %+v", listed)
			}

			encoded, err := json.Marshal(listed)
			if err != nil {
				t.Fatal(err)
			}
			afterEncoding, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(afterEncoding, before) {
				t.Fatalf("encoding the listed item mutated the original:\nbefore %s\n after %s", before, afterEncoding)
			}
			var external struct {
				Agent map[string]json.RawMessage `json:"agent"`
			}
			if err := json.Unmarshal(encoded, &external); err != nil {
				t.Fatal(err)
			}
			if external.Agent == nil {
				t.Fatalf("the encoded item has no Agent: %s", encoded)
			}
			for _, key := range []string{"pending", "deferred_at", "wake_slot"} {
				if _, present := external.Agent[key]; present {
					t.Fatalf("the encoded Agent exposes %s: %s", key, encoded)
				}
			}
		})
	}
}
