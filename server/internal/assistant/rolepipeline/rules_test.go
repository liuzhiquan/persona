package rolepipeline

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func rulesTestRoles() []assistantwire.CollaborationRole {
	return []assistantwire.CollaborationRole{
		FromTier("codeinsight", assistantwire.ModelTier{Launcher: "claude", DisplayName: "Code Insight"}),
		FromTier("dev", assistantwire.ModelTier{Launcher: "isoline-claude", DisplayName: "Developer"}),
		FromTier("review", assistantwire.ModelTier{Launcher: "claude", DisplayName: "Reviewer"}),
	}
}

func testPipeline(t *testing.T, maxRework int) *assistantwire.RolePipeline {
	t.Helper()
	now := time.Now()
	p, err := Normalize("t1", "Fix the bug", assistantwire.RolePipelineStartRequest{
		MaxReworkRounds: &maxRework,
		Stages: []assistantwire.RolePipelineStage{
			{Role: "@codeinsight", Kind: assistantwire.RoleStageInvestigate, Prompt: "find the failing path"},
			{Role: "@dev", Kind: assistantwire.RoleStageImplement, Prompt: "fix it"},
			{Role: "@review", Kind: assistantwire.RoleStageReview, Prompt: "check the commit"},
		},
	}, maxRework, now, rulesTestRoles())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDecideProgressionReworkAndReviewContract(t *testing.T) {
	p := testPipeline(t, 2)
	now := time.Now()
	// Investigate: an artifact is required.
	if _, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 0, Kind: assistantwire.RoleReceiptDone}, now); err == nil {
		t.Fatal("an investigation without an artifact was accepted")
	}
	if p.Current != 0 || len(p.Attempts) != 1 {
		t.Fatalf("a refused receipt moved the pipeline: current=%d attempts=%d", p.Current, len(p.Attempts))
	}
	dec, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 0, Kind: assistantwire.RoleReceiptDone,
		ArtifactRef: "artifacts/findings.md", Summary: "the retry loop never resets"}, now)
	if err != nil || !dec.Accepted || p.Current != 1 || dec.NextStage != 1 {
		t.Fatalf("investigate receipt: %+v %v current=%d", dec, err, p.Current)
	}
	// Implement: a full commit is required.
	if _, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 1, Kind: assistantwire.RoleReceiptDone,
		Head: "abc123"}, now); err == nil {
		t.Fatal("a short head was accepted")
	}
	head := strings.Repeat("a", 40)
	dec, err = Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 1, Kind: assistantwire.RoleReceiptDone,
		Head: head, Summary: "reset the retry counter"}, now)
	if err != nil || !dec.Accepted || p.Current != 2 || p.StageHeads[1] != head {
		t.Fatalf("implement receipt: %+v %v current=%d heads=%v", dec, err, p.Current, p.StageHeads)
	}
	// Review must name the exact commit.
	if _, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: strings.Repeat("b", 40), Verdict: assistantwire.RoleVerdictPass}, now); err == nil {
		t.Fatal("a review of another commit was accepted")
	}
	dec, err = Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: head, Verdict: assistantwire.RoleVerdictChanges, Findings: []string{"the error path still leaks"}}, now)
	if err != nil || !dec.Accepted || !dec.Rework || p.Current != 1 || p.ReworkRounds != 1 {
		t.Fatalf("rework: %+v %v current=%d rounds=%d", dec, err, p.Current, p.ReworkRounds)
	}
	if blocked, _ := BlocksReview(p); !blocked || FinalPassed(p) {
		t.Fatal("a change request passed final review")
	}
	if summary := SummaryOf(p); summary.Stages[1].Done || summary.Stages[2].Done || !summary.Stages[0].Done {
		t.Fatalf("wrong rework projection: %+v", summary)
	}
	// An acceptance of an active stage must settle it honestly rather than fabricate the stage's pass.
	closed := Clone(p)
	if !CloseForTask(closed, assistantwire.RolePipelineClosedTaskAccepted, now) {
		t.Fatal("closing an active rework pipeline did not settle it")
	}
	if SummaryOf(closed).Stages[1].Done || EffectiveState(closed, TaskFacts{}, "") != assistantwire.RolePipelineEffectiveStateClosed {
		t.Fatalf("closed active rework = %+v", SummaryOf(closed))
	}
	// The rework carries the review's findings and evidence back to the implementing stage.
	if len(p.Reworks) != 1 || p.Reworks[0].ToStage != 1 || p.Reworks[0].Findings[0] != "the error path still leaks" || p.Reworks[0].Head != head {
		t.Fatalf("rework record = %+v", p.Reworks)
	}
	second := strings.Repeat("c", 64)
	if dec, err = Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 1, Kind: assistantwire.RoleReceiptDone, Head: second}, now); err != nil || !dec.Accepted || p.Current != 2 {
		t.Fatalf("second implement: %+v %v", dec, err)
	}
	if FinalPassed(p) || SummaryOf(p).Stages[2].Done {
		t.Fatal("old review applied to a new commit")
	}
	dec, err = Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: second, Verdict: assistantwire.RoleVerdictPass}, now)
	if err != nil || !dec.WaitReview || p.State != assistantwire.RolePipelinePendingReview {
		t.Fatalf("final pass: %+v %v state=%s", dec, err, p.State)
	}
}

