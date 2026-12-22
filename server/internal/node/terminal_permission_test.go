//go:build !node_shard || node_host

package node

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestTerminalPicksMergeAtApproval(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusBlocked, true)
	n.noteModes(sidA, proto.ModeDefault, "low")
	f.setScreens(screenFixture(t, "claude-2.1.322-danger-shell-57.txt"), "")
	f.afterKeys = func(keys []string) { t.Errorf("answered a dialog: %v", keys) }
	if err := setModes(t, n, sidA, "", "medium"); err != nil {
		t.Fatal(err)
	}
	queueTestModel(t, n, "opus", "")
	if q := assertPendingModel(t, n, "opus"); q.Effort != "medium" {
		t.Fatal(q)
	}
	queueTestModel(t, n, "sonnet", "high")
	queueTestModel(t, n, "opus", "")
	if q := assertPendingModel(t, n, "opus"); q.Effort != "high" {
		t.Fatal(q)
	}
	if err := setModes(t, n, sidA, "", "max"); err != nil {
		t.Fatal(err)
	}
	if q := assertPendingModel(t, n, "opus"); q.Effort != "max" {
		t.Fatal(q)
	}
	for _, mode := range []string{proto.ModePlan, "acceptEdits"} {
		reply, err := request(t, n, "session.modes", map[string]any{"session_id": sidA, "permission_mode": mode})
		if err != nil || reply["applied"] != "queued" {
			t.Fatalf("%v / %v", reply, err)
		}
	}
	row := rowOf(t, n, sidA)
	if m, failed := row.PendingPermission(); m != "acceptEdits" || failed || row.PermissionMode != proto.ModeDefault || row.PendingModelValue().Effort != "max" || row.Effort != "low" {
		t.Fatalf("pending and applied mixed: %v, %v, %+v", m, failed, row)
	}
	if err := setModes(t, n, sidA, proto.ModeDefault, ""); err != nil {
		t.Fatal(err)
	}
	if n.switches().permission(sidA).mode != "" || len(f.typed()) != 0 {
		t.Fatal("did not cancel pending mode or typed at approval")
	}
	n.noteModel(sidA, "sonnet", n.transcriptModel(sidA))
	queueTestModel(t, n, "sonnet", "")
	if n.queuedModelOf(sidA) != nil || n.switches().effortChange(sidA).target != "max" {
		t.Fatal("reselecting model discarded effort")
	}
}

func TestTerminalStaleIdleNeverAnswersApproval(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusIdle, true)
	approval := screenFixture(t, "claude-2.1.322-danger-shell-57.txt")
	f.setScreens(approval, approval)
	f.afterKeys = func(keys []string) { t.Errorf("answered a dialog: %v", keys) }
	if err := setModes(t, n, sidA, "", "high"); err != nil || n.switches().effortChange(sidA).target != "high" {
		t.Fatalf("effort not held: %v", err)
	}
	if err := setModes(t, n, sidA, proto.ModePlan, ""); err != nil || n.switches().permission(sidA).mode != proto.ModePlan {
		t.Fatalf("permission not held: %v", err)
	}
	queueTestModel(t, n, "opus", "")
	if q := assertPendingModel(t, n, "opus"); q.Effort != "high" || len(f.typed()) != 0 {
		t.Fatalf("pick=%+v typed=%v", q, f.typed())
	}
}

func TestTerminalModelIgnoresStaleAcknowledgement(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusIdle, true)
	stale := "❯ /model opus\n  ⎿  Set model to Opus\n" + screenFixture(t, "claude-2.1.312-empty-162.txt")
	f.setScreens(stale, screenFixture(t, "claude-2.1.312-empty-162.ansi"))
	_, err := request(t, n, "session.modes", map[string]any{"session_id": sidA, "queue": true, "model": "opus"})
	if err == nil || len(f.typed()) != 1 || n.pickedModel(sidA) != "" {
		t.Fatalf("stale confirmation accepted: err=%v, typed=%v", err, f.typed())
	}
}

