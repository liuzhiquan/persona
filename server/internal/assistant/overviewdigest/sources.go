package overviewdigest

import (
	"context"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/schedule"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

// LifecycleReader is the lightweight store surface the root wiring uses for lifecycle signals (B4): only open
// rows' id/state/clock columns, via db.DB.ListOpenTodoLifecycle. The production *db.DB satisfies it; a storeless
// service or a test fake without the query degrades to no lifecycle signals.
type LifecycleReader interface {
	ListOpenTodoLifecycle(context.Context) ([]db.TodoLifecycleColumns, error)
}

// LifecycleSignals is the per-id lifecycle projection the root maps into the digest input DTO and the main to-do
// DTO. Fields stay unexported with accessors so the application package adds no exported-field record to the
// domain ratchet.
type LifecycleSignals struct {
	state          string
	expiresAt      *time.Time
	reviewAt       *time.Time
	lastReviewedAt *time.Time
}

func (s LifecycleSignals) State() string              { return s.state }
func (s LifecycleSignals) ExpiresAt() *time.Time      { return s.expiresAt }
func (s LifecycleSignals) ReviewAt() *time.Time       { return s.reviewAt }
func (s LifecycleSignals) LastReviewedAt() *time.Time { return s.lastReviewedAt }

// LifecycleRows batch-reads open-row lifecycle columns keyed by todo id. A read error yields an empty map so the
// digest still renders its other hard signals.
func LifecycleRows(ctx context.Context, reader LifecycleReader) map[string]LifecycleSignals {
	if reader == nil {
		return map[string]LifecycleSignals{}
	}
	rows, err := reader.ListOpenTodoLifecycle(ctx)
	if err != nil {
		return map[string]LifecycleSignals{}
	}
	out := make(map[string]LifecycleSignals, len(rows))
	for _, row := range rows {
		out[row.ID] = LifecycleSignals{
			state:          row.LifecycleState,
			expiresAt:      row.ExpiresAt,
			reviewAt:       row.ReviewAt,
			lastReviewedAt: row.LastReviewedAt,
		}
	}
	return out
}

// LifecycleSink is the main to-do DTO's lifecycle projection surface (assistantwire.TodoLifecycle). Keeping the
// mapping here lets the assistant root stay a thin field copy without a second lifecycle source.
type LifecycleSink interface {
	SetLifecycleSignals(state string, reviewAt, expiresAt, lastReviewedAt *time.Time)
}

// ApplyLifecycleRows batch-reads LifecycleRows and writes each signal onto the matching sink. A store without the
// reader or a read error yields no writes, exactly like LifecycleRows itself.
func ApplyLifecycleRows(ctx context.Context, reader LifecycleReader, sinks map[string]LifecycleSink) {
	for id, signal := range LifecycleRows(ctx, reader) {
		if sink, ok := sinks[id]; ok {
			sink.SetLifecycleSignals(signal.state, signal.reviewAt, signal.expiresAt, signal.lastReviewedAt)
		}
	}
}

// TimeValue dereferences a persisted optional clock into a value-time DTO field (zero when unset).
func TimeValue(p *time.Time) time.Time {
	if p == nil {
		return time.Time{}
	}
	return *p
}

// KindForID derives the coarse PriorityItem.Kind from the persisted id convention and whether the row carries a
// hydrated ask card. The todo_ask_ prefix is owned by the lifecycle package's same convention; the subpackage
// keeps the mapping so the root wiring stays a thin field copy.
func KindForID(id string, hasAsk bool) assistantwire.OverviewDigestKind {
	switch {
	case strings.HasPrefix(id, "todo_ask_"):
		return assistantwire.OverviewDigestKindAsk
	case strings.HasPrefix(id, "todo_od_"):
		return assistantwire.OverviewDigestKindDecision
	case hasAsk:
		return assistantwire.OverviewDigestKindAsk
	default:
		return assistantwire.OverviewDigestKindTodo
	}
}

// WaitKindForAsk applies the same decision boundary as attention metrics: expired ask_user/outside cards and
// explicit decide/why_owner asks are decisions; every other hydrated acceptance card waits for verification.
func WaitKindForAsk(id string, ask assistantwire.TodoDecisionAsk) assistantwire.OverviewDigestWaitKind {
	if strings.HasPrefix(id, "todo_ask_") || strings.HasPrefix(id, "todo_od_") ||
		strings.TrimSpace(ask.WhyOwner) != "" || strings.EqualFold(strings.TrimSpace(ask.Outcome), "decide") {
		return assistantwire.OverviewDigestWaitDecision
	}
	return assistantwire.OverviewDigestWaitAcceptance
}

// ApplyAskHydration maps the typed backend ask into digest signals without conflating acceptance with a decision.
func ApplyAskHydration(item *assistantwire.OverviewDigestItem, id string, ask assistantwire.TodoDecisionAsk) {
	wait := WaitKindForAsk(id, ask)
	item.WaitingKind = wait
	item.AskWaiting = wait == assistantwire.OverviewDigestWaitDecision
	if wait == assistantwire.OverviewDigestWaitAcceptance {
		item.Kind = assistantwire.OverviewDigestKindAcceptance
	} else {
		item.Kind = KindForID(id, true)
	}
	if !ask.AskedAt.IsZero() {
		item.WaitingSince = ask.AskedAt
	}
	if why := strings.TrimSpace(ask.WhyOwner); why != "" {
		item.PushLevel = PushLevelForWhyOwner(why)
		item.Irreversible, item.Outward = HintsFromWhyOwner(why)
	}
}

// StalledAcceptanceAfter is how long a finished, fully met task may wait for its supervisor's review before the
// Overview lists it as awaiting the owner's acceptance (#38708).
const StalledAcceptanceAfter = 5 * time.Minute

// ApplyStalledAcceptance is the safety net for an interrupted supervisor: the worker reported done with every
// criterion met, but no review (and so no acceptance card) followed within StalledAcceptanceAfter, typically because
// the supervising conversation stopped on a quota or crash. The row is promoted to an acceptance wait so it reaches
// the owner instead of hiding. A row that already carries an owner wait is left alone. It reports whether it promoted.
func ApplyStalledAcceptance(item *assistantwire.OverviewDigestItem, workerDoneAt time.Time, criteria []db.TodoCriterion, now time.Time) bool {
	if item == nil || !item.Open || item.WaitingKind != "" || item.AskWaiting || workerDoneAt.IsZero() || len(criteria) == 0 {
		return false
	}
	for _, c := range criteria {
		if c.State != "met" {
			return false
		}
	}
	if now.Sub(workerDoneAt) < StalledAcceptanceAfter {
		return false
	}
	item.Kind = assistantwire.OverviewDigestKindAcceptance
	item.WaitingKind = assistantwire.OverviewDigestWaitAcceptance
	item.WaitingSince = workerDoneAt
	return true
}

// PushLevelForWhyOwner maps a decision's why_owner class to the deterministic push level the root escalation rule
// assigns (the low-distraction P0 set: irreversible, outward, only-owner-knows; any other non-empty why is P1;
// empty stays no level). Returned lowercase to match the digest PushLevel contract.
func PushLevelForWhyOwner(why string) string {
	switch strings.TrimSpace(why) {
	case "irreversible", "visible_to_others", "only_owner_knows":
		return "p0"
	case "":
		return ""
	default:
		return "p1"
	}
}

// HintsFromWhyOwner derives the persisted irreversible/outward hard hints from the why_owner class.
func HintsFromWhyOwner(why string) (irreversible, outward bool) {
	why = strings.TrimSpace(why)
	return why == "irreversible", why == "visible_to_others"
}

// TasksFrom maps the scheduled routines to the digest's deterministic-backoff rows.
func TasksFrom(tasks []schedule.Task) []assistantwire.OverviewDigestTask {
	var out []assistantwire.OverviewDigestTask
	for _, task := range tasks {
		out = append(out, assistantwire.OverviewDigestTask{
			ID:                  assistantwire.OverviewDigestID(task.ID),
			Title:               task.Title,
			Enabled:             task.Enabled,
			DeterministicFails:  task.DeterministicFails,
			FailureBackoffUntil: task.FailureBackoffUntil,
			NextRun:             task.NextRun,
		})
	}
	return out
}
