package projection

import (
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/wireids"
)

func namesForTest() Names {
	return NamesShown(func(id string) bool { return id == "todo_shown" }, "Related to-do")
}

func TestNamesKeepIDsAndTitlesTheReaderIsShown(t *testing.T) {
	n := namesForTest()
	shown, other, none, title := "todo_shown", "todo_other", "", "Other title"
	n.Keep(&shown, &none)
	n.Titled(&other, &title)
	if shown != "todo_shown" || none != "" || other != "" || title != "Related to-do" {
		t.Fatalf("shown %q, none %q, other %q, title %q", shown, none, other, title)
	}
	for _, tc := range []struct{ into, reason, wantInto, wantReason string }{
		{"todo_shown", "merged into todo_shown", "todo_shown", "merged into todo_shown"},
		{"todo_other", "merged into todo_other", "", ""},
		{"todo_other", "The owner's own words", "", "The owner's own words"},
		{"", "Done by hand", "", "Done by hand"},
	} {
		into, reason := tc.into, tc.reason
		if n.Merged(&into, &reason); into != tc.wantInto || reason != tc.wantReason {
			t.Errorf("merged into %q (%q) = %q (%q)", tc.into, tc.reason, into, reason)
		}
	}
	passed := []string{}
	if got := n.List(passed); got == nil {
		t.Error("an empty list, which says a gate was passed, became none")
	}
	if got := n.List([]string{"todo_other", "todo_shown"}); !slices.Equal(got, []string{"todo_shown"}) {
		t.Errorf("list = %v", got)
	}
	if got := n.List([]string{"todo_other"}); got != nil {
		t.Errorf("a list of none the reader is shown = %v, want none", got)
	}
	blockers := []assistantwire.TodoActiveBlocker{
		{ID: "b1", Kind: assistantwire.TodoActiveBlockerKindTodoDone, TargetRef: "todo_other", TargetTitle: "Other title", TargetStatus: "open"},
		{ID: "b2", Kind: assistantwire.TodoActiveBlockerKindExternalPr, TargetRef: "https://example.com/pull/1"},
	}
	got := n.Blockers(blockers)
	if len(got) != 2 || got[0].TargetRef != "" || got[0].TargetTitle != "Related to-do" || got[1] != blockers[1] || blockers[0].TargetRef != "todo_other" {
		t.Errorf("blockers = %+v", got)
	}
}

func TestNamesRowSaysAWaitWithoutNamingIt(t *testing.T) {
	n := namesForTest()
	for _, tc := range []struct{ id, title, wantID, wantTitle string }{
		{"todo_shown", "Shown title", "todo_shown", "Shown title"},
		{"todo_other", "Other title", "", "Related to-do"},
	} {
		wait := &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindTodoHandoff, HandoffTodoID: wireids.TodoID(tc.id), WaitingOn: tc.title}
		primary := &assistantwire.TodoPrimaryWait{TodoWait: *wait, TargetKind: assistantwire.TodoWaitTargetKindTodo, TodoID: wait.HandoffTodoID}
		view := &assistantwire.TodoSummary{Line: &assistantwire.TodoLine{Key: string(assistantwire.TodoLineKeyParked), Args: map[string]string{"reason": tc.title, "until": "2026-12-23"}}}
		v, w, p := n.Row(view, wait, primary)
		if string(w.HandoffTodoID) != tc.wantID || w.WaitingOn != tc.wantTitle || string(p.TodoID) != tc.wantID ||
			string(p.HandoffTodoID) != tc.wantID || p.WaitingOn != tc.wantTitle || v.Line.Args["reason"] != tc.wantTitle || v.Line.Args["until"] != "2026-12-23" {
			t.Errorf("%s: wait %+v, primary %+v, line %+v", tc.id, w, p, v.Line)
		}
		if wait.WaitingOn != tc.title || view.Line.Args["reason"] != tc.title {
			t.Errorf("%s: the caller's row changed", tc.id)
		}
	}
	covered := func(id string) map[string]string {
		v, _, _ := n.Row(&assistantwire.TodoSummary{Line: &assistantwire.TodoLine{Key: string(assistantwire.TodoLineKeySuperseded),
			Args: map[string]string{"todo_id": id, "todo_title": "Title"}}}, nil, nil)
		return v.Line.Args
	}
	if got := covered("todo_shown"); got["todo_id"] != "todo_shown" || got["todo_title"] != "Title" {
		t.Errorf("the covering to-do it is shown = %v", got)
	}
	if got := covered("todo_other"); len(got) != 0 {
		t.Errorf("a covering to-do it is not shown = %v, want the line alone", got)
	}
	if v, w, p := n.Row(nil, nil, nil); v != nil || w != nil || p != nil {
		t.Error("a row with nothing to say gained something")
	}
}

func TestNamesRuntimeWaitAndCoveredPlanTask(t *testing.T) {
	n := namesForTest()
	for _, tc := range []struct{ id, title, wantID, wantTitle string }{
		{"todo_shown", "Shown title", "todo_shown", "Shown title"},
		{"todo_other", "Other title", "", "Related to-do"},
	} {
		wait := &assistantwire.TaskWaitState{WaitingOn: assistantwire.WaitDependency,
			Target: assistantwire.TaskWaitTarget{Kind: assistantwire.WaitTargetTodo, Ref: tc.id, Summary: tc.title}}
		if got := n.RuntimeWait(wait).Target; got.Ref != tc.wantID || got.Summary != tc.wantTitle || got.Kind != assistantwire.WaitTargetTodo {
			t.Errorf("%s: the reported wait's target = %+v", tc.id, got)
		}
		if wait.Target.Ref != tc.id || wait.Target.Summary != tc.title {
			t.Errorf("%s: the caller's wait changed", tc.id)
		}
		covered := n.CoveredBy(&assistantwire.PlanTaskCoveredBy{TodoID: wireids.TodoID(tc.id), TodoTitle: tc.title, Auto: true})
		if covered.TodoID.String() != tc.wantID || covered.TodoTitle != tc.wantTitle || !covered.Auto {
			t.Errorf("%s: covered by = %+v", tc.id, covered)
		}
	}
	person := &assistantwire.TaskWaitState{Target: assistantwire.TaskWaitTarget{Ref: "todo_other", Summary: "A person's reply"}}
	if got := n.RuntimeWait(person); got != person {
		t.Errorf("a wait on something else than a to-do = %+v, want it as it was", got)
	}
	if n.RuntimeWait(nil) != nil || n.CoveredBy(nil) != nil {
		t.Error("a row without either gained one")
	}
}
