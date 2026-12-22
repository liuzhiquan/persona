package integration_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func runningReadOnlyReviewPipeline(t *testing.T, id string, now time.Time) *assistantwire.RolePipeline {
	t.Helper()
	head := strings.Repeat("a", 40)
	return &assistantwire.RolePipeline{
		TodoID:          assistantwire.RolePipelineTodoID(id),
		Title:           "Fix the regression",
		State:           assistantwire.RolePipelineRunning,
		Current:         2,
		MaxReworkRounds: 2,
		CreatedAt:       now,
		UpdatedAt:       now,
		Stages: []assistantwire.RolePipelineStage{
			{ID: "investigate", Kind: assistantwire.RoleStageInvestigate, Role: "@codeinsight", ReadOnly: true,
				Contract: assistantwire.RolePipelineStageContract{Artifact: true}},
			{ID: "implement", Kind: assistantwire.RoleStageImplement, Role: "@dev",
				Contract: assistantwire.RolePipelineStageContract{Commit: true}},
			{ID: "review", Kind: assistantwire.RoleStageReview, Role: "@review", ReadOnly: true,
				Contract: assistantwire.RolePipelineStageContract{Commit: true, Verdict: true}},
		},
		Attempts: []assistantwire.RolePipelineAttempt{
			{StageIndex: 0, Role: "@codeinsight", Kind: assistantwire.RoleReceiptDone, ArtifactRef: "findings.md", Accepted: true, At: now},
			{StageIndex: 1, Role: "@dev", Kind: assistantwire.RoleReceiptDone, Head: head, Accepted: true, At: now},
		},
	}
}

func TestTaskReviewAcceptedAndCancelledCloseRunningReadOnlyStage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict string
		reason  string
	}{
		{"accepted", "accepted", assistantwire.RolePipelineClosedTaskAccepted},
		{"cancelled", "cancelled", assistantwire.RolePipelineClosedTaskCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			hub := &roleTestHub{}
			svc, _, st := newReviewService(t, hub)
			id := createReviewTodo(t, svc, "Close a running read-only pipeline")
			// Establish the task's supervision ledger before seeding the running read-only pipeline, so this exercise
			// reaches the pipeline plan through the normal supervised task_review path.
			if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for the owner"}); res.IsError {
				t.Fatalf("accepted user_check: %s", toolResultText(res))
			}
			st.seedPipeline(t, id, runningReadOnlyReviewPipeline(t, id, now))

			res := reviewTodo(t, svc, id, map[string]any{"verdict": tc.verdict, "note": "the owner stopped the read-only review"})
			if res.IsError {
				t.Fatalf("task_review %s on a running read-only stage failed: %s", tc.verdict, toolResultText(res))
			}
			doc := st.pipelineDocument(t, id)
			if doc.State != assistantwire.RolePipelineCancelled || doc.ClosedReason != tc.reason || doc.ClosedAt.IsZero() {
				t.Fatalf("pipeline after %s = state %q reason %q closed_at %v", tc.verdict, doc.State, doc.ClosedReason, doc.ClosedAt)
			}
			if doc.Current != 2 || len(doc.Attempts) != 2 || len(doc.Reworks) != 0 || doc.Delivery != nil {
				t.Fatalf("pipeline after %s rewrote attempts or staged a rework: current=%d attempts=%d reworks=%d delivery=%+v",
					tc.verdict, doc.Current, len(doc.Attempts), len(doc.Reworks), doc.Delivery)
			}
			projected := listProjectedTodo(t, svc, id)
			if projected.RolePipeline == nil || projected.RolePipeline.EffectiveState != string(assistantwire.RolePipelineEffectiveStateClosed) {
				t.Fatalf("projected pipeline after %s = %+v, want closed", tc.verdict, projected.RolePipeline)
			}
			if len(projected.RolePipeline.Stages) != 3 || projected.RolePipeline.Stages[2].Done {
				t.Fatalf("projected pipeline after %s marked the unaccepted read-only stage done: %+v", tc.verdict, projected.RolePipeline.Stages)
			}
			if sends := hub.sent(); len(sends) != 0 {
				t.Fatalf("task_review %s sent a message: %+v", tc.verdict, sends)
			}
		})
	}
}