func TestDecideReworkBudgetAndBlocked(t *testing.T) {
	p := testPipeline(t, 0)
	now := time.Now()
	p.Current, p.State = 2, assistantwire.RolePipelineRunning
	head := strings.Repeat("d", 40)
	p.StageHeads = []string{"", head, ""}
	dec, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 2, Kind: assistantwire.RoleReceiptDone,
		Head: head, Verdict: assistantwire.RoleVerdictChanges, Findings: []string{"missing test"}}, now)
	if err != nil || dec.Rework || p.State != assistantwire.RolePipelineNeedsUser || p.ReworkRounds != 0 {
		t.Fatalf("exhausted budget: %+v %v state=%s rounds=%d", dec, err, p.State, p.ReworkRounds)
	}
	p = testPipeline(t, 2)
	dec, err = Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 0, Kind: assistantwire.RoleReceiptBlocked,
		Summary: "the checkout is gone"}, now)
	if err != nil || p.State != assistantwire.RolePipelineNeedsUser || dec.Accepted {
		t.Fatalf("blocked: %+v %v state=%s", dec, err, p.State)
	}
}

func TestNormalizeAcceptsEveryValidModelRoleHandle(t *testing.T) {
	tiers := map[string]assistantwire.ModelTier{
		"qa_1":     {Launcher: "claude", DisplayName: "QA One"},
		"0-verify": {Launcher: "claude", DisplayName: "Verify Zero"},
		"_draft":   {Launcher: "claude", DisplayName: "Draft"},
	}
	roles := make([]assistantwire.CollaborationRole, 0, len(tiers))
	for _, id := range Order(tiers) {
		roles = append(roles, FromTier(id, tiers[id]))
	}
	now := time.Now()
	for _, role := range []string{"@qa_1", "@0-verify", "@_draft"} {
		p, err := Normalize("t1", "Check", assistantwire.RolePipelineStartRequest{Stages: []assistantwire.RolePipelineStage{
			{Role: assistantwire.CollaborationRoleSlug(role), Prompt: "check it"},
		}}, 1, now, roles)
		if err != nil || len(p.Stages) != 1 || string(p.Stages[0].Role) != role {
			t.Fatalf("role %s: %+v %v", role, p, err)
		}
	}
	if _, err := Normalize("t1", "Bad", assistantwire.RolePipelineStartRequest{Stages: []assistantwire.RolePipelineStage{
		{Role: "@a.b", Prompt: "check it"},
	}}, 1, now, roles); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an invalid handle error = %v, want ErrInvalid", err)
	}
}

