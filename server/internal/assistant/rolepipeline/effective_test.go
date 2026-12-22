package rolepipeline

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func progressToReview(t *testing.T, p *assistantwire.RolePipeline, now time.Time) string {
	t.Helper()
	head := strings.Repeat("a", 40)
	if _, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 0, Kind: assistantwire.RoleReceiptDone,
		ArtifactRef: "findings.md", Summary: "found it"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 1, Kind: assistantwire.RoleReceiptDone,
		Head: head, Summary: "fixed it"}, now); err != nil {
		t.Fatal(err)
	}
	if p.Current != 2 || p.State != assistantwire.RolePipelineRunning {
		t.Fatalf("not at running review: current=%d state=%s", p.Current, p.State)
	}
	return head
}

func TestEffectiveStateNeverFabricatesAPass(t *testing.T) {
	now := time.Now()
	p := testPipeline(t, 2)
	if _, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 0, Kind: assistantwire.RoleReceiptBlocked,
		Summary: "the checkout is gone"}, now); err != nil {
		t.Fatal(err)
	}
	if p.State != assistantwire.RolePipelineNeedsUser {
		t.Fatalf("state = %s", p.State)
	}
	if res := SyncTaskReviewDetailed(p, "accepted", "", now); !res.Changed || res.Dispatch || res.Rerouted {
		t.Fatalf("acceptance: %+v", res)
	}
	sum := SummaryOf(p)
	if p.State != assistantwire.RolePipelineCancelled || p.ClosedReason != assistantwire.RolePipelineClosedTaskAccepted || sum.Stages[0].Done {
		t.Fatalf("a blocked stage was marked done or completed: state=%s reason=%s stages=%+v", p.State, p.ClosedReason, sum.Stages)
	}
	if FinalPassed(p) || sum.EffectiveState != assistantwire.RolePipelineEffectiveStateClosed {
		t.Fatalf("unpassed acceptance: passed=%v effective=%s", FinalPassed(p), sum.EffectiveState)
	}
	if raw := testPipeline(t, 2); func() bool { raw.Current = 1; return SummaryOf(raw).Stages[0].Done }() {
		t.Fatal("a stage without an accepted done receipt was projected done")
	}
	// A normal accepted pass still marks the current final stage done.
	p = testPipeline(t, 2)
	head := progressToReview(t, p, now)
	if dec, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: head, Verdict: assistantwire.RoleVerdictPass}, now); err != nil || !dec.WaitReview {
		t.Fatalf("review pass: %+v %v", dec, err)
	}
	if sum := SummaryOf(p); !sum.Stages[2].Done || sum.EffectiveState != assistantwire.RolePipelineEffectiveStatePendingReview {
		t.Fatalf("pending review summary = %+v", sum)
	}
	if res := SyncTaskReviewDetailed(p, "accepted", "", now); !res.Changed || res.Rerouted {
		t.Fatalf("pending acceptance: %+v", res)
	}
	if sum := SummaryOf(p); sum.State != assistantwire.RolePipelineCompleted || !sum.Stages[2].Done ||
		!FinalPassed(p) || sum.EffectiveState != assistantwire.RolePipelineEffectiveStateCompleted {
		t.Fatalf("completed summary = %+v passed=%v", sum, FinalPassed(p))
	}
}

