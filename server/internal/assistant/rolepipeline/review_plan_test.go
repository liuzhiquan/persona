package rolepipeline

import (
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// runningReadOnlyPipeline returns a pipeline whose current stage is a read-only review or verify stage, with the
// earlier producing stages already accepted and no receipt for the current stage.
func runningReadOnlyPipeline(t *testing.T, state assistantwire.RolePipelineState, kind assistantwire.RolePipelineStageKind) *assistantwire.RolePipeline {
	t.Helper()
	now := time.Now().UTC()
	p := testPipeline(t, 2)
	progressToReview(t, p, now)
	p.State = state
	p.Stages[p.Current].Kind = kind
	p.Stages[p.Current].ReadOnly = true
	p.Stages[p.Current].Contract = assistantwire.RolePipelineStageContract{Commit: true, Verdict: true}
	return p
}

func TestPlanTaskReviewAllowsAcceptedAndCancelledOnRunningReadOnlyStage(t *testing.T) {
	now := time.Now().UTC()
	for _, kind := range []assistantwire.RolePipelineStageKind{assistantwire.RoleStageReview, assistantwire.RoleStageVerify} {
		for _, state := range []assistantwire.RolePipelineState{assistantwire.RolePipelineRunning, assistantwire.RolePipelineStateRework} {
			for _, tc := range []struct {
				verdict string
				reason  string
			}{
				{"accepted", assistantwire.RolePipelineClosedTaskAccepted},
				{"cancelled", assistantwire.RolePipelineClosedTaskCancelled},
			} {
				name := string(kind) + "/" + string(state) + "/" + tc.verdict
				t.Run(name, func(t *testing.T) {
					p := runningReadOnlyPipeline(t, state, kind)
					if !ReadOnlyStageActive(p) {
						t.Fatalf("fixture current stage is not read-only: %+v", p.Stages[p.Current])
					}
					plan := PlanTaskReview(p, tc.verdict, "owner verdict", nil, "", now)
					if plan.Refusal != "" {
						t.Fatalf("PlanTaskReview(%s) refused: %q", tc.verdict, plan.Refusal)
					}
					if plan.Next == nil {
						t.Fatalf("PlanTaskReview(%s) produced no next document", tc.verdict)
					}
					if !plan.Sync.Changed || plan.Sync.Rerouted || plan.Sync.Dispatch {
						t.Fatalf("PlanTaskReview(%s) sync = %+v", tc.verdict, plan.Sync)
					}
					if plan.Next.State != assistantwire.RolePipelineCancelled || plan.Next.ClosedReason != tc.reason || plan.Next.ClosedAt.IsZero() {
						t.Fatalf("PlanTaskReview(%s) next = state %q reason %q closed_at %v", tc.verdict, plan.Next.State, plan.Next.ClosedReason, plan.Next.ClosedAt)
					}
					if plan.Next.Revision != p.Revision || plan.Expected != p.Revision {
						t.Fatalf("PlanTaskReview(%s) revision = next %d expected %d, want %d", tc.verdict, plan.Next.Revision, plan.Expected, p.Revision)
					}
					if p.State != state || p.ClosedReason != "" {
						t.Fatalf("PlanTaskReview(%s) mutated the previous document: %+v", tc.verdict, p)
					}
					sum := SummaryOf(plan.Next)
					if sum.EffectiveState != assistantwire.RolePipelineEffectiveStateClosed {
						t.Fatalf("PlanTaskReview(%s) effective_state = %q, want closed", tc.verdict, sum.EffectiveState)
					}
					if sum.Stages[p.Current].Done {
						t.Fatalf("PlanTaskReview(%s) marked the unaccepted read-only stage done", tc.verdict)
					}
					for i := 0; i < p.Current; i++ {
						if !sum.Stages[i].Done {
							t.Fatalf("PlanTaskReview(%s) lost accepted stage %d receipt: %+v", tc.verdict, i, sum.Stages)
						}
					}
				})
			}
		}
	}
}

func TestPlanTaskReviewStillRefusesReworkOnRunningReadOnlyStage(t *testing.T) {
	now := time.Now().UTC()
	// A read-only stage with no earlier writable producing stage cannot receive or reroute a rework.
	for _, state := range []assistantwire.RolePipelineState{assistantwire.RolePipelineRunning, assistantwire.RolePipelineStateRework} {
		t.Run(string(state)+"/no-writable-producer", func(t *testing.T) {
			p, err := Normalize("t2", "Audit", assistantwire.RolePipelineStartRequest{Stages: []assistantwire.RolePipelineStage{
				{Role: "@codeinsight", Kind: assistantwire.RoleStageInvestigate, Prompt: "investigate"},
				{Role: "@review", Kind: assistantwire.RoleStageReview, Prompt: "review"},
			}}, 2, now, rulesTestRoles())
			if err != nil {
				t.Fatal(err)
			}
			p.Current, p.State = 1, state
			plan := PlanTaskReview(p, "rework", "no", nil, "", now)
			if plan.Refusal == "" || plan.Next != nil {
				t.Fatalf("read-only rework plan = refusal %q next %v", plan.Refusal, plan.Next)
			}
			if !strings.Contains(plan.Refusal, "no earlier writable producing stage") {
				t.Fatalf("read-only rework refusal = %q", plan.Refusal)
			}
		})
	}
	// A read-only stage whose rework cannot reroute because the budget is exhausted is still refused.
	t.Run("budget-exhausted", func(t *testing.T) {
		p := runningReadOnlyPipeline(t, assistantwire.RolePipelineRunning, assistantwire.RoleStageReview)
		p.ReworkRounds = p.MaxReworkRounds
		plan := PlanTaskReview(p, "rework", "again", nil, "", now)
		if plan.Refusal == "" || plan.Next != nil {
			t.Fatalf("budget-exhausted read-only rework plan = refusal %q next %v", plan.Refusal, plan.Next)
		}
		if !strings.Contains(plan.Refusal, "round limit") {
			t.Fatalf("budget-exhausted refusal = %q", plan.Refusal)
		}
	})
	// An unfinished handoff keeps rework refused on a running read-only stage.
	t.Run("pending-handoff", func(t *testing.T) {
		p := runningReadOnlyPipeline(t, assistantwire.RolePipelineRunning, assistantwire.RoleStageReview)
		p.Delivery = &assistantwire.RoleStageDelivery{}
		plan := PlanTaskReview(p, "rework", "wait", nil, "", now)
		if plan.Refusal == "" || plan.Next != nil {
			t.Fatalf("pending-handoff read-only rework plan = refusal %q next %v", plan.Refusal, plan.Next)
		}
		if !strings.Contains(plan.Refusal, "unfinished stage handoff") {
			t.Fatalf("pending-handoff refusal = %q", plan.Refusal)
		}
	})
}
