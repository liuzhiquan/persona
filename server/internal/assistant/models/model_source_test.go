package models

import (
	"testing"

	"github.com/nwverse/persona/server/internal/modelhttp"
)

func TestSessionStartModelSourceBackfillAndPrecedence(t *testing.T) {
	// 1. Trusted caller-supplied model_source is never overwritten.
	trusted := modelhttp.Source{Role: "task_agent", Todo: "todo_explicit", Routine: "sched_1"}
	p1 := map[string]any{
		"model_source":     trusted,
		"todo_creation_id": "todo_other",
	}
	SessionStartModelSource(p1, func(string) modelhttp.Source {
		t.Fatal("lookupResume should not be called when model_source is already trusted")
		return modelhttp.Source{}
	})
	if got := p1["model_source"].(modelhttp.Source); got != trusted {
		t.Fatalf("trusted model_source mutated: %+v", got)
	}

	// 2. todo_creation_id backfills task_agent + Todo.
	p2 := map[string]any{"todo_creation_id": "todo_abc"}
	SessionStartModelSource(p2, nil)
	if got := p2["model_source"].(modelhttp.Source); got.Role != "task_agent" || got.Todo != "todo_abc" {
		t.Fatalf("todo_creation_id backfill = %+v", got)
	}

	// 3. creation_id fallback backfills task_agent + Todo when todo_creation_id is empty.
	p3 := map[string]any{"creation_id": "todo_fallback"}
	SessionStartModelSource(p3, nil)
	if got := p3["model_source"].(modelhttp.Source); got.Role != "task_agent" || got.Todo != "todo_fallback" {
		t.Fatalf("creation_id backfill = %+v", got)
	}

	// 4. resume_session_id resolves source via lookupResume callback.
	p4 := map[string]any{"resume_session_id": "sess_resume_1"}
	SessionStartModelSource(p4, func(sid string) modelhttp.Source {
		if sid != "sess_resume_1" {
			t.Fatalf("unexpected resume session id %q", sid)
		}
		return modelhttp.Source{Role: "task_agent", Todo: "todo_resumed", Session: sid}
	})
	if got := p4["model_source"].(modelhttp.Source); got.Role != "task_agent" || got.Todo != "todo_resumed" || got.Session != "sess_resume_1" {
		t.Fatalf("resume backfill = %+v", got)
	}

	// 5. Untrusted wire map or zero modelhttp.Source is deleted so callers cannot forge attribution.
	p5 := map[string]any{"model_source": map[string]any{"role": "main", "todo": "todo_forged"}}
	SessionStartModelSource(p5, nil)
	if _, exists := p5["model_source"]; exists {
		t.Fatalf("untrusted model_source map was not deleted: %#v", p5["model_source"])
	}
	p6 := map[string]any{"model_source": modelhttp.Source{}}
	SessionStartModelSource(p6, nil)
	if _, exists := p6["model_source"]; exists {
		t.Fatalf("empty model_source struct was not deleted: %#v", p6["model_source"])
	}
}

func TestPlanAndStartModelSourceRoles(t *testing.T) {
	if got := PlanModelSource("todo_123", "routine_456"); got != (modelhttp.Source{Role: "task_agent", Todo: "todo_123", Routine: "routine_456"}) {
		t.Fatalf("PlanModelSource = %+v", got)
	}
	if got := StartModelSource(false, "inbox", "", "", nil); got.Role != "background" {
		t.Fatalf("StartModelSource(inbox) = %+v, want background", got)
	}
	if got := StartModelSource(false, "", "", PurposeSupervise, nil); got.Role != "background" {
		t.Fatalf("StartModelSource(supervise) = %+v, want background", got)
	}
}

func TestResumeModelSourceAndClassifyConversationSource(t *testing.T) {
	merged := ResumeModelSource(modelhttp.Source{Role: "main", Session: "s1"}, "todo_linked")
	if merged.Role != "task_agent" || merged.Todo != "todo_linked" || merged.Session != "s1" {
		t.Fatalf("ResumeModelSource = %+v", merged)
	}

	// Existing todo on base source is preserved.
	kept := ResumeModelSource(modelhttp.Source{Role: "task_agent", Todo: "todo_orig", Session: "s1"}, "todo_other")
	if kept.Todo != "todo_orig" {
		t.Fatalf("ResumeModelSource overwrote existing todo: %+v", kept)
	}

	// Routine origin resolves routine + linked todo without touching Purpose.
	routineSrc := ClassifyConversationSource("s2", true, "task", "sched_9", func(ref string) string {
		if ref == "sched_9" {
			return "todo_sched"
		}
		return ""
	}, nil, false)
	if routineSrc.Role != "routine" || routineSrc.Routine != "sched_9" || routineSrc.Todo != "todo_sched" || routineSrc.Purpose != "" {
		t.Fatalf("ClassifyConversationSource(routine) = %+v", routineSrc)
	}
}