func TestNormalizeHonorsRoleWorktreeDefault(t *testing.T) {
	now := time.Now()
	roles := []assistantwire.CollaborationRole{
		FromTier("dev", assistantwire.ModelTier{Launcher: "isoline-claude"}),
		FromTier("solo", assistantwire.ModelTier{Launcher: "isoline-claude", PipelineWorktree: assistantwire.OptionalBoolPtr(false)}),
		FromTier("writer", assistantwire.ModelTier{Launcher: "claude", PipelineKind: assistantwire.RoleStageImplement, PipelineWorktree: assistantwire.OptionalBoolPtr(false)}),
	}
	stage := func(role string, worktree bool) (*assistantwire.RolePipeline, error) {
		return Normalize("t1", "Fix", assistantwire.RolePipelineStartRequest{Stages: []assistantwire.RolePipelineStage{{
			Role: assistantwire.CollaborationRoleSlug(role), Kind: assistantwire.RoleStageImplement, Worktree: worktree, Prompt: "fix it",
		}}}, 1, now, roles)
	}
	if p, err := stage("@dev", false); err != nil || !p.Stages[0].Worktree {
		t.Fatalf("default implement role = %+v %v", p, err)
	}
	for _, role := range []string{"@solo", "@writer"} {
		p, err := stage(role, false)
		if err != nil || p.Stages[0].Worktree {
			t.Fatalf("%s with pipeline_worktree false = %+v %v", role, p, err)
		}
		if _, err := stage(role, true); err == nil {
			t.Fatalf("%s accepted a worktree it opted out of", role)
		}
	}
}

func TestStageAssignmentExpiresOnReworkAndReplacement(t *testing.T) {
	p := testPipeline(t, 2)
	now := time.Now()
	p.Current = 1
	first := assistantwire.RolePipelineStageSession{StageIndex: 1, MachineID: "one", SessionID: "old"}
	BindStageSession(p, first, now)
	replacement := first
	replacement.SessionID = "new"
	BindStageSession(p, replacement, now)
	if StageBoundToAgent(p, "one", "old") || !StageBoundToAgent(p, "one", "new") {
		t.Fatal("replaced worker still owns stage")
	}
	if _, err := Reporter(p, "one", "old"); err == nil {
		t.Fatal("stale worker accepted")
	}
	if _, err := Reporter(p, "two", "new"); err == nil {
		t.Fatal("wrong computer accepted")
	}
	if _, err := Reporter(p, "one", "new"); err != nil {
		t.Fatal(err)
	}
	p.Reworks = append(p.Reworks, assistantwire.RolePipelineRework{FromStage: 2, ToStage: 1, At: now.Add(time.Second)})
	if StageBoundToAgent(p, "one", "new") {
		t.Fatal("new round accepted the previous assignment")
	}
	if !BindStageSession(p, replacement, now.Add(2*time.Second)) || !StageBoundToAgent(p, "one", "new") {
		t.Fatal("rework handoff did not renew the binding")
	}
	p.Current = 2
	if !NeedsHandoff(p, replacement, StageLaunch{}) {
		t.Fatal("author may not supply the verdict")
	}
}

func TestStagePlanKeepsTaskCeilingAcrossHandoffs(t *testing.T) {
	roles := rulesTestRoles()
	spec := &assistantwire.RolePipelinePlanSpec{Enabled: true, Stages: []assistantwire.RolePipelineStage{
		{Role: "@codeinsight", Prompt: "Find the cause"},
		{Role: "@dev", Prompt: "Fix it"},
		{Role: "@dev", Kind: assistantwire.RoleStageReview, Prompt: "Check the commit"},
	}}
	in, _ := StartRequest(spec, roles, true)
	if _, err := Normalize("t", "fix", in, 1, time.Now(), roles); !errors.Is(err, ErrInvalid) {
		t.Fatalf("read-only plan accepted implementation: %v", err)
	}
	in, _ = StartRequest(spec, roles, false)
	p, err := Normalize("t", "fix", in, 1, time.Now(), roles)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Stages[0].ReadOnly || p.Stages[1].ReadOnly || !p.Stages[2].ReadOnly || !p.Stages[2].Contract.Verdict {
		t.Fatalf("wrong stage capabilities: %+v", p.Stages)
	}
}