func TestEffectiveStateFusesTasksAndBoundSessions(t *testing.T) {
	p := testPipeline(t, 2)
	base := EffectiveState(p, TaskFacts{}, "")
	if base != assistantwire.RolePipelineEffectiveStateRunning {
		t.Fatalf("running base = %s", base)
	}
	cases := []struct {
		name string
		f    TaskFacts
		want assistantwire.RolePipelineEffectiveState
	}{
		{"done", TaskFacts{Done: true}, assistantwire.RolePipelineEffectiveStateClosed},
		{"cancelled", TaskFacts{Cancelled: true}, assistantwire.RolePipelineEffectiveStateClosed},
		{"taken over", TaskFacts{TakenOver: true}, assistantwire.RolePipelineEffectiveStateClosed},
		{"waiting", TaskFacts{Waiting: true}, assistantwire.RolePipelineEffectiveStateTaskWaiting},
		{"failed start", TaskFacts{StartFailed: true, Done: true}, assistantwire.RolePipelineEffectiveStateFailed},
	}
	for _, tc := range cases {
		if got := EffectiveState(p, tc.f, ""); got != tc.want {
			t.Fatalf("%s: effective = %s, want %s", tc.name, got, tc.want)
		}
	}
	for _, observed := range []assistantwire.RolePipelineEffectiveState{
		assistantwire.RolePipelineEffectiveStateReceiptMissing, assistantwire.RolePipelineEffectiveStateInterrupted,
		assistantwire.RolePipelineEffectiveStateUsageLimit, assistantwire.RolePipelineEffectiveStateFailed,
	} {
		if got := EffectiveState(p, TaskFacts{}, observed); got != observed {
			t.Fatalf("observed %s = %s", observed, got)
		}
	}
	if got := EffectiveState(p, TaskFacts{Waiting: true}, assistantwire.RolePipelineEffectiveStateInterrupted); got != assistantwire.RolePipelineEffectiveStateTaskWaiting {
		t.Fatalf("task wait must override session observation: %s", got)
	}
	// A legacy document that stored completed without a genuine passing receipt projects closed, never green.
	legacy := Clone(p)
	legacy.State = assistantwire.RolePipelineCompleted
	if got := EffectiveState(legacy, TaskFacts{Done: true, Waiting: true}, ""); got != assistantwire.RolePipelineEffectiveStateClosed {
		t.Fatalf("unpassed completed must project closed: %s", got)
	}
	completed := testPipeline(t, 2)
	head := progressToReview(t, completed, time.Now())
	if _, err := Decide(completed, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: head, Verdict: assistantwire.RoleVerdictPass}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if res := SyncTaskReviewDetailed(completed, "accepted", "", time.Now()); !res.Changed {
		t.Fatalf("acceptance: %+v", res)
	}
	if got := EffectiveState(completed, TaskFacts{Done: true, Waiting: true}, ""); got != assistantwire.RolePipelineEffectiveStateCompleted {
		t.Fatalf("genuinely passed completed must stay completed: %s", got)
	}
}

func TestCloseForTaskAndTaskReviewSettleActivePipelines(t *testing.T) {
	now := time.Now()
	p := testPipeline(t, 2)
	head := progressToReview(t, p, now)
	p.PersonalTurn = &assistantwire.RolePersonalTurn{}
	before := Clone(p)
	if res := SyncTaskReviewDetailed(p, TaskReviewParked, "", now); res.Changed || res.Dispatch || res.Rerouted {
		t.Fatalf("parked changed the pipeline = %+v", res)
	}
	if p.State != assistantwire.RolePipelineRunning || p.Current != 2 || p.ClosedReason != "" || len(p.Attempts) != len(before.Attempts) {
		t.Fatalf("parked closed or rewrote the pipeline = %+v", p)
	}
	if got := EffectiveState(p, TaskFacts{Waiting: true}, ""); got != assistantwire.RolePipelineEffectiveStateTaskWaiting {
		t.Fatalf("parked effective = %s", got)
	}
	sum := SummaryOf(p)
	if !sum.Stages[0].Done || !sum.Stages[1].Done || sum.Stages[2].Done {
		t.Fatalf("parked projection lost stage receipts: %+v", sum.Stages)
	}
	// Parking is temporary: while waiting it reads task_waiting, and once the wait ends the preserved stages can
	// either continue to a passing review or receive a rework round.
	if got := EffectiveState(p, TaskFacts{}, ""); got != assistantwire.RolePipelineEffectiveStateRunning {
		t.Fatalf("unparked effective = %s", got)
	}
	if res := SyncTaskReviewDetailed(p, "rework", "rework after unpark", now); !res.Changed || !res.Dispatch || !res.Rerouted ||
		p.State != assistantwire.RolePipelineStateRework || p.Current != 1 || p.ReworkRounds != 1 {
		t.Fatalf("rework after unpark = %+v %+v", res, p)
	}
	// A pipeline that already passed its final review keeps its passed stage records after acceptance closes it.
	passed := testPipeline(t, 2)
	head = progressToReview(t, passed, now)
	if _, err := Decide(passed, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: head, Verdict: assistantwire.RoleVerdictPass}, now); err != nil {
		t.Fatal(err)
	}
	if res := SyncTaskReviewDetailed(passed, TaskReviewClosed, "", now); !res.Changed {
		t.Fatalf("closing passed pipeline = %+v", res)
	}
	if sum := SummaryOf(passed); !sum.Stages[0].Done || !sum.Stages[1].Done || !sum.Stages[2].Done || sum.EffectiveState != assistantwire.RolePipelineEffectiveStateClosed {
		t.Fatalf("closed passed summary = %+v", sum)
	}
	if !FinalPassed(passed) {
		t.Fatal("closing a passed pending_review pipeline lost its final pass")
	}

	for _, verdict := range []string{TaskReviewClosed, TaskReviewTakenOver, "cancelled"} {
		p := testPipeline(t, 2)
		if res := SyncTaskReviewDetailed(p, verdict, "", now); !res.Changed {
			t.Fatalf("%s did not settle", verdict)
		}
		if p.State != assistantwire.RolePipelineCancelled || p.ClosedReason == "" || p.ClosedAt.IsZero() {
			t.Fatalf("%s document = %+v", verdict, p)
		}
		if got := EffectiveState(p, TaskFacts{}, ""); got != assistantwire.RolePipelineEffectiveStateClosed {
			t.Fatalf("%s effective = %s", verdict, got)
		}
	}

	p = testPipeline(t, 2)
	if res := SyncTaskReviewDetailed(p, "accepted", "", now); !res.Changed || p.State != assistantwire.RolePipelineCancelled ||
		p.ClosedReason != assistantwire.RolePipelineClosedTaskAccepted {
		t.Fatalf("active acceptance = %+v %+v", res, p)
	}
	if SummaryOf(p).Stages[0].Done {
		t.Fatal("accepted active stage was marked done without a receipt")
	}
	if EffectiveState(p, TaskFacts{}, "") != assistantwire.RolePipelineEffectiveStateClosed {
		t.Fatalf("accepted active effective = %s", EffectiveState(p, TaskFacts{}, ""))
	}

	completed := testPipeline(t, 2)
	completed.State = assistantwire.RolePipelineCompleted
	for _, verdict := range []string{TaskReviewParked, TaskReviewClosed, TaskReviewTakenOver} {
		if res := SyncTaskReviewDetailed(completed, verdict, "", now); res.Changed || completed.State != assistantwire.RolePipelineCompleted {
			t.Fatalf("%s touched completed pipeline: %+v", verdict, completed)
		}
	}
}

