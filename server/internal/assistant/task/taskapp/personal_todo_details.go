package taskapp

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/modapi"
)

// PersonalTodoDetailsEdit validates the optional section, checklist and material receipts of a personal to-do and
// converts them into the store's detail fields. Empty or oversized values are rejected before anything is written.
func PersonalTodoDetailsEdit(plan modapi.PersonalTodoPlan) (edit db.PersonalTodoFieldsEdit, err error) {
	if plan.Section != nil {
		section := strings.TrimSpace(*plan.Section)
		if utf8.RuneCountInString(section) > 64 || strings.ContainsRune(section, 0) {
			return edit, modapi.ErrPersonalTodoInvalid
		}
		edit.Section = &section
	}
	edit.MaterialReceipts, err = PersonalTodoMaterialsEdit(plan.MaterialReceipts)
	if err != nil {
		return edit, err
	}
	if plan.Checklist == nil {
		return edit, nil
	}
	if len(plan.Checklist) > 50 {
		return edit, modapi.ErrPersonalTodoInvalid
	}
	steps := make([]modapi.PersonalTodoStep, 0, len(plan.Checklist))
	ids := make(map[string]bool, len(plan.Checklist))
	for _, step := range plan.Checklist {
		id, title := strings.TrimSpace(string(step.ID)), strings.TrimSpace(step.Title)
		if id == "" || title == "" || ids[id] || strings.ContainsRune(id, 0) || strings.ContainsRune(title, 0) {
			return edit, modapi.ErrPersonalTodoInvalid
		}
		ids[id] = true
		steps = append(steps, modapi.PersonalTodoStep{ID: modapi.PersonalTodoStepID(id), Title: title, Done: step.Done})
	}
	edit.Checklist, err = json.Marshal(steps)
	return edit, err
}
