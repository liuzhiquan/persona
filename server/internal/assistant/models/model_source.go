package models

import (
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/modelhttp"
)

// PlanModelSource builds the task_agent attribution source for a planned task.
func PlanModelSource(todoID, scheduleID string) modelhttp.Source {
	return modelhttp.Source{Role: "task_agent", Todo: todoID, Routine: scheduleID}.Safe()
}

// EnsurePlanModelSource sets a trusted task_agent model_source on params when missing or untrusted.
func EnsurePlanModelSource(params map[string]any, todoID, scheduleID string) {
	if src, trusted := params["model_source"].(modelhttp.Source); !trusted || src.Role == "" {
		params["model_source"] = PlanModelSource(todoID, scheduleID)
	}
}

// StartModelSource resolves attribution for a new assistant conversation start.
func StartModelSource(main bool, origin, originRef, purpose string, scheduledTodo func(string) string) modelhttp.Source {
	source := modelhttp.Source{Role: "main"}
	switch {
	case main:
	case origin == "task" && originRef != "" && originRef != assistantwire.PurposeOwnerWordsProgress:
		source.Role, source.Routine = "routine", originRef
		if scheduledTodo != nil {
			source.Todo = scheduledTodo(originRef)
		}
	case origin == "inbox" || purpose == PurposeSupervise || origin == "task":
		source.Role = "background"
	}
	return source.Safe()
}

// ResumeModelSource merges an explicit resume to-do id onto a conversation source.
func ResumeModelSource(base modelhttp.Source, todoID string) modelhttp.Source {
	if todoID != "" && base.Todo == "" {
		base.Role, base.Todo = "task_agent", todoID
	}
	return base.Safe()
}

// SessionStartModelSource fills model_source on a session.start parameter map
// when the caller did not already supply a trusted modelhttp.Source.
func SessionStartModelSource(p map[string]any, lookupResume func(sessionID string) modelhttp.Source) {
	if p == nil {
		return
	}
	if src, trusted := p["model_source"].(modelhttp.Source); trusted && src.Role != "" {
		return
	}
	delete(p, "model_source")
	if resumeID, _ := p["resume_session_id"].(string); resumeID != "" {
		if lookupResume != nil {
			if src := lookupResume(resumeID); src.Role != "" {
				p["model_source"] = src
			}
		}
		return
	}
	todoID, _ := p["todo_creation_id"].(string)
	if todoID == "" {
		todoID, _ = p["creation_id"].(string)
	}
	if todoID != "" {
		p["model_source"] = PlanModelSource(todoID, "")
	}
}

// ClassifyConversationSource resolves the fallback attribution source for a non-main,
// non-leader, non-background conversation from manager-recorded origin and todo links.
func ClassifyConversationSource(
	id string,
	originsKnown bool,
	origin, ref string,
	scheduledTodo func(string) string,
	todoInfo func() (todoID, routineID string),
	isNonAssistant bool,
) modelhttp.Source {
	source := modelhttp.Source{Role: "main", Session: id}
	if !originsKnown {
		source.Role = "background"
		return source.Safe()
	}
	switch {
	case origin == "task" && ref != "" && ref != assistantwire.PurposeOwnerWordsProgress:
		source.Role, source.Routine = "routine", ref
		if scheduledTodo != nil {
			source.Todo = scheduledTodo(ref)
		}
	case origin == "inbox" || origin == "task":
		source.Role = "background"
	default:
		todo, routine := "", ""
		if todoInfo != nil {
			todo, routine = todoInfo()
		}
		if todo != "" {
			source.Role, source.Todo, source.Routine = "task_agent", todo, routine
		} else if isNonAssistant {
			source.Role = "task_agent"
		}
	}
	return source.Safe()
}