func TestSyncTaskReviewReroutesActiveReviewStageToWritableProducer(t *testing.T) {
	now := time.Now()
	p := testPipeline(t, 2)
	head := progressToReview(t, p, now)
	before := now.Add(-time.Minute)
	p.UpdatedAt = before
	res := SyncTaskReviewDetailed(p, "rework", "NO-GO: the regression test is missing", now)
	if !res.Changed || !res.Dispatch || !res.Rerouted {
		t.Fatalf("active review rework = %+v", res)
	}
	if p.State != assistantwire.RolePipelineStateRework || p.Current != 1 || p.ReworkRounds != 1 {
		t.Fatalf("rerouted state = state=%s current=%d rounds=%d", p.State, p.Current, p.ReworkRounds)
	}
	if !p.UpdatedAt.Equal(now) || len(p.Reworks) != 1 || p.Reworks[0].FromStage != 2 || p.Reworks[0].ToStage != 1 ||
		p.Reworks[0].Head != head || len(p.Reworks[0].Findings) != 1 {
		t.Fatalf("rerouted rework = %+v updated=%v", p.Reworks, p.UpdatedAt)
	}
	sum := SummaryOf(p)
	if !sum.Stages[0].Done || sum.Stages[1].Done || sum.Stages[2].Done {
		t.Fatalf("rerouted summary = %+v", sum.Stages)
	}
	second := strings.Repeat("b", 40)
	if dec, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 1, Kind: assistantwire.RoleReceiptDone, Head: second}, now); err != nil || !dec.Accepted || p.Current != 2 {
		t.Fatalf("writable rework did not advance: %+v %v", dec, err)
	}
	if dec, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: second, Verdict: assistantwire.RoleVerdictPass}, now); err != nil || !dec.WaitReview {
		t.Fatalf("review after reroute did not pass: %+v %v", dec, err)
	}

	// A writable active stage keeps the ordinary task rework path.
	writable := testPipeline(t, 2)
	if _, err := Decide(writable, assistantwire.RolePipelineReceipt{StageIndex: 0, Kind: assistantwire.RoleReceiptDone,
		ArtifactRef: "findings.md", Summary: "found it"}, now); err != nil {
		t.Fatal(err)
	}
	if res := SyncTaskReviewDetailed(writable, "rework", "change it", now); res.Changed || res.Rerouted || writable.Current != 1 {
		t.Fatalf("writable active rework = %+v current=%d", res, writable.Current)
	}

	// A review stage with no earlier writable stage cannot be rerouted; it is left for the caller's refusal path.
	readonlyOnly, err := Normalize("t2", "Audit", assistantwire.RolePipelineStartRequest{Stages: []assistantwire.RolePipelineStage{
		{Role: "@codeinsight", Kind: assistantwire.RoleStageInvestigate, Prompt: "investigate"},
		{Role: "@review", Kind: assistantwire.RoleStageReview, Prompt: "review"},
	}}, 2, now, rulesTestRoles())
	if err != nil {
		t.Fatal(err)
	}
	readonlyOnly.Current, readonlyOnly.State = 1, assistantwire.RolePipelineRunning
	if res := SyncTaskReviewDetailed(readonlyOnly, "rework", "no", now); res.Changed || res.Rerouted || !res.ReadOnlyBlocked {
		t.Fatalf("read-only pipeline reroute = %+v", res)
	}

	// Pending review keeps the existing supervisor path and is not marked as an active-stage reroute.
	pending := testPipeline(t, 2)
	head = progressToReview(t, pending, now)
	if _, err := Decide(pending, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: head, Verdict: assistantwire.RoleVerdictPass}, now); err != nil {
		t.Fatal(err)
	}
	if res := SyncTaskReviewDetailed(pending, "rework", "reopen", now); !res.Changed || !res.Dispatch || !res.Rerouted || pending.Current != 1 {
		t.Fatalf("pending review rework = %+v current=%d", res, pending.Current)
	}

	delivering := testPipeline(t, 2)
	progressToReview(t, delivering, now)
	delivering.Delivery = &assistantwire.RoleStageDelivery{}
	if res := SyncTaskReviewDetailed(delivering, "rework", "wait", now); res.Changed {
		t.Fatalf("pending handoff rerouted: %+v", res)
	}
}

