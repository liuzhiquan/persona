package tododir

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

// DayLayout is how a due day is written in the API's due_date field and by the assistant tools.
const DayLayout = "2006-01-02"

// RejectPersonalFields keeps the Core Task write boundary task-only; the legacy and personal-module routes accept
// the schedule fields. A present null is still an attempted personal-field write.
func RejectPersonalFields(p assistantwire.TodoPlanInput, create bool) error {
	for _, field := range []struct {
		name string
		raw  assistantwire.PlanValue
	}{{"due_date", p.DueDate}, {"someday_until", p.SomedayUntil}, {"remind_at", p.RemindAt}} {
		if field.raw != nil {
			return fmt.Errorf("%s is available only for personal to-dos", field.name)
		}
	}
	if create && p.ItemType != nil {
		switch strings.TrimSpace(*p.ItemType) {
		case "", "task": // "" is the stored legacy default; the create path normalizes an omitted type to task.
		default:
			return errors.New("Core tasks accept only item_type=task")
		}
	}
	return nil
}

// EditPlanInput puts the plan into e; an error says which field could not be read.
func EditPlanInput(p assistantwire.TodoPlanInput, e *db.TodoEdit) error {
	if p.DueAt != nil || p.DueDate != nil {
		at, err := optionalField(p.DueAt, "due_at", func(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) })
		if err != nil {
			return err
		}
		day, err := optionalField(p.DueDate, "due_date", func(s string) (time.Time, error) { return time.Parse(DayLayout, s) })
		if err != nil {
			return err
		}
		if at != nil && day != nil {
			return errors.New("give due_at or due_date, not both")
		}
		e.SetDue, e.DueAt, e.DueDate = true, utcPtr(at), day
	}
	if p.RemindAt != nil {
		at, err := optionalField(p.RemindAt, "remind_at", func(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) })
		if err != nil {
			return err
		}
		e.SetRemind, e.RemindAt = true, utcPtr(at)
	}
	if p.Priority != nil {
		pr, err := Priority(*p.Priority)
		if err != nil {
			return err
		}
		e.Priority = &pr
	}
	if p.Audience != nil {
		aud, err := todoAudience(*p.Audience)
		if err != nil {
			return err
		}
		e.Audience = &aud
	}
	if p.DirectionID != nil {
		dir := strings.TrimSpace(*p.DirectionID)
		e.DirectionID = &dir
	}
	if p.ConversationID != nil {
		conv := strings.TrimSpace(*p.ConversationID)
		e.ConversationID = &conv
	}
	if p.WaitingKind != nil {
		wk, err := WaitingKind(*p.WaitingKind)
		if err != nil {
			return err
		}
		e.WaitingKind = &wk
	}
	if p.WaitingOn != nil {
		won := strings.TrimSpace(*p.WaitingOn)
		e.WaitingOn = &won
	}
	return nil
}

func todoAudience(a string) (string, error) {
	trimmed := strings.TrimSpace(a)
	if err := db.ValidateTodoAudience(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

// optionalField reads a JSON string field with parse: nil for null or "".
func optionalField(raw assistantwire.PlanValue, name string, parse func(string) (time.Time, error)) (*time.Time, error) {
	if raw == nil || string(raw) == "null" {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("%s must be a string or null", name)
	}
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	t, err := parse(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("can't read %s %q", name, s)
	}
	return &t, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