func TestTerminalModelConfirmationDoesNotReplayOrAnswer(t *testing.T) {
	const dialog = "─────────────────────\n  Switch model?\n  Your next response will be slower and use more tokens\n\n  ❯ 1. Yes, switch to Opus\n    2. No, go back\n\n  enter to confirm · esc to cancel\n"
	for _, confirmed := range []bool{false, true} {
		n, f, _ := modelQueueFixture(t, proto.StatusIdle, true)
		f.afterKeys = func(keys []string) { t.Errorf("answered the switch dialog: %v", keys) }
		f.afterPrompt = func(string) { f.setScreens(dialog, dialog) }
		queueTestModel(t, n, "opus", "")
		if assertPendingModel(t, n, "opus").ConfirmationOffset == nil {
			t.Fatal("missing user confirmation barrier")
		}
		queueTestModel(t, n, "opus", "") // reselecting cannot re-submit /model either
		n.atRest(sidA, proto.StatusIdle)
		n.execution().Writes().Take(sidA)()
		assertPendingModel(t, n, "opus")
		out := "Cancelled"
		if confirmed {
			out = "Set model to Opus"
		}
		text := "❯ /model opus\n  ⎿  " + out + "\n" + screenFixture(t, "claude-2.1.312-empty-162.txt")
		f.setScreens(text, screenFixture(t, "claude-2.1.312-empty-162.ansi"))
		err := n.applyQueuedModelLocked(t.Context(), sidA)
		if (err == nil) != confirmed || len(f.typed()) != 1 || (n.pickedModel(sidA) == "opus") != confirmed {
			t.Fatalf("confirmed=%v: err=%v, typed=%v, picked=%q", confirmed, err, f.typed(), n.pickedModel(sidA))
		}
	}
}

func TestTerminalEffortRejectsSilentClamp(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusWorking, true)
	for _, pair := range [][2]string{{"claude-sonnet-4-6[1m]", "xhigh"}, {"claude-opus-4-6", "xhigh"}, {"claude-opus-4-5", "max"}, {"claude-haiku-4-5", "high"}} {
		_, err := request(t, n, "session.modes", map[string]any{"session_id": sidA, "queue": true, "model": pair[0], "effort": pair[1]})
		if rpcCode(err) != "bad_request" || n.queuedModelOf(sidA) != nil || len(f.typed()) != 0 {
			t.Fatalf("accepted CLI silent clamp %v: %v", pair, err)
		}
	}
	queueTestModel(t, n, "claude-sonnet-4-6", "max")
}

func TestTerminalEffortRechecksCLICatalogBeforeTyping(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusWorking, true)
	queueTestModel(t, n, "sonnet", "xhigh")
	key := n.home + "\x00claude\x00claude\x00" + n.catalogFingerprint("claude")
	_, err := readLauncherModelsCache(key, true, nil, func() (proto.LauncherModels, error) {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "sonnet", Resolved: "claude-sonnet-4-6", Efforts: []string{"low", "medium", "high", "max"}}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.setStatus(proto.StatusIdle)
	if err := n.applyQueuedModelLocked(t.Context(), sidA); rpcCode(err) != "bad_request" || len(f.typed()) != 0 {
		t.Fatalf("unexpected application: %v, typed=%v", err, f.typed())
	}
	if q := n.queuedModelOf(sidA); q == nil || q.Error == "" {
		t.Fatal("missing failed model pick")
	}
}

func TestTerminalPermissionWaitsForHookThenApplies(t *testing.T) {
	n, f, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	knownProcess(t, n, 4101)
	events := modeRestartEvents(t, n)
	n.noteModes(sidA, proto.ModeBypass, "")
	leave := n.enterActiveAsk(context.Background(), proto.Interaction{SessionID: sidA})
	cycleModes(t, f, "w1:p1", "acceptEdits")
	if err := setModes(t, n, sidA, proto.ModeDefault, ""); err != nil {
		t.Fatal(err)
	}
	row := rowOf(t, n, sidA)
	n.execution().Writes().Take(sidA)()
	if m, failed := row.PendingPermission(); m != proto.ModeDefault || failed || len(drove(f)) != 0 {
		t.Fatalf("applied at approval: %v, %v, %v", m, failed, drove(f))
	}
	leave()
	waitFor(t, "permission after approval", func() bool {
		row := rowOf(t, n, sidA)
		m, _ := row.PendingPermission()
		return m == "" && row.PermissionMode == proto.ModeDefault
	})
	if e := outcome(t, events, proto.ModeRestartDone); e.Mode != proto.ModeDefault {
		t.Fatal(e)
	}
}

func TestTerminalPermissionReplacesOrCancelsBypass(t *testing.T) {
	useSignedInClaudeProbe(t)
	n, f, _, _, _ := switchNode(t, proto.StatusBlocked, nil)
	knownProcess(t, n, 4101)
	n.noteModes(sidA, proto.ModeDefault, "")
	for _, mode := range []string{proto.ModePlan, proto.ModeBypass, "acceptEdits", proto.ModeBypass, proto.ModeDefault} {
		if err := setModes(t, n, sidA, mode, ""); err != nil {
			t.Fatal(err)
		}
		row := rowOf(t, n, sidA)
		pending, failed := row.PendingPermission()
		if failed || row.BypassPending != (mode == proto.ModeBypass) || (mode == proto.ModeBypass || mode == proto.ModeDefault) && pending != "" {
			t.Fatalf("pick %q left pending=%q bypass=%v", mode, pending, row.BypassPending)
		}
	}
	n.tryModeRestart(sidA)
	if len(drove(f)) > 0 || n.switches().restartMode(sidA) != "" {
		t.Fatal("a cancelled grant ran")
	}
}