func TestTaskReviewSyncPreservesEvidenceBudgetAndParallelSeats(t *testing.T) {
	now := time.Now()
	p := testPipeline(t, 2)
	head := progressToReview(t, p, now)
	longNote := strings.Repeat("x", 500) + " detailed note"
	checks := []assistantwire.ReviewCheck{
		{Criterion: "tests", Met: false, Evidence: "regression test missing"},
		{Criterion: "docs", Met: true, Evidence: "updated"},
	}
	res := SyncTaskReviewWithChecks(p, "rework", longNote, checks, now)
	if !res.Changed || !res.Rerouted || p.Current != 1 {
		t.Fatalf("evidence reroute = %+v", res)
	}
	rw := p.Reworks[0]
	if rw.Summary != longNote || len(rw.Checks) != 2 || rw.Checks[0].Evidence != "regression test missing" ||
		!slices.Contains(rw.Findings, "tests: regression test missing") || rw.Head != head {
		t.Fatalf("structured rework evidence = %+v", rw)
	}
	// At the rework limit the pure transition refuses and leaves the document unchanged.
	full := testPipeline(t, 1)
	full.ReworkRounds = 1
	full.Current, full.State = 2, assistantwire.RolePipelineRunning
	full.StageHeads = []string{"", head, ""}
	full.Attempts = append(full.Attempts, assistantwire.RolePipelineAttempt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone, Head: head,
		Verdict: assistantwire.RoleVerdictChanges, Accepted: true, Round: 2, At: now})
	budget := SyncTaskReviewWithChecks(full, "rework", "again", checks, now)
	if !budget.BudgetExhausted || budget.Changed || full.State != assistantwire.RolePipelineRunning ||
		full.Current != 2 || full.ReworkRounds != 1 || len(full.Reworks) != 0 || len(full.Attempts) != 1 {
		t.Fatalf("exhausted budget rerouted: %+v doc=%+v", budget, full)
	}

	// Reworking a parallel verification group resets its old round seats to pending, not running/passed.
	par := parallelPipeline(t, 2, "@review", "@qa")
	par.UpdatedAt = now
	SeatStarted(par, 1, "@review", "box", "s1", now)
	SeatStarted(par, 1, "@qa", "box", "s2", now)
	beforeSeats := append([]assistantwire.RolePipelineVerifySeat(nil), par.Stages[1].VerifySeats...)
	if res := SyncTaskReviewWithChecks(par, "rework", "fix it", checks, now); !res.Changed || !res.Rerouted || len(beforeSeats) != 2 {
		t.Fatalf("parallel active reroute = %+v", res)
	}
	for _, seat := range par.Stages[1].VerifySeats {
		if seat.State != assistantwire.RolePipelineSeatStatePending {
			t.Fatalf("prior round seat survived as %s: %+v", seat.State, par.Stages[1].VerifySeats)
		}
	}
	if sum := SummaryOf(par); sum.Stages[1].Done || sum.Stages[1].VerifySeats[0].State == assistantwire.RolePipelineSeatStateRunning {
		t.Fatalf("rerouted parallel summary = %+v", sum.Stages[1])
	}
}

