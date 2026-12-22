package prompts

import (
	"crypto/sha256"
	"slices"
	"strings"
)

// The supervision digest (RenderSupervise) groups a task's signals and shares their context; its types stay in
// assistant.go.

// superviseTasks keeps the first occurrence's position in the priority-sorted digest.
// A signal without a to-do ID always gets its own entry.
func superviseTasks(entries []SuperviseEntry, dedup bool) [][]SuperviseEntry {
	tasks := make([][]SuperviseEntry, 0, len(entries))
	byID := make(map[string]int)
	for i, e := range entries {
		if dedup && e.ID != "" {
			if at, ok := byID[e.ID]; ok {
				tasks[at] = append(tasks[at], e)
				continue
			}
			byID[e.ID] = len(tasks)
		}
		tasks = append(tasks, entries[i:i+1:i+1])
	}
	for _, task := range tasks {
		if len(task) > 1 {
			shareSuperviseContext(task)
		}
	}
	return tasks
}

// shareSuperviseContext puts the task brief on the first signal and keeps the latest Agent output
// with its source signal. Signal details and distinct evidence remain attached to their signals.
func shareSuperviseContext(task []SuperviseEntry) {
	first := &task[0]
	latest := -1
	seenEvidence := make(map[string]bool)
	for i := range task {
		e := &task[i]
		if len(first.DoneWhen) == 0 {
			first.DoneWhen = e.DoneWhen
		}
		if first.Asked == "" {
			first.Asked, first.AskedAt, first.AskedCut = e.Asked, e.AskedAt, e.AskedCut
		}
		if first.Started == "" {
			first.Started, first.StartedWhy = e.Started, e.StartedWhy
		}
		if len(first.Dropped) == 0 {
			first.Dropped = e.Dropped
		}
		if first.LastReview == nil {
			first.LastReview = e.LastReview
		}
		if first.Decisions == "" {
			first.Decisions = e.Decisions
		}
		if len(first.Files) == 0 {
			first.Files = e.Files
		}
		if e.Last != "" || e.Closeout != nil {
			if latest < 0 || e.LastAt.After(task[latest].LastAt) ||
				e.LastAt.Equal(task[latest].LastAt) && e.LastFromTurn && !task[latest].LastFromTurn {
				latest = i
			}
		}
		e.Evidence = slices.DeleteFunc(slices.Clone(e.Evidence), func(line string) bool {
			seen := seenEvidence[line]
			seenEvidence[line] = true
			return seen
		})
	}
	for i := range task {
		if i != latest {
			task[i].Last, task[i].Closeout = "", nil
		}
	}
}

// SupervisionDecisions records only the exact rendered prefix a live supervisor has received.
// The digest covers the task identity, title, instructions, numbering and decision details.
type SupervisionDecisions struct {
	size   int
	digest [sha256.Size]byte
}

// SupervisionDecisionDelta shortens only the decision rows. The manager puts the task marker
// immediately after the trusted heading and only for a single continuing task with decisions.
// Old, spilled and ambiguous messages pass through unchanged, including all card text.
func SupervisionDecisionDelta(text string, seen SupervisionDecisions) (string, SupervisionDecisions) {
	const (
		marker = "\n<persona-decision-history task=\""
		open   = "\n   <persona-context kind=\"context\" title=\""
		end    = "\n   </persona-context>"
		rows   = "\n   \n   "
	)
	if strings.Count(text, marker) != 1 {
		return text, SupervisionDecisions{}
	}
	header := SupervisionEventHeader(text)
	rest, ok := strings.CutPrefix(text, header+marker)
	if !ok || strings.Count(header, "\n<persona-supervision level=") != 1 {
		return text, SupervisionDecisions{}
	}
	if strings.Count(text, open) != 1 || strings.Count(text, end) != 1 {
		return text, SupervisionDecisions{}
	}
	task, _, ok := strings.Cut(rest, "\" />\n")
	if !ok || task == "" || strings.Contains(task, "\n") {
		return text, SupervisionDecisions{}
	}
	start := strings.Index(text, open)
	stop := strings.Index(text, end)
	if start < len(header)+len(marker) || start >= stop {
		return text, SupervisionDecisions{}
	}
	block := text[start:stop]
	// todo/decisions separates numbered rows with a blank line. Continuations
	// in decision text are indented further and cannot start another row.
	first := strings.Index(block, rows+"1. ")
	if first < 0 {
		return text, SupervisionDecisions{}
	}
	fingerprint := func(prefix string) SupervisionDecisions {
		return SupervisionDecisions{size: len(prefix), digest: sha256.Sum256([]byte(task + "\x00" + prefix))}
	}
	next := fingerprint(block)
	if seen.size <= first || seen.size > len(block) || fingerprint(block[:seen.size]) != seen {
		return text, next
	}
	tail := block[seen.size:]
	if tail != "" && !strings.HasPrefix(tail, rows) {
		return text, next
	}
	return text[:start+first] + render("assistant/supervise_decision_delta", tail) + text[stop:], next
}