func TestTerminalPermissionIsBoundToOriginalProcess(t *testing.T) {
	n, f, _, cwd, _ := switchNode(t, proto.StatusBlocked, nil)
	run := knownProcess(t, n, 4101)
	events := modeRestartEvents(t, n)
	if err := setModes(t, n, sidA, "acceptEdits", ""); err != nil {
		t.Fatal(err)
	}
	run(4202, true)
	hookedProcess(n, sidA, 4202, "linux:4202")
	f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent(sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
	waitFor(t, "permission dropped after a process replacement", func() bool {
		mode, _ := rowOf(t, n, sidA).PendingPermission()
		return mode == ""
	})
	if e := outcome(t, events, proto.ModeRestartDropped); e.Reason != proto.ModeRestartReasonProcessReplaced || len(drove(f)) != 0 {
		t.Fatalf("event=%+v keys=%v", e, drove(f))
	}
}

func TestTerminalPermissionFailureIsNotAGrant(t *testing.T) {
	n, f, _, cwd, _ := switchNode(t, proto.StatusBlocked, nil)
	n.noteModes(sidA, proto.ModeDefault, "")
	events := modeRestartEvents(t, n)
	if err := setModes(t, n, sidA, proto.ModePlan, ""); err != nil {
		t.Fatal(err)
	}
	f.setScreen("w1:p1", "unrecognized screen")
	f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent(sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
	waitFor(t, "failed pick", func() bool {
		row := rowOf(t, n, sidA)
		mode, failed := row.PendingPermission()
		return mode == proto.ModePlan && failed && row.PermissionMode == proto.ModeDefault
	})
	if e := outcome(t, events, proto.ModeRestartFailed); e.Mode != proto.ModePlan || len(drove(f)) > 0 {
		t.Fatal(e)
	}
}

func TestTerminalPermissionFailureReadsBackIntermediateMode(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusBlocked, true)
	n.noteModes(sidA, proto.ModeDefault, "")
	if err := setModes(t, n, sidA, proto.ModePlan, ""); err != nil {
		t.Fatal(err)
	}
	f.setStatus(proto.StatusIdle)
	f.afterKeys = func(keys []string) {
		f.setScreens("────────────\n❯ \n────────────\n⏵⏵ accept edits on (shift+tab to cycle)\n", "")
	}
	n.applyQueuedModelLocked(t.Context(), sidA)
	if m, _ := n.modesOf(sidA); m != "acceptEdits" || !n.switches().permission(sidA).failed {
		t.Fatalf("expected actual intermediate mode and a failure, got %q", m)
	}
}

func TestTerminalPermissionFailedReductionHoldsNextSend(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusBlocked, true)
	n.noteModes(sidA, proto.ModeBypass, "")
	if err := setModes(t, n, sidA, proto.ModeDefault, ""); err != nil {
		t.Fatal(err)
	}
	f.setScreens("unrecognized screen", screenFixture(t, "claude-2.1.312-empty-162.ansi"))
	f.setStatus(proto.StatusIdle)
	if err := tell(t, n, "follow-up", false); rpcCode(err) != proto.CodeModesTUIFailed || len(f.typed()) != 0 {
		t.Fatalf("sent before reducing permissions: %v, typed=%v", err, f.typed())
	}
	if m, _ := n.modesOf(sidA); m != proto.ModeBypass || !n.switches().permission(sidA).failed {
		t.Fatalf("lost failed change: mode=%q", m)
	}
}

func TestTerminalPermissionReadonlyCannotGrant(t *testing.T) {
	n, f, _ := modelQueueFixture(t, proto.StatusBlocked, true)
	n.state.update(sidA, func(st *sessionState) bool { st.DispatchReadonly = true; return true })
	for _, mode := range []string{"acceptEdits", proto.ModeBypass} {
		if err := setModes(t, n, sidA, mode, ""); rpcCode(err) != "modes_unsupported" {
			t.Fatalf("mode %q: %v", mode, err)
		}
	}
	if n.switches().restartMode(sidA) != "" || n.switches().permission(sidA).mode != "" || len(f.typed()) != 0 {
		t.Fatal("read-only permission change escaped authorization")
	}
}

func TestTerminalRestartNeverQuitsOverDraftOrApproval(t *testing.T) {
	for _, fixture := range []string{"claude-2.1.312-typed-162", "claude-2.1.322-danger-shell-57"} {
		t.Run(fixture, func(t *testing.T) {
			n, f, _, _, _ := switchNode(t, proto.StatusIdle, nil)
			knownProcess(t, n, 4101)
			plain := screenFixture(t, fixture+".txt")
			f.setScreens("w1:p1", plain, plain)
			n.switches().setRestart(sidA, proto.ModeBypass, time.Now(), 4101, "linux:4101")
			n.tryModeRestart(sidA)
			if n.switches().restartMode(sidA) != proto.ModeBypass || len(drove(f)) != 0 {
				t.Fatalf("did not wait: pending=%q keys=%v", n.switches().restartMode(sidA), drove(f))
			}
		})
	}
}