func TestObserveSessionsClassifiesBoundStageOnly(t *testing.T) {
	now := time.Now()
	p := testPipeline(t, 2)
	progressToReview(t, p, now)
	p.StageSessions = []assistantwire.RolePipelineStageSession{{StageIndex: 2, MachineID: "box", SessionID: "review"}}
	other := proto.Session{MachineID: "box", SessionID: "other", State: proto.StateUnread}
	if got := ObserveSessions(p, []proto.Session{other}, now); got != "" {
		t.Fatalf("unbound session observed: %s", got)
	}
	stopped := proto.Session{MachineID: "box", SessionID: "review", State: proto.StateIdle}
	if got := ObserveSessions(p, []proto.Session{stopped}, now); got != assistantwire.RolePipelineEffectiveStateReceiptMissing {
		t.Fatalf("normal stop = %s", got)
	}
	working := stopped
	working.State = proto.StateWorking
	if got := ObserveSessions(p, []proto.Session{working}, now); got != "" {
		t.Fatalf("working session = %s", got)
	}
	needsYou := stopped
	needsYou.State = proto.StateNeedsYou
	if got := ObserveSessions(p, []proto.Session{needsYou}, now); got != "" {
		t.Fatalf("needs_you session = %s", got)
	}
	cut := stopped
	cut.TurnError = "API Error: connection lost"
	if got := ObserveSessions(p, []proto.Session{cut}, now); got != assistantwire.RolePipelineEffectiveStateInterrupted {
		t.Fatalf("cut session = %s", got)
	}
	reset := now.Add(time.Hour)
	limited := stopped
	limited.TurnError, limited.TurnErrorKind, limited.TurnErrorResetsAt = "usage limit reached", proto.TurnErrorUsageLimit, &reset
	if got := ObserveSessions(p, []proto.Session{limited}, now); got != assistantwire.RolePipelineEffectiveStateUsageLimit {
		t.Fatalf("limited session = %s", got)
	}
	unknown := proto.Session{MachineID: "box", SessionID: "review", State: proto.StateUnknown}
	if got := ObserveSessions(p, []proto.Session{unknown}, now); got != "" {
		t.Fatalf("unknown session = %s", got)
	}
	done := Clone(p)
	done.State = assistantwire.RolePipelinePendingReview
	if got := ObserveSessions(done, []proto.Session{stopped}, now); got != "" {
		t.Fatalf("pending review observed: %s", got)
	}
}

