package tododir

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

func TestRejectPersonalFields(t *testing.T) {
	raw := func(s string) assistantwire.PlanValue { return assistantwire.PlanValue(s) }
	for _, field := range []string{"due_date", "someday_until", "remind_at"} {
		t.Run(field, func(t *testing.T) {
			p := assistantwire.TodoPlanInput{}
			switch field {
			case "due_date":
				p.DueDate = raw(`null`)
			case "someday_until":
				p.SomedayUntil = raw(`null`)
			case "remind_at":
				p.RemindAt = raw(`null`)
			}
			if err := RejectPersonalFields(p, true); err == nil {
				t.Fatalf("create accepted present %s", field)
			}
			if err := RejectPersonalFields(p, false); err == nil {
				t.Fatalf("patch accepted present %s", field)
			}
		})
	}
}

func TestTodoPlanInputJSONPresenceAndClear(t *testing.T) {
	var rejected assistantwire.TodoPlanInput
	if err := json.Unmarshal([]byte(`{"due_date":null}`), &rejected); err != nil {
		t.Fatal(err)
	}
	if rejected.DueDate == nil {
		t.Fatal("a present null did not preserve field presence")
	}
	if err := RejectPersonalFields(rejected, true); err == nil {
		t.Fatal("present null due_date was accepted on a Core task")
	}

	var clear assistantwire.TodoPlanInput
	if err := json.Unmarshal([]byte(`{"due_at":null}`), &clear); err != nil {
		t.Fatal(err)
	}
	var edit db.TodoEdit
	if err := EditPlanInput(clear, &edit); err != nil {
		t.Fatal(err)
	}
	if !edit.SetDue || edit.DueAt != nil || edit.DueDate != nil {
		t.Fatalf("null due_at edit = %+v, want an explicit clear", edit)
	}
}

func TestRejectPersonalFieldsAllowsTaskScheduleAndItemType(t *testing.T) {
	p := assistantwire.TodoPlanInput{DueAt: assistantwire.PlanValue(`"2026-12-23T10:00:00Z"`)}
	if err := RejectPersonalFields(p, true); err != nil {
		t.Fatalf("due_at is a Core task field: %v", err)
	}
	for _, itemType := range []string{"task", "", " task "} {
		p.ItemType = &itemType
		if err := RejectPersonalFields(p, true); err != nil {
			t.Fatalf("create item_type %q: %v", itemType, err)
		}
	}
	personal := "personal"
	if err := RejectPersonalFields(assistantwire.TodoPlanInput{ItemType: &personal}, true); err == nil {
		t.Fatal("create accepted item_type=personal")
	}
	// PATCH does not use the create-only item_type restriction.
	if err := RejectPersonalFields(assistantwire.TodoPlanInput{ItemType: &personal}, false); err != nil {
		t.Fatalf("patch item_type: %v", err)
	}
}