func TestTerminalRestartResumesWithMergedPicks(t *testing.T) {
	useSignedInClaudeProbe(t)
	n, f, _, cwd, _ := switchNode(t, proto.StatusWorking, nil)
	knownProcess(t, n, 4101)
	events := modeRestartEvents(t, n)
	queueTestModel(t, n, "sonnet", "low")
	if err := setModes(t, n, sidA, proto.ModeBypass, ""); err != nil {
		t.Fatal(err)
	}
	queueTestModel(t, n, "opus", "")
	if err := setModes(t, n, sidA, "", "high"); err != nil {
		t.Fatal(err)
	}
	if len(drove(f)) != 0 {
		t.Fatal("typed before rest")
	}
	empty, ansi := screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi")
	f.after(func(c herdrCall) {
		switch {
		case c.Method == "agent.prompt":
			f.setScreens("w1:p1", empty+"\n❯ /model opus\n  ⎿  Set model to Opus\n", ansi)
		case isKeys("enter")(c):
			f.setScreens("w1:p1", listPicker, ansi)
		case isKeys("s")(c):
			f.setScreens("w1:p1", empty+"\n  ⎿  Set effort level to high (this session only)\n", ansi)
		}
	})
	// Ignore the picker keys; only the two quit keys return the pane to the shell.
	quits := 0
	f.after(func(c herdrCall) {
		if isKeys("ctrl+c")(c) {
			quits++
			if quits == 2 {
				f.reply("session.snapshot", snapshot(nil, nil, nil, []any{shellPane("w1:p1", "w1:t1", "w1", cwd, sidA)}))
			}
		}
	})
	comesUpWhen(f, "w1:p1", func(string) bool { return true })
	f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent(sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
	sh := n.switches()
	waitFor(t, "restart with merged picks", func() bool {
		sh.mu.Lock()
		if r := sh.restarts[sidA]; r != nil {
			r.retryAt = time.Time{}
		}
		sh.mu.Unlock()
		n.tryModeRestart(sidA)
		return sh.restartMode(sidA) == ""
	})
	typed := restartTyped(f)
	for _, want := range []string{"--resume " + sidA, "--model opus", "--effort high", "--permission-mode " + proto.ModeBypass} {
		if !strings.Contains(typed, want) {
			t.Fatalf("missing %q in %q, events=%+v trace=%v", want, typed, events(), drove(f))
		}
	}
	st, _ := n.state.get(sidA)
	if st.PendingModel != nil || st.Model != "opus" || st.ModelEffort != "high" {
		t.Fatalf("resume state = %q %q pending=%+v", st.Model, st.ModelEffort, st.PendingModel)
	}
	t.Logf("confirmed original pane: --resume <same session> --model %s --effort %s --permission-mode %s", st.Model, st.ModelEffort, proto.ModeBypass)
}

func TestTerminalEffortEnvironmentWins(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses procfs")
	}
	n, f, _ := modelQueueFixture(t, proto.StatusWorking, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sleep", "60")
	cmd.Env = []string{"CLAUDE_CODE_EFFORT_LEVEL=low"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	n.hooks.Agent(sidA, pid, procStartMark(pid), time.Now())
	if err := setModes(t, n, sidA, "", "high"); err == nil || !strings.Contains(err.Error(), "CLAUDE_CODE_EFFORT_LEVEL") {
		t.Fatalf("environment override not caught: %v", err)
	}
	if n.switches().effortChange(sidA).target != "" || len(f.typed()) != 0 {
		t.Fatal("accepted a masked pick")
	}
}

func TestTerminalEffortValidatesThePendingModel(t *testing.T) {
	n, _, _ := modelQueueFixture(t, proto.StatusWorking, true)
	n.setManaged([]proto.ManagedLauncher{{Name: "work", Model: "small", Models: []proto.ProviderModel{{ID: "small", NoEffort: true}, {ID: "large", Efforts: []string{"low", "high"}}}}})
	n.state.update(sidA, func(s *sessionState) bool { s.Launcher = "work"; s.Model = "small"; return true })
	queueTestModel(t, n, "large", "high")
	if err := setModes(t, n, sidA, "", "xhigh"); err == nil {
		t.Fatal("accepted a missing level")
	}
	if got := assertPendingModel(t, n, "large"); got.Effort != "high" {
		t.Fatal(got)
	}
}