func TestEffectiveStateNeedsUserRequiresOpenDecision(t *testing.T) {
	p := testPipeline(t, 2)
	p.State = assistantwire.RolePipelineNeedsUser
	cases := []struct {
		name string
		f    TaskFacts
		want assistantwire.RolePipelineEffectiveState
	}{
		{"open decision", TaskFacts{DecisionOpen: true}, assistantwire.RolePipelineEffectiveStateNeedsUser},
		{"no decision blocked", TaskFacts{}, assistantwire.RolePipelineEffectiveStateBlocked},
		{"parked waiting", TaskFacts{Waiting: true}, assistantwire.RolePipelineEffectiveStateTaskWaiting},
		{"done closed", TaskFacts{Done: true}, assistantwire.RolePipelineEffectiveStateClosed},
		{"cancelled closed", TaskFacts{Cancelled: true}, assistantwire.RolePipelineEffectiveStateClosed},
		{"taken over closed", TaskFacts{TakenOver: true}, assistantwire.RolePipelineEffectiveStateClosed},
		{"start failed", TaskFacts{StartFailed: true, Done: true}, assistantwire.RolePipelineEffectiveStateFailed},
		{"active rework", TaskFacts{SessionActive: true, Reworking: true}, assistantwire.RolePipelineEffectiveStateRework},
		{"active running", TaskFacts{SessionActive: true}, assistantwire.RolePipelineEffectiveStateRunning},
		{"reworking idle blocked", TaskFacts{Reworking: true}, assistantwire.RolePipelineEffectiveStateBlocked},
	}
	for _, tc := range cases {
		if got := EffectiveState(p, tc.f, ""); got != tc.want {
			t.Fatalf("%s: effective = %s, want %s", tc.name, got, tc.want)
		}
	}
	// A live observation without a real open decision never exposes needs_user either.
	p.State = assistantwire.RolePipelineRunning
	if got := EffectiveState(p, TaskFacts{}, assistantwire.RolePipelineEffectiveStateNeedsUser); got != assistantwire.RolePipelineEffectiveStateBlocked {
		t.Fatalf("observed needs_user without decision = %s", got)
	}
	if got := EffectiveState(p, TaskFacts{DecisionOpen: true}, assistantwire.RolePipelineEffectiveStateNeedsUser); got != assistantwire.RolePipelineEffectiveStateNeedsUser {
		t.Fatalf("observed needs_user with decision = %s", got)
	}
}

func TestHasActiveSessionChecksBoundStageOnly(t *testing.T) {
	now := time.Now()
	p := testPipeline(t, 2)
	p.State, p.Current = assistantwire.RolePipelineNeedsUser, 1
	p.StageSessions = []assistantwire.RolePipelineStageSession{{StageIndex: 1, MachineID: "box", SessionID: "writer"}}
	working := []proto.Session{{MachineID: "box", SessionID: "writer", State: proto.StateWorking}}
	if !HasActiveSession(p, working, now) {
		t.Fatal("bound working session was not active")
	}
	other := []proto.Session{{MachineID: "box", SessionID: "other", State: proto.StateWorking}}
	if HasActiveSession(p, other, now) {
		t.Fatal("unbound session counted as active")
	}
	idle := []proto.Session{{MachineID: "box", SessionID: "writer", State: proto.StateIdle}}
	if HasActiveSession(p, idle, now) {
		t.Fatal("idle session counted as active")
	}
}

func TestSummaryOfNeedsUserKeepsCurrentStageMarker(t *testing.T) {
	p := testPipeline(t, 2)
	p.Current = 1
	p.State = assistantwire.RolePipelineNeedsUser
	sum := SummaryOf(p)
	if sum == nil || len(sum.Stages) != 3 {
		t.Fatalf("needs_user summary = %+v", sum)
	}
	for i, stage := range sum.Stages {
		if want := i == p.Current; stage.Current != want {
			t.Fatalf("stage %d Current = %v, want %v", i, stage.Current, want)
		}
	}
}

func TestNormalizeSummarySeatsClearsMarkersOnSettledEffectiveStates(t *testing.T) {
	for _, state := range []assistantwire.RolePipelineEffectiveState{
		assistantwire.RolePipelineEffectiveStateTaskWaiting, assistantwire.RolePipelineEffectiveStateClosed,
		assistantwire.RolePipelineEffectiveStateCancelled, assistantwire.RolePipelineEffectiveStateCompleted,
	} {
		sum := &assistantwire.RolePipelineSummary{EffectiveState: state, Current: 1, Stages: []assistantwire.RolePipelineSummaryStage{
			{ID: "investigate", Current: true, SentBack: true},
			{ID: "review", Current: true, SentBack: true},
		}}
		NormalizeSummarySeats(sum)
		for i, st := range sum.Stages {
			if st.Current || st.SentBack {
				t.Fatalf("%s stage %d kept current/sent_back: %+v", state, i, st)
			}
		}
	}
	kept := &assistantwire.RolePipelineSummary{EffectiveState: assistantwire.RolePipelineEffectiveStateBlocked,
		Stages: []assistantwire.RolePipelineSummaryStage{{ID: "investigate", Current: true, SentBack: true}}}
	NormalizeSummarySeats(kept)
	if !kept.Stages[0].Current || !kept.Stages[0].SentBack {
		t.Fatalf("attention markers were cleared: %+v", kept.Stages[0])
	}
}

