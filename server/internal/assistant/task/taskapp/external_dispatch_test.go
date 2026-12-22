package taskapp

import (
	"testing"
	"time"

	w "github.com/nwverse/persona/server/internal/assistantwire"
)

func TestExternalNewWorkReservesNoTodoForSupervisor(t *testing.T) {
	now := time.Now()
	dir := w.ExternalInboxTarget{Kind: w.ExternalTargetDirection, ID: "direction"}
	for _, route := range []w.ExternalDeliveryRoute{w.ExternalDeliveryAuto, w.ExternalDeliverySupervisorFirst} {
		policy := w.ExternalPolicy{DeliveryRoute: &route, NewItemPolicy: new(w.ExternalNewItemPolicy("auto_todo"))}
		candidate := NewExternalCandidate(dir, "", "", "active", policy, true, false, now)
		sel := NewExternalSelection(w.ExternalRef{}, []ExternalCandidate{candidate}, nil, now, false)
		work := w.ExternalInboxWork{ExternalInboxEvent: w.ExternalInboxEvent{Key: "event"}}
		plan, err := ExternalPlanFromVerdict(work, sel, "new", nil, nil)
		if err != nil || plan.Owner == nil || plan.Owner.Scope != dir || plan.Ask {
			t.Fatalf("plan=%+v err=%v", plan, err)
		}
		review := route == w.ExternalDeliverySupervisorFirst
		if plan.Owner.AutoTodo == review || (plan.Owner.Target == dir) != review {
			t.Fatalf("route=%q owner=%+v", route, plan.Owner)
		}
	}
}

func TestExternalReviewReservationRequiresCurrentScopedMove(t *testing.T) {
	now := time.Now()
	ref := w.ExternalRef{Provider: "push", Container: w.ExternalRefNode{Kind: "source", ID: "push"}}
	policy := w.ExternalPolicy{Mode: new(w.ExternalForwardMode("realtime")), ActionRole: new(w.ExternalActionRole("owner")), DeliveryRoute: new(w.ExternalDeliverySupervisorFirst)}
	routes := ExternalRoutes{config: w.ExternalRoutingConfiguration{
		Lookup:   w.ExternalBindingLookup{Matches: []w.ExternalBindingMatch{{ExternalRef: ref, BindingID: "binding", TargetKind: "direction", TargetID: "review"}}},
		Bindings: []w.ExternalBinding{{ID: "binding", ExternalBindingInput: w.ExternalBindingInput{ExternalRef: ref, TargetKind: "direction", TargetID: "review", Policy: policy}}},
	}}
	for _, tc := range []struct {
		name          string
		watch, shared bool
		cursor, asked string
		want          bool
	}{
		{"current", false, false, "move", "", true},
		{"watch only", true, false, "move", "", false},
		{"shared", false, true, "move", "", false},
		{"stale", false, false, "old", "", false},
		{"answered", false, false, "move", "event", false},
	} {
		event := w.ExternalInboxEvent{Key: "event", Cursor: tc.cursor, Ref: ref, Path: []w.ExternalRef{ref}, WatchOnly: tc.watch, SharedCursor: tc.shared}
		key, at := routes.SupervisorReview([]w.ExternalInboxEvent{event}, "move", tc.asked, now)
		if (key == "event") != tc.want || tc.want && !at.Equal(now) {
			t.Fatalf("%s: key %q at %v", tc.name, key, at)
		}
	}
}
