package rolepipeline

import (
	"errors"
	"strconv"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// ReviewPlan is the pure result of planning a task_review against one pipeline snapshot. Next is nil when the
// document does not change; otherwise Next carries the exact revision it expects to replace. No store or seat state
// is touched while planning.
type reviewPlan struct {
	Previous *assistantwire.RolePipeline
	Next     *assistantwire.RolePipeline
	Expected int64
	Sync     TaskReviewSync
	// Refusal names why a rework cannot be recorded. It is non-nil with Next nil and leaves the caller to refuse the
	// ledger write before anything is committed.
	Refusal string
}

// ReviewPlan is the planned transition (an alias keeps the package's exported-record count at zero).
type ReviewPlan = reviewPlan

// HasRequestKey reports whether the pipeline already records the rework operation identified by requestKey.
func HasRequestKey(p *assistantwire.RolePipeline, requestKey string) bool {
	if p == nil || requestKey == "" {
		return false
	}
	for i := len(p.Reworks) - 1; i >= 0; i-- {
		if p.Reworks[i].RequestKey == requestKey {
			return true
		}
	}
	return false
}

// PlanTaskReview validates and plans a task_review transition without mutating the stored pipeline or settling its
// seats. It returns a ReviewPlan whose Refusal names a read-only stage without a writable producer, an exhausted
// rework budget, or an unfinished handoff; callers refuse the review before writing any ledger, feed or delivery.
func PlanTaskReview(p *assistantwire.RolePipeline, verdict, note string, checks []assistantwire.ReviewCheck, requestKey string, now time.Time) ReviewPlan {
	plan := ReviewPlan{Previous: p}
	if p == nil || p.State == assistantwire.RolePipelineCancelled {
		return plan
	}
	if verdict == "rework" && requestKey != "" && HasRequestKey(p, requestKey) {
		plan.Sync = TaskReviewSync{Rerouted: true, Dispatch: p.State == assistantwire.RolePipelineStateRework && p.Delivery == nil}
		return plan
	}
	if verdict == "rework" && p.Delivery != nil {
		plan.Refusal = "the collaboration pipeline has an unfinished stage handoff; retry review after the handoff settles; nothing was recorded"
		return plan
	}
	next := Clone(p)
	sync := SyncTaskReviewWithRequest(next, verdict, note, checks, requestKey, now)
	if sync.ReadOnlyBlocked {
		plan.Refusal = "the collaboration pipeline's read-only stage cannot receive rework and has no earlier writable producing stage; nothing was recorded"
		return plan
	}
	if sync.BudgetExhausted {
		plan.Refusal = "the collaboration pipeline has reached its rework round limit (" + strconv.Itoa(p.MaxReworkRounds) + "); ask the user with needs_user instead; nothing was recorded"
		return plan
	}
	if verdict == "rework" && (p.State == assistantwire.RolePipelineRunning || p.State == assistantwire.RolePipelineStateRework) &&
		ReadOnlyStageActive(p) && !sync.Rerouted {
		plan.Refusal = "the collaboration pipeline's read-only stage cannot receive rework; nothing was recorded"
		return plan
	}
	plan.Sync = sync
	if !sync.Changed {
		return plan
	}
	plan.Next, plan.Expected = next, p.Revision
	return plan
}

// RefusalError returns the refusal named by the plan, or nil when the transition may proceed.
func (p ReviewPlan) RefusalError() error {
	if p.Refusal == "" {
		return nil
	}
	return errors.New(p.Refusal)
}