func TestStageSummaryShowsCurrentBlocker(t *testing.T) {
	p := testPipeline(t, 2)
	_, err := Decide(p, assistantwire.RolePipelineReceipt{StageIndex: 0, Kind: assistantwire.RoleReceiptBlocked, Summary: "The computer is offline."}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := SummaryOf(p); got.State != assistantwire.RolePipelineNeedsUser || got.LastFinding != "The computer is offline." {
		t.Fatalf("blocked stage: %+v", got)
	}
}

func TestWriterModeRequiresWritableAuthority(t *testing.T) {
	for _, tc := range []struct{ capability, source, mode, want string }{
		{"full", "explicit", "bypassPermissions", "bypassPermissions"},
		{"workspace", "explicit", "acceptEdits", "acceptEdits"},
		{"full", "launcher_default", "bypassPermissions", ""},
		{"workspace", "explicit", "bypassPermissions", ""},
		{"readonly", "explicit", "bypassPermissions", ""},
		{"full", "explicit", "plan", ""},
		{"full", "explicit", "unknown", ""},
	} {
		r := assistantwire.ResolvedLaunchWire{Capability: tc.capability, LegacyMode: tc.mode}
		r.Sources.Capability = tc.source
		if got := WriterMode(r); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

func TestWriterForDoesNotSearchPastReplacement(t *testing.T) {
	first := assistantwire.RolePipelineStageSession{MachineID: "box", SessionID: "first", Cwd: "/code/app", Worktree: true}
	next := first
	next.SessionID = "replacement"
	for _, replacement := range []assistantwire.RolePipelineStageSession{
		{MachineID: "other", SessionID: next.SessionID, Cwd: first.Cwd},
		{MachineID: first.MachineID, SessionID: next.SessionID, Cwd: "/other"},
	} {
		p := &assistantwire.RolePipeline{StageSessions: []assistantwire.RolePipelineStageSession{first, replacement}}
		if _, ok := WriterFor(p, first); ok {
			t.Fatal("restored a superseded grant")
		}
		if got, ok := WriterFor(p, replacement); !ok || got.SessionID != next.SessionID {
			t.Fatalf("missing current producer: %+v", got)
		}
	}
}

func TestPriorStageSessionAcrossRework(t *testing.T) {
	p := &assistantwire.RolePipeline{Current: 0, StageSessions: []assistantwire.RolePipelineStageSession{
		{StageIndex: 0, SessionID: "first", Cwd: "/old", Worktree: true},
		{StageIndex: 1, SessionID: "replacement", Cwd: "/new", Worktree: true},
		{StageIndex: 2, SessionID: "review", Cwd: "/new", ReadOnly: true},
	}}
	ref, ok := PriorStageSession(p)
	writer, found := WriterFor(p, ref)
	if !ok || ref.Cwd != "/new" || !found || writer.SessionID != "replacement" {
		t.Fatalf("rework reference %+v, producer %+v", ref, writer)
	}
}

func TestHandoffDraftConfirmedPlan(t *testing.T) {
	p := testPipeline(t, 1)
	prev := assistantwire.RolePipelineStageSession{MachineID: "box", SessionID: "old", Cwd: "/code/app"}
	prior := assistantwire.ResolvedLaunchWire{Machine: "box", Runtime: "claude", Todo: string(p.TodoID), Workdir: prev.Cwd, Capability: "workspace", LegacyMode: "plan"}
	lookup := func(string, string) (assistantwire.ResolvedLaunchWire, bool) { return prior, true }
	for _, cap := range []string{"workspace", "full"} {
		d, _, compatible := HandoffDraft(p, p.Stages[1], prev, "plan", cap, lookup)
		if d.Capability != cap || d.LegacyPermissionMode != "plan" || compatible != (cap == prior.Capability) {
			t.Fatalf("approved %s, draft %+v, compatible %t", cap, d, compatible)
		}
	}
	review, _, _ := HandoffDraft(p, p.Stages[0], prev, "plan", "full", lookup)
	if !review.ReadonlyWork || review.Capability != "readonly" {
		t.Fatalf("review inherited the writer's plan: %+v", review)
	}
}

func TestHandoffDraftPreservesBypassAcrossReadonlyRework(t *testing.T) {
	p := testPipeline(t, 1)
	p.Current = 1
	p.State = assistantwire.RolePipelineStateRework
	p.StageSessions = []assistantwire.RolePipelineStageSession{
		{StageIndex: 1, MachineID: "box", SessionID: "writer-1", Cwd: "/code/task-1", ReadOnly: false},
		{StageIndex: 2, MachineID: "box", SessionID: "review-1", Cwd: "/code/task-1", ReadOnly: true},
	}
	prev := p.StageSessions[1]
	for _, tc := range []struct {
		name     string
		workdir  string
		source   string
		cap      string
		mode     string
		cfgMode  string
		liveMode string
		wantCap  string
		wantMod  string
		wantCmp  bool
	}{
		{
			name:    "launcher_default full without provenance or live bypass fails closed",
			workdir: "/code/task-1", source: "launcher_default", cap: "full", mode: "bypassPermissions",
			wantCap: "workspace", wantMod: "", wantCmp: true,
		},
		{
			name:    "launcher_default full observed live acceptEdits never escalates to bypass",
			workdir: "/code/task-1", source: "launcher_default", cap: "full", mode: "bypassPermissions", liveMode: "acceptEdits",
			wantCap: "workspace", wantMod: "", wantCmp: true,
		},
		{
			name:    "launcher_default full with live bypassPermissions observation preserved on rework",
			workdir: "/code/task-1", source: "launcher_default", cap: "full", mode: "bypassPermissions", liveMode: "bypassPermissions",
			wantCap: "full", wantMod: "bypassPermissions", wantCmp: false,
		},
		{
			name:    "reused workspace explicit bypassPermissions preserved on rework",
			workdir: "/code/reused-prior-task", source: "explicit", cap: "full", mode: "bypassPermissions",
			wantCap: "full", wantMod: "bypassPermissions", wantCmp: false,
		},
		{
			name:    "reused workspace configured winning preset bypassPermissions preserved on rework",
			workdir: "/code/reused-prior-task", source: "preset", cap: "full", mode: "bypassPermissions", cfgMode: "bypassPermissions",
			wantCap: "full", wantMod: "bypassPermissions", wantCmp: false,
		},
		{
			name:    "explicit plan overriding lower-layer bypass default never escalates on rework",
			workdir: "/code/task-1", source: "explicit", cap: "full", mode: "plan", cfgMode: "bypassPermissions",
			wantCap: "workspace", wantMod: "", wantCmp: true,
		},
		{
			name:    "launcher_default full with only lower-layer bypass cfgMode fails closed on rework",
			workdir: "/code/task-1", source: "launcher_default", cap: "full", mode: "plan", cfgMode: "bypassPermissions",
			wantCap: "workspace", wantMod: "", wantCmp: true,
		},
		{
			name:    "explicit acceptEdits writer keeps workspace capability without empty cap",
			workdir: "/code/task-1", source: "explicit", cap: "workspace", mode: "acceptEdits",
			wantCap: "workspace", wantMod: "acceptEdits", wantCmp: false,
		},
		{
			name:    "workspace launcher_default never escalates to full",
			workdir: "/code/task-1", source: "launcher_default", cap: "workspace", mode: "acceptEdits",
			wantCap: "workspace", wantMod: "", wantCmp: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(machine, session string) (assistantwire.ResolvedLaunchWire, bool) {
				if session == "writer-1" {
					w := assistantwire.ResolvedLaunchWire{
						Machine: "box", Runtime: "claude", Todo: string(p.TodoID), Workdir: tc.workdir,
						Capability: tc.cap, LegacyMode: tc.mode, ConfiguredMode: tc.cfgMode,
					}
					w.Sources.Capability = tc.source
					return w, true
				}
				return assistantwire.ResolvedLaunchWire{
					Machine: "box", Runtime: "claude", Todo: string(p.TodoID), Workdir: "/code/task-1",
					Capability: "readonly", LegacyMode: "plan",
				}, true
			}
			observed := func(machine, session string) string {
				if session == "writer-1" {
					return tc.liveMode
				}
				return ""
			}
			d, _, compatible := HandoffDraft(p, p.Stages[1], prev, "", "", lookup, observed)
			if compatible != tc.wantCmp {
				t.Fatalf("compatible = %t, want %t", compatible, tc.wantCmp)
			}
			if d.Capability != tc.wantCap || d.LegacyPermissionMode != tc.wantMod {
				t.Fatalf("draft = %+v, want capability=%q legacy_permission_mode=%q", d, tc.wantCap, tc.wantMod)
			}
		})
	}
}

func TestIsReleasedReadonlyStageCandidate(t *testing.T) {
	p := testPipeline(t, 2)
	p.StageSessions = []assistantwire.RolePipelineStageSession{
		{StageIndex: 1, MachineID: "box", SessionID: "dev1", ReadOnly: false},
		{StageIndex: 2, MachineID: "box", SessionID: "rev1", ReadOnly: true},
	}
	p.Current = 2
	p.State = assistantwire.RolePipelineNeedsUser
	if !IsReleasedReadonlyStageCandidate(p, "box", "rev1") {
		t.Fatal("needs_user pipeline should skip released readonly reviewer on answer_resume")
	}
	if IsReleasedReadonlyStageCandidate(p, "box", "dev1") {
		t.Fatal("writable dev stage session should not be flagged as readonly")
	}
	p.State = assistantwire.RolePipelinePendingReview
	if !IsReleasedReadonlyStageCandidate(p, "box", "rev1") {
		t.Fatal("pending_review pipeline should skip released readonly reviewer on answer_resume")
	}
	p.State = assistantwire.RolePipelineRunning
	if IsReleasedReadonlyStageCandidate(p, "box", "rev1") {
		t.Fatal("active same-stage readonly session while running should remain resumable")
	}
	p.Current = 1
	if !IsReleasedReadonlyStageCandidate(p, "box", "rev1") {
		t.Fatal("superseded readonly stage session should be skipped on answer_resume")
	}
	if IsReleasedReadonlyStageCandidate(nil, "box", "rev1") {
		t.Fatal("nil pipeline should return false")
	}
}

func TestSyncTaskReviewManualReworkPreservesFindingsAndFullNote(t *testing.T) {
	p := testPipeline(t, 1)
	p.Current = 2
	p.State = assistantwire.RolePipelineNeedsUser
	p.Attempts = append(p.Attempts, assistantwire.RolePipelineAttempt{
		StageIndex: 2,
		Verdict:    "changes",
		Findings:   []string{"missing nil guard in handler", "missing combined boundary test"},
		Summary:    "rejected commit",
	})
	longNote := strings.Repeat("a", 450)
	changed, dispatch := SyncTaskReview(p, "rework", longNote, time.Now())
	if !changed || !dispatch {
		t.Fatalf("changed=%t dispatch=%t, want true/true", changed, dispatch)
	}
	last := p.Reworks[len(p.Reworks)-1]
	if len(last.Findings) != 3 || last.Findings[0] != longNote {
		t.Fatalf("findings = %#v, want full note + 2 attempt findings", last.Findings)
	}

	parallel := testPipeline(t, 1)
	parallel.Stages[2].VerifySeats = []assistantwire.RolePipelineVerifySeat{
		{Role: "@review", State: assistantwire.RolePipelineSeatStatePassed, Summary: "lgtm"},
		{Role: "@qa", State: assistantwire.RolePipelineSeatStateChanges, Findings: []string{"timer leak in retry"}, Summary: "qa failed"},
		{Role: "@sec", State: assistantwire.RolePipelineSeatStateFailed, Summary: "scanner timeout"},
	}
	parallel.Current = 2
	parallel.State = assistantwire.RolePipelineNeedsUser
	parallel.Attempts = append(parallel.Attempts,
		assistantwire.RolePipelineAttempt{StageIndex: 2, Round: 1, Role: "@qa", Verdict: "changes", Findings: []string{"timer leak in retry"}},
		assistantwire.RolePipelineAttempt{StageIndex: 2, Round: 1, Role: "@review", Verdict: "pass", Summary: "lgtm"},
	)
	if changed, dispatch := SyncTaskReview(parallel, "rework", "", time.Now()); !changed || !dispatch {
		t.Fatalf("parallel manual rework changed=%t dispatch=%t, want true/true", changed, dispatch)
	}
	joinedParallel := strings.Join(parallel.Reworks[len(parallel.Reworks)-1].Findings, "\n")
	if !strings.Contains(joinedParallel, "timer leak in retry") || !strings.Contains(joinedParallel, "scanner timeout") {
		t.Fatalf("parallel manual rework must merge non-passing seat findings even when another seat passed, got %#v", parallel.Reworks[len(parallel.Reworks)-1].Findings)
	}

	// Synthetic multi-attempt parallel round without VerifySeats must also merge every attempt in that round.
	attemptsOnly := testPipeline(t, 1)
	attemptsOnly.Current = 2
	attemptsOnly.State = assistantwire.RolePipelineNeedsUser
	attemptsOnly.Attempts = append(attemptsOnly.Attempts,
		assistantwire.RolePipelineAttempt{StageIndex: 2, Round: 1, Role: "@review", Verdict: "changes", Findings: []string{"older round issue"}},
		assistantwire.RolePipelineAttempt{StageIndex: 2, Round: 2, Role: "@qa", Verdict: "changes", Findings: []string{"missing race test"}},
		assistantwire.RolePipelineAttempt{StageIndex: 2, Round: 2, Role: "@review", Verdict: "pass", Summary: "looks fine"},
	)
	if changed, dispatch := SyncTaskReview(attemptsOnly, "rework", "", time.Now()); !changed || !dispatch {
		t.Fatalf("attempts-only manual rework changed=%t dispatch=%t, want true/true", changed, dispatch)
	}
	roundFindings := attemptsOnly.Reworks[len(attemptsOnly.Reworks)-1].Findings
	if len(roundFindings) != 1 || roundFindings[0] != "missing race test" {
		t.Fatalf("attempts-only parallel manual rework findings = %#v, want [\"missing race test\"]", roundFindings)
	}
}

func TestStageMessageNotesTruncationAndReworkChecklist(t *testing.T) {
	p := testPipeline(t, 2)
	p.State = assistantwire.RolePipelineStateRework
	p.ReworkRounds = 1
	p.Reworks = []assistantwire.RolePipelineRework{{
		FromStage: 2,
		ToStage:   1,
		Round:     1,
		Findings:  []string{"fix state race", "verify sibling branches"},
		Head:      "deadbeef",
	}}
	p.Attempts = append(p.Attempts, assistantwire.RolePipelineAttempt{
		Accepted: true,
		Summary:  strings.Repeat("x", 2200),
	})

	midNotes := strings.Repeat("m", 6000)
	msgMid := StageMessage(p, 1, "en", "Task", midNotes)
	if !strings.Contains(msgMid, midNotes) || strings.Contains(msgMid, "notes truncated") {
		t.Fatal("6000-rune notes should pass through intact without truncation")
	}

	headMarker := "HEAD_REQUIREMENT"
	tailMarker := "TAIL_API_CONTRACT"
	longNotes := headMarker + strings.Repeat("n", 12500) + tailMarker
	msgLong := StageMessage(p, 1, "en", "Task", longNotes)
	if !strings.Contains(msgLong, headMarker) || !strings.Contains(msgLong, tailMarker) ||
		!strings.Contains(msgLong, "notes truncated") || !strings.Contains(msgLong, "todo_get") {
		t.Fatal("over-12k notes must keep head, tail, and explicit todo_get truncation marker")
	}
	if !strings.Contains(msgLong, "1. fix state race\n2. verify sibling branches") {
		t.Fatalf("rework findings should be formatted as a numbered checklist, got:\n%s", msgLong)
	}
	if !strings.Contains(msgLong, "sibling enum/branch variants") {
		t.Fatal("rework prompt must instruct sibling-branch and combined-boundary self-audit")
	}
	if !strings.Contains(msgLong, "truncated; inspect artifact_ref or git log") {
		t.Fatal("over-2k previous summary must include explicit truncation marker")
	}

	// Read-only investigate/review rework must NOT demand code edits or regression tests.
	ro := testPipeline(t, 1)
	ro.Stages[0].ReadOnly = true
	ro.Current = 0
	ro.State = assistantwire.RolePipelineStateRework
	ro.ReworkRounds = 1
	ro.Reworks = []assistantwire.RolePipelineRework{{
		FromStage: 1, ToStage: 0, Round: 1, Findings: []string{"verify root cause"},
	}}
	roMsg := StageMessage(ro, 0, "en", "Audit", "notes")
	if strings.Contains(roMsg, "combined boundary regression test") {
		t.Fatalf("read-only stage rework prompt must not demand regression tests, got:\n%s", roMsg)
	}
}
