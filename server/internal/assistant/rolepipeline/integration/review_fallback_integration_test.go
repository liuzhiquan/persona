package integration_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestTaskReviewFallbackSyncCapturesReturnedRerouteState(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, _, st := newReviewService(t, hub)
	setReviewSessions(hub)
	id := createReviewTodo(t, svc, "Fallback sync reads a changed pipeline")
	linkReviewAgent(t, svc, id, "server", "s-dev")
	st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, true))
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	revBefore := st.pipelineRevision(id)
	st.mutatePipelineReadFrom(id, 3, func(p *assistantwire.RolePipeline) {
		p.State = assistantwire.RolePipelineCancelled
		p.ClosedReason = assistantwire.RolePipelineClosedTaskAccepted
	})
	res := reviewTodo(t, svc, id, map[string]any{"verdict": "rework", "note": "Please fix the retry path"})
	if !res.IsError || !strings.Contains(toolResultText(res), "collaboration pipeline changed before the rework could be applied") {
		t.Fatalf("fallback sync result was not compared with the plan: %s", toolResultText(res))
	}
	if sends := hub.sent(); len(sends) != 0 {
		t.Fatalf("failed reroute sent the rework: %+v", sends)
	}
	doc := st.pipelineDocument(t, id)
	if doc.State != assistantwire.RolePipelinePendingReview || doc.Delivery != nil || len(doc.Reworks) != 0 || st.pipelineRevision(id) != revBefore {
		t.Fatalf("failed fallback rewrite changed the pipeline: rev %d -> %d, doc %+v", revBefore, st.pipelineRevision(id), doc)
	}
}

func TestTaskReviewSkippedPipelineSyncDoesNotClaimReroute(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, _, st := newReviewService(t, hub)
	setReviewSessions(hub)
	id := createReviewTodo(t, svc, "Capped rework must not claim a reroute")
	linkReviewAgent(t, svc, id, "server", "s-dev")
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	for i := 0; i < 2; i++ {
		if res := reviewTodo(t, svc, id, map[string]any{"verdict": "rework", "rework_kind": "repeated_error", "note": "still broken"}); res.IsError {
			t.Fatalf("rework round %d: %s", i+1, toolResultText(res))
		}
	}
	pipeline := pendingReviewPipeline(t, id, now, true)
	st.seedPipeline(t, id, pipeline)
	before := st.pipelineDocument(t, id)
	res := reviewTodo(t, svc, id, map[string]any{
		"todo_id": id, "verdict": "rework", "rework_kind": "repeated_error", "note": "still broken",
		"prior_decision": "none in fixture", "new_context": "new fixture context", "why_owner": "priority",
		"reason": "the fix still misses the leak", "recommend": "Try once more", "cost_of_waiting": "The task stays open",
		"options": []map[string]string{{"label": "Try once more", "leads_to": "one more round"}, {"label": "Stop here", "leads_to": "close the task"}},
	})
	if res.IsError {
		t.Fatalf("capped rework with decision failed: %s", toolResultText(res))
	}
	if strings.Contains(toolResultText(res), "routed to the collaboration pipeline's writable producing stage") {
		t.Fatalf("skipped pipeline sync still claimed a reroute: %s", toolResultText(res))
	}
	todo := todoDetailJSON(t, svc, id)
	sup, _ := todo["supervision"].(map[string]any)
	if state, _ := sup["state"].(string); state != "needs_user" {
		t.Fatalf("capped rework supervision = %+v", sup)
	}
	after := st.pipelineDocument(t, id)
	if after.Revision != before.Revision || after.State != before.State || after.Current != before.Current || len(after.Reworks) != 0 {
		t.Fatalf("skipped pipeline write changed the document: before=%+v after=%+v", before, after)
	}
}