func TestOpenDecisionAndReconcileProjectedSummary(t *testing.T) {
	decide := &assistantwire.TodoDecisionAsk{Outcome: "decide"}
	verifyOnly := &assistantwire.TodoDecisionAsk{Outcome: ""}
	tests := []struct {
		name                        string
		done, hidden, needsUser, uc bool
		ask                         *assistantwire.TodoDecisionAsk
		want                        bool
	}{
		{"sup needs_user", false, false, true, false, nil, true},
		{"ask decide", false, false, false, false, decide, true},
		{"done hides decision", true, false, true, false, decide, false},
		{"dismissed or later hides decision", false, true, true, false, decide, false},
		{"user_check verify prompt excluded", false, false, false, true, verifyOnly, false},
		{"user_check decide kept", false, false, false, true, decide, true},
	}
	for _, tc := range tests {
		if got := OpenDecision(tc.done, tc.hidden, tc.needsUser, tc.uc, tc.ask); got != tc.want {
			t.Errorf("%s: OpenDecision = %v, want %v", tc.name, got, tc.want)
		}
	}

	sum := &assistantwire.RolePipelineSummary{
		EffectiveState: assistantwire.RolePipelineEffectiveStateNeedsUser,
		Current:        1,
		Stages:         []assistantwire.RolePipelineSummaryStage{{ID: "review", Current: true, SentBack: true, VerifySeats: []assistantwire.RolePipelineSummarySeat{{Role: "@review", State: assistantwire.RolePipelineSeatStateRunning}}}},
		LastSwap:       &assistantwire.RolePipelineSummarySwap{FromRole: "@dev", ToRole: "@fast"},
	}
	rowCopy := ReconciledSummary(sum, assistantwire.TodoSummary{Section: assistantwire.TodoListSectionWaiting}, nil)
	if sum.EffectiveState != assistantwire.RolePipelineEffectiveStateNeedsUser || !sum.Stages[0].Current || sum.Stages[0].VerifySeats[0].State != assistantwire.RolePipelineSeatStateRunning {
		t.Fatalf("ReconciledSummary mutated source: %+v", sum)
	}
	if rowCopy.EffectiveState != assistantwire.RolePipelineEffectiveStateTaskWaiting || rowCopy.Stages[0].Current || rowCopy.Stages[0].SentBack || rowCopy.Stages[0].VerifySeats[0].State != assistantwire.RolePipelineSeatStatePending {
		t.Fatalf("ReconciledSummary waiting copy = %+v", rowCopy)
	}
	if ReconciledSummary(nil, assistantwire.TodoSummary{}, nil) != nil {
		t.Fatal("ReconciledSummary(nil) != nil")
	}
	ReconcileProjectedSummary(sum, assistantwire.TodoSummary{Section: assistantwire.TodoListSectionWaiting}, nil)
	if sum.EffectiveState != assistantwire.RolePipelineEffectiveStateTaskWaiting || sum.Stages[0].Current || sum.Stages[0].SentBack {
		t.Fatalf("waiting view reconciliation = %+v", sum)
	}
	settled := &assistantwire.RolePipelineSummary{EffectiveState: assistantwire.RolePipelineEffectiveStateClosed}
	ReconcileProjectedSummary(settled, assistantwire.TodoSummary{Section: assistantwire.TodoListSectionWaiting}, nil)
	if settled.EffectiveState != assistantwire.RolePipelineEffectiveStateClosed {
		t.Fatalf("settled summary changed: %+v", settled)
	}
	limited := &assistantwire.RolePipelineSummary{EffectiveState: assistantwire.RolePipelineEffectiveStateUsageLimit}
	ReconcileProjectedSummary(limited, assistantwire.TodoSummary{Section: assistantwire.TodoListSectionWaiting, Reason: assistantwire.TodoReasonUsageLimit}, nil)
	if limited.EffectiveState != assistantwire.RolePipelineEffectiveStateUsageLimit {
		t.Fatalf("usage_limit summary changed: %+v", limited)
	}
}
