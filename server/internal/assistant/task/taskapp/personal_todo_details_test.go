package taskapp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/modapi"
)

func TestPersonalTodoDetailsValidation(t *testing.T) {
	section := strings.Repeat("界", 64)
	checklist := make([]modapi.PersonalTodoStep, 51)
	for i := range checklist {
		checklist[i] = modapi.PersonalTodoStep{ID: modapi.PersonalTodoStepID(fmt.Sprint(i)), Title: "A step"}
	}
	if edit, err := PersonalTodoDetailsEdit(modapi.PersonalTodoPlan{Section: new(" " + section + " "), Checklist: checklist[:50]}); err != nil ||
		edit.Section == nil || *edit.Section != section || len(edit.Checklist) == 0 {
		t.Fatalf("valid rune and checklist limits: %+v, %v", edit, err)
	}
	for _, plan := range []modapi.PersonalTodoPlan{
		{Section: new(section + "界")}, {Checklist: checklist},
		{Checklist: []modapi.PersonalTodoStep{{ID: "  ", Title: "A step"}}},
		{Checklist: []modapi.PersonalTodoStep{{ID: "step", Title: "A step"}, {ID: " step ", Title: "Another step"}}},
	} {
		if _, err := PersonalTodoDetailsEdit(plan); !errors.Is(err, modapi.ErrPersonalTodoInvalid) {
			t.Errorf("invalid details %+v: %v", plan, err)
		}
	}
}
