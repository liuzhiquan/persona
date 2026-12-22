package projection

import (
	"maps"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Names is what a row says of other to-dos to one reader: the id and the title of a to-do the reader is shown. The id
// of any other is left out, and its title gives way to other, the words for a to-do that is not named. Keep and Titled
// write through the pointers they are given; the rest leave their argument as it was and answer a copy where it changes.
type Names struct {
	shown func(id string) bool
	other string
}

// NamesShown is the Names of a reader who is shown the to-dos shown says.
func NamesShown(shown func(id string) bool, other string) Names {
	return Names{shown: shown, other: other}
}

// Hides reports whether id is a to-do the reader is not shown.
func (n Names) Hides(id string) bool { return id != "" && !n.shown(id) }

// Keep clears each of ids unless the reader is shown it.
func (n Names) Keep(ids ...*string) {
	for _, id := range ids {
		if n.Hides(*id) {
			*id = ""
		}
	}
}

// Titled is Keep of an id with the title beside it.
func (n Names) Titled(id, title *string) {
	if n.Hides(*id) {
		*id, *title = "", n.other
	}
}

// Merged is Keep of the to-do a row was merged into, with the reasons the merge closed the row for, which repeat the id.
func (n Names) Merged(into *string, reasons ...*string) {
	if !n.Hides(*into) {
		return
	}
	for _, reason := range reasons {
		if strings.Contains(*reason, *into) {
			*reason = ""
		}
	}
	*into = ""
}

// List is the ids the reader is shown: ids itself when that is every one, nil when it is none of them.
func (n Names) List(ids []string) []string {
	if !slices.ContainsFunc(ids, n.Hides) {
		return ids
	}
	var out []string
	for _, id := range ids {
		if !n.Hides(id) {
			out = append(out, id)
		}
	}
	return out
}

// RuntimeWait is the wait an Agent reported.
func (n Names) RuntimeWait(w *assistantwire.TaskWaitState) *assistantwire.TaskWaitState {
	if w == nil || w.Target.Kind != assistantwire.WaitTargetTodo {
		return w
	}
	out := *w
	n.Titled(&out.Target.Ref, &out.Target.Summary)
	return &out
}

// Row is a row's view with its wait and its primary wait. A line that repeats the title a wait gives up gives it up too.
func (n Names) Row(view *assistantwire.TodoSummary, wait *assistantwire.TodoWait, primary *assistantwire.TodoPrimaryWait) (
	*assistantwire.TodoSummary, *assistantwire.TodoWait, *assistantwire.TodoPrimaryWait,
) {
	var gone []string
	unnamed := func(w assistantwire.TodoWait) assistantwire.TodoWait {
		if n.Hides(w.HandoffTodoID.String()) {
			gone = append(gone, w.WaitingOn)
			w.HandoffTodoID, w.WaitingOn = "", n.other
		}
		return w
	}
	if wait != nil {
		wait = new(unnamed(*wait))
	}
	if primary != nil {
		p := *primary
		p.TodoWait = unnamed(p.TodoWait)
		if n.Hides(p.TodoID.String()) {
			p.TodoID = ""
		}
		primary = &p
	}
	if view == nil || view.Line == nil {
		return view, wait, primary
	}
	args := maps.Clone(view.Line.Args)
	if n.Hides(args["todo_id"]) {
		delete(args, "todo_id")
		delete(args, "todo_title")
	}
	for key, value := range args {
		if value != "" && slices.Contains(gone, value) {
			args[key] = n.other
		}
	}
	out := *view
	out.Line = &assistantwire.TodoLine{Key: view.Line.Key, Args: args}
	return &out, wait, primary
}

// Prerequisites are a row's prerequisites, each still counted.
func (n Names) Prerequisites(list []assistantwire.PlanTaskPrerequisite) []assistantwire.PlanTaskPrerequisite {
	out := slices.Clone(list)
	for i := range out {
		if n.Hides(out[i].TodoID.String()) {
			out[i].TodoID, out[i].Title = "", n.other
		}
	}
	return out
}

// Blockers are a row's active blockers, each still counted.
func (n Names) Blockers(list []assistantwire.TodoActiveBlocker) []assistantwire.TodoActiveBlocker {
	out := slices.Clone(list)
	for i := range out {
		if out[i].Kind == assistantwire.TodoActiveBlockerKindTodoDone && n.Hides(out[i].TargetRef) {
			out[i].TargetRef, out[i].TargetTitle, out[i].TargetStatus = "", n.other, ""
		}
	}
	return out
}

// CoveredBy is the to-do a skipped plan task's work went to.
func (n Names) CoveredBy(c *assistantwire.PlanTaskCoveredBy) *assistantwire.PlanTaskCoveredBy {
	if c == nil || !n.Hides(c.TodoID.String()) {
		return c
	}
	return &assistantwire.PlanTaskCoveredBy{TodoTitle: n.other, Auto: c.Auto}
}
