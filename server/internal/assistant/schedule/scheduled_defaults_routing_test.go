package schedule

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/proto"
)

type scheduledDefaultsModelsHost struct {
	*modelsHostSK
}

func (*scheduledDefaultsModelsHost) LogicalPickConversation(context.Context, string, string) (*db.LogicalConversation, error) {
	return nil, nil
}

func (*scheduledDefaultsModelsHost) LogicalUpdatePick(context.Context, string, func(models.ModelPick, bool) (*models.ModelPick, bool)) (bool, error) {
	return false, nil
}

type workoutKeepCall struct {
	ref            assistantwire.SessionRef
	replacedSource bool
}

type scheduledDefaultsRoutingHost struct {
	hostSK
	mu              sync.Mutex
	workoutRef      assistantwire.SessionRef
	workoutReleased int
	workoutKeeps    []workoutKeepCall
	started         []TaskExecution
	sourceSends     []string
}

func (h *scheduledDefaultsRoutingHost) SpaceCwd(_ context.Context, _ assistantwire.Device, space string) string {
	if space == identity.SpaceHealth {
		return "/health"
	}
	return "/assistant"
}

func (h *scheduledDefaultsRoutingHost) PrepareSpace(_ context.Context, _, space string) (string, error) {
	if space == identity.SpaceHealth {
		return "/health", nil
	}
	return "/assistant", nil
}

func (h *scheduledDefaultsRoutingHost) CheckSpaceTaskCwd(_ context.Context, _, _, _ string) error {
	return nil
}

func (h *scheduledDefaultsRoutingHost) GateRun(context.Context, Task) error { return nil }

func (h *scheduledDefaultsRoutingHost) RetargetFormerMainTask(context.Context, *Task, *ScheduleRun) {}

func (h *scheduledDefaultsRoutingHost) PrepareWorkoutRun(_ context.Context, t Task) (Task, WorkoutRouting, error) {
	h.mu.Lock()
	ref := h.workoutRef
	h.mu.Unlock()
	if !t.HealthWorkoutReport() || ref.SessionID == "" {
		return t, WorkoutRouting{}, nil
	}
	t.MachineID, t.SessionID = ref.MachineID, ref.SessionID
	return t, OngoingWorkoutRouting(func() {
		h.mu.Lock()
		h.workoutReleased++
		h.mu.Unlock()
	}, func(next assistantwire.SessionRef, replacedSource bool) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.workoutKeeps = append(h.workoutKeeps, workoutKeepCall{ref: next, replacedSource: replacedSource})
		// Mirror healthtell.keepMainChat: preserve the ongoing Health main chat pointer unless the prior source was replaced.
		if h.workoutRef.SessionID == "" || replacedSource {
			h.workoutRef = next
		}
	}), nil
}

func (h *scheduledDefaultsRoutingHost) DirectionTaskPrompt(_ context.Context, t Task, due, now time.Time, loc *time.Location, manual, kb bool) string {
	return TaskPrompt(t, due, now, loc, manual, kb, false)
}

func (h *scheduledDefaultsRoutingHost) SendModel(context.Context, string, string, map[string]any, i18n.Lang) error {
	return nil
}

func (h *scheduledDefaultsRoutingHost) ValidateTaskSelections(context.Context, string, string, map[string]any, bool) error {
	return nil
}

func (h *scheduledDefaultsRoutingHost) ClearConversationOriginDevice(string) {}

func (h *scheduledDefaultsRoutingHost) StartTaskConversation(_ context.Context, _ Task, _ string, ex TaskExecution, _ string) (proto.Session, error) {
	h.mu.Lock()
	h.started = append(h.started, ex)
	h.mu.Unlock()
	return proto.Session{MachineID: ex.MachineID, SessionID: "started-chat", Launcher: ex.Launcher, Model: ex.Model, Effort: ex.Effort}, nil
}

func (h *scheduledDefaultsRoutingHost) ScheduledWake(string, time.Time)              {}
func (h *scheduledDefaultsRoutingHost) TitleFixed(string, string, time.Time, string) {}
func (h *scheduledDefaultsRoutingHost) ScheduledTodoSnapshot(context.Context, Task, ScheduleRun) (ScheduleTodoSnapshot, bool) {
	return ScheduleTodoSnapshot{}, false
}
func (h *scheduledDefaultsRoutingHost) TaskOwnOrigin(context.Context, Task) bool { return false }
func (h *scheduledDefaultsRoutingHost) NewGuestSessionID() string                { return "guest-workout" }
func (h *scheduledDefaultsRoutingHost) SendUnknown(error) bool                   { return false }
func (h *scheduledDefaultsRoutingHost) SkillOwner() string                       { return "owner" }

func scheduledDefaultsDispatchFixture(t *testing.T) (*Component, *hubST, *scheduledDefaultsRoutingHost) {
	t.Helper()
	f := newFakeHubST().withMachine()
	f.launcherList = []proto.Launcher{
		{Name: "main-cli", Source: "zshrc", Agent: "claude"},
		{Name: "sched-cli", Source: "zshrc", Agent: "codex"},
		{Name: "workout-cli", Source: "zshrc", Agent: "codex"},
	}
	base := newTestServiceSK(t, f)
	stHost := base.host.(*hostST)
	mh := &modelsHostST{tagsModelHost: &tagsModelHost{&modelsTestHost{base: stHost.FakeBase}}, FakeBase: stHost.FakeBase, schedule: base}
	stHost.models = models.New(&scheduledDefaultsModelsHost{&modelsHostSK{mh}})
	stHost.models.AllowAllDiscovered(true)
	h := &scheduledDefaultsRoutingHost{}
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var req struct{ Name string }
		_ = json.Unmarshal(raw, &req)
		efforts := []string{"low", "medium", "high"}
		switch req.Name {
		case "main-cli":
			return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{
				{ID: "main-model", Default: true, Efforts: efforts},
			}}, nil
		case "sched-cli":
			return proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{
				{ID: "sched-model", Default: true, Efforts: efforts},
				{ID: "tier-model", Efforts: efforts},
			}}, nil
		case "workout-cli":
			return proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{
				{ID: "workout-model", Default: true, Efforts: efforts, Aliases: []string{"workout-fast"}},
				{ID: "workout-alias", Resolved: "workout-model", Efforts: efforts},
				{ID: "expensive-model", Efforts: efforts},
			}}, nil
		default:
			return proto.LauncherModels{}, nil
		}
	})
	f.answerNode(assistantwire.DeviceAssistantDirectory, func(_ string, raw json.RawMessage) (any, error) {
		var req struct{ Path string }
		_ = json.Unmarshal(raw, &req)
		cwd := req.Path
		if cwd == "" {
			cwd = "/assistant"
		}
		return map[string]string{"cwd": cwd}, nil
	})
	f.answerNode(assistantwire.DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.SessionID != "" {
			h.mu.Lock()
			h.sourceSends = append(h.sourceSends, req.SessionID)
			h.mu.Unlock()
		}
		return map[string]any{"ok": true}, nil
	})
	setModel(t, base, "assistant", assistantwire.ModelBinding{Provider: "launcher.main-cli", Model: "main-model", Effort: "high"})
	putTierProfiles(t, base, "economy", map[string]models.ModelTier{
		"fast": {Launcher: "sched-cli", Model: "tier-model", Effort: "low"},
	}, nil)
	base.host.(*hostST).serviceHostStub = serviceHostStub{h}
	return base, f, h
}

func TestScheduleDefaultAndWorkoutDefaultRuntimeRouting(t *testing.T) {
	ctx := t.Context()
	c, f, h := scheduledDefaultsDispatchFixture(t)
	now := time.Now().UTC()

	followup := Task{ID: "fu_modeless", Title: "Check status", Prompt: "Check status", Repeat: RepeatOnce, At: now, Enabled: true}
	originFollowup := Task{ID: "fu_origin", Title: "Reply in origin", Prompt: "Check origin", Repeat: RepeatOnce, At: now, Enabled: true, MachineID: "server", SessionID: "origin-chat"}
	tiered := Task{ID: "fu_tiered", Title: "Tiered follow-up", Prompt: "Check tier", Repeat: RepeatOnce, At: now, Enabled: true, Tier: "fast"}
	workout := Task{ID: "workout-abc", WorkoutID: "abc", Title: "Morning run", Prompt: "Analyze workout", Repeat: RepeatOnce, At: now, Enabled: true, Space: identity.SpaceHealth}
	workout2 := Task{ID: "workout-def", WorkoutID: "def", Title: "Evening ride", Prompt: "Analyze workout", Repeat: RepeatOnce, At: now, Enabled: true, Space: identity.SpaceHealth}
	setTasks(c, followup, originFollowup, tiered, workout, workout2)

	// 1. Unset: both model-less follow-up and workout report inherit main chat, and HasOwnModel stays false.
	if own, err := c.HasOwnModel(ctx, followup); err != nil || own {
		t.Fatalf("HasOwnModel(followup) unset = %v, %v, want false", own, err)
	}
	if own, err := c.HasOwnModel(ctx, workout); err != nil || own {
		t.Fatalf("HasOwnModel(workout) unset = %v, %v, want false", own, err)
	}
	for _, task := range []Task{followup, workout} {
		ex, err := c.TaskExecution(ctx, task, true)
		if err != nil {
			t.Fatalf("unset TaskExecution(%s): %v", task.ID, err)
		}
		if ex.Launcher != "main-cli" || ex.Model != "main-model" || ex.Effort != "high" {
			t.Fatalf("unset %s routed to %+v, want main-cli/main-model/high", task.ID, ex)
		}
	}

	// 2. Configure independent schedule.default and health.workout; main chat stays untouched.
	setModel(t, c, models.PurposeScheduleDefault, assistantwire.ModelBinding{Provider: "launcher.sched-cli", Model: "sched-model", Effort: "low"})
	setModel(t, c, models.PurposeWorkoutReport, assistantwire.ModelBinding{Provider: "launcher.workout-cli", Model: "workout-model", Effort: "medium"})

	if own, err := c.HasOwnModel(ctx, followup); err != nil || !own {
		t.Fatalf("HasOwnModel(followup) set = %v, %v, want true", own, err)
	}
	if own, err := c.HasOwnModel(ctx, workout); err != nil || !own {
		t.Fatalf("HasOwnModel(workout) set = %v, %v, want true", own, err)
	}
	if mainB, err := c.host.Models().ResolveModel(ctx, "assistant"); err != nil || mainB.Provider != "launcher.main-cli" || mainB.Model != "main-model" {
		t.Fatalf("main chat binding changed: %+v, %v", mainB, err)
	}

	// Model-less follow-up routes to schedule.default; explicit-tier task still uses its tier; workout uses health.workout.
	if ex, err := c.TaskExecution(ctx, followup, true); err != nil || ex.Launcher != "sched-cli" || ex.Model != "sched-model" || ex.Effort != "low" {
		t.Fatalf("followup routed to %+v, err=%v", ex, err)
	}
	if ex, err := c.TaskExecution(ctx, tiered, true); err != nil || ex.Launcher != "sched-cli" || ex.Model != "tier-model" || ex.Effort != "low" {
		t.Fatalf("tiered task routed to %+v, err=%v", ex, err)
	}
	if ex, err := c.TaskExecution(ctx, workout, true); err != nil || ex.Launcher != "workout-cli" || ex.Model != "workout-model" || ex.Effort != "medium" {
		t.Fatalf("workout routed to %+v, err=%v", ex, err)
	}

	// 3. End-to-end follow-up dispatch: a model-less follow-up in its own conversation runs on schedule.default,
	//    while a follow-up returning to its origin conversation continues there.
	res := c.runTaskOnce(followup, now, now, false, false, 0, &scheduledDispatchTracker{ctx: ctx})
	if res.err != nil || !res.handled {
		t.Fatalf("model-less followup dispatch failed: %+v", res)
	}
	h.mu.Lock()
	fuStarted := append([]TaskExecution(nil), h.started...)
	fuSource := append([]string(nil), h.sourceSends...)
	h.started = nil
	h.sourceSends = nil
	h.mu.Unlock()
	if len(fuSource) != 0 || len(fuStarted) != 1 || fuStarted[0].Launcher != "sched-cli" || fuStarted[0].Model != "sched-model" || fuStarted[0].Effort != "low" {
		t.Fatalf("model-less followup dispatch: sourceSends=%v started=%+v, want sched-cli/sched-model/low", fuSource, fuStarted)
	}

	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "origin-chat", Assistant: true, Cwd: "/assistant", Launcher: "main-cli", Model: "main-model"})
	res = c.runTaskOnce(originFollowup, now, now, false, false, 0, &scheduledDispatchTracker{ctx: ctx})
	if res.err != nil || !res.handled {
		t.Fatalf("origin followup dispatch failed: %+v", res)
	}
	h.mu.Lock()
	originStarted := append([]TaskExecution(nil), h.started...)
	originSource := append([]string(nil), h.sourceSends...)
	h.started = nil
	h.sourceSends = nil
	h.mu.Unlock()
	if len(originStarted) != 0 || len(originSource) != 1 || originSource[0] != "origin-chat" {
		t.Fatalf("origin followup dispatch: started=%+v sourceSends=%v, want continuation in origin-chat", originStarted, originSource)
	}

	// 4. End-to-end workout dispatch with OngoingWorkoutRouting + recorded keep callback:
	//    a workout with an existing Health main chat on main-cli (no matching pick) must NOT silently continue on
	//    main-cli, and must preserve the Health main chat pointer (keep called with replacedSource=false).
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "health-main-chat", Assistant: true, Cwd: "/health", Launcher: "main-cli", Model: "main-model", Space: identity.SpaceHealth})
	h.mu.Lock()
	h.workoutRef = assistantwire.SessionRef{MachineID: "server", SessionID: "health-main-chat"}
	h.workoutReleased = 0
	h.workoutKeeps = nil
	h.mu.Unlock()

	res = c.runTaskOnce(workout, now, now, false, false, 0, &scheduledDispatchTracker{ctx: ctx})
	if res.err != nil || !res.handled {
		t.Fatalf("workout dispatch with mismatched Health chat failed: %+v", res)
	}
	h.mu.Lock()
	startedCount, sourceCount := len(h.started), len(h.sourceSends)
	var firstStarted TaskExecution
	if startedCount > 0 {
		firstStarted = h.started[0]
	}
	released := h.workoutReleased
	keeps := append([]workoutKeepCall(nil), h.workoutKeeps...)
	keptPointer := h.workoutRef
	h.mu.Unlock()
	if sourceCount != 0 || startedCount != 1 || firstStarted.Launcher != "workout-cli" || firstStarted.Model != "workout-model" || firstStarted.Effort != "medium" {
		t.Fatalf("mismatched Health chat: sourceSends=%d started=%+v, want fresh start on workout-cli/workout-model/medium", sourceCount, firstStarted)
	}
	if released != 1 {
		t.Fatalf("ongoing workout release count = %d, want 1", released)
	}
	if len(keeps) != 1 || keeps[0].ref.SessionID != "started-chat" || keeps[0].replacedSource {
		t.Fatalf("ongoing workout keep calls = %+v, want single call with started-chat and replacedSource=false", keeps)
	}
	if keptPointer.SessionID != "health-main-chat" {
		t.Fatalf("Health main chat pointer overwritten to %+v, want health-main-chat preserved", keptPointer)
	}

	// 5. When the existing Health chat already carries a matching model_pick, the workout report continues in it.
	seeded := proto.Session{MachineID: "server", SessionID: "health-workout-chat", Assistant: true, Cwd: "/health", Launcher: "workout-cli", Model: "workout-model", Effort: "medium", Space: identity.SpaceHealth}
	c.host.Models().KeepStartPick(ctx, &seeded, "workout-cli", "workout-model", "medium", "", "", true)
	f.setSessions("server", seeded)
	h.mu.Lock()
	h.workoutRef = assistantwire.SessionRef{MachineID: "server", SessionID: "health-workout-chat"}
	h.started = nil
	h.sourceSends = nil
	h.workoutKeeps = nil
	h.mu.Unlock()

	res = c.runTaskOnce(workout2, now, now, false, false, 0, &scheduledDispatchTracker{ctx: ctx})
	if res.err != nil || !res.handled {
		t.Fatalf("workout dispatch with matching Health chat failed: %+v", res)
	}
	h.mu.Lock()
	startedCount, sourceSends := len(h.started), append([]string(nil), h.sourceSends...)
	h.mu.Unlock()
	if startedCount != 0 || len(sourceSends) != 1 || sourceSends[0] != "health-workout-chat" {
		t.Fatalf("matching Health chat: started=%d sourceSends=%v, want continuation in health-workout-chat", startedCount, sourceSends)
	}
}

func TestTaskModelBaselineUsesScheduledDefaultPurpose(t *testing.T) {
	ctx := t.Context()
	c, f, _ := scheduledDefaultsDispatchFixture(t)
	now := time.Now().UTC()

	setModel(t, c, models.PurposeScheduleDefault, assistantwire.ModelBinding{Provider: "launcher.sched-cli", Model: "sched-model", Effort: "low"})
	setModel(t, c, models.PurposeWorkoutReport, assistantwire.ModelBinding{Provider: "launcher.workout-cli", Model: "workout-model", Effort: "medium"})

	t.Run("partial explicit task grant basis matches run snapshot", func(t *testing.T) {
		partial := Task{ID: "fu_partial", Title: "Partial override", Prompt: "Check status", Repeat: RepeatDaily, Time: "09:00", Enabled: true}
		workoutPartial := Task{ID: "workout-partial", WorkoutID: "partial", Title: "Workout partial", Prompt: "Analyze workout", Repeat: RepeatOnce, At: now, Enabled: true, Space: identity.SpaceHealth}
		setTasks(c, partial, workoutPartial)

		// Only effort is pinned on each task, so provider and model inherit from schedule.default / health.workout.
		setModel(t, c, "task."+partial.ID, assistantwire.ModelBinding{Effort: "high"})
		setModel(t, c, "task."+workoutPartial.ID, assistantwire.ModelBinding{Effort: "high"})

		mainB, err := c.host.Models().ResolveModel(ctx, "assistant")
		if err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			task         Task
			wantProvider string
			wantModel    string
		}{
			{task: partial, wantProvider: "launcher.sched-cli", wantModel: "sched-model"},
			{task: workoutPartial, wantProvider: "launcher.workout-cli", wantModel: "workout-model"},
		} {
			basis, err := c.TaskGrantBasis(ctx, tc.task)
			if err != nil {
				t.Fatalf("TaskGrantBasis(%s): %v", tc.task.ID, err)
			}
			snapTask, snapModel, err := c.taskRunSnapshot(ctx, tc.task, nil)
			if err != nil {
				t.Fatalf("taskRunSnapshot(%s): %v", tc.task.ID, err)
			}
			if snapModel.effective.Provider != tc.wantProvider || snapModel.effective.Model != tc.wantModel || snapModel.effective.Effort != "high" {
				t.Fatalf("%s effective = %+v, want %s/%s/high", tc.task.ID, snapModel.effective, tc.wantProvider, tc.wantModel)
			}
			if basis != snapTask.RunGrantBasis {
				t.Fatalf("%s grant basis mismatch: TaskGrantBasis=%q RunGrantBasis=%q", tc.task.ID, basis, snapTask.RunGrantBasis)
			}
			mainBasis := tc.task.GrantBasis(models.MergeModel(mainB, assistantwire.ModelBinding{Effort: "high"}))
			if basis == mainBasis {
				t.Fatalf("%s grant basis unexpectedly matched assistant baseline", tc.task.ID)
			}
		}
	})

	t.Run("selected content validation uses scheduled default baseline", func(t *testing.T) {
		var mu sync.Mutex
		var seenLaunchers []string
		f.answerNode("assistant.content", func(_ string, raw json.RawMessage) (any, error) {
			var req struct {
				Launcher string `json:"launcher"`
			}
			_ = json.Unmarshal(raw, &req)
			mu.Lock()
			seenLaunchers = append(seenLaunchers, req.Launcher)
			mu.Unlock()
			return map[string]bool{"valid": true}, nil
		})

		selected := Task{
			ID:               "fu_selected",
			Title:            "Selected content",
			Prompt:           `<persona-context kind="skill" ref="example">Example</persona-context>` + "\n\nCheck status",
			PromptSelections: true,
			Repeat:           RepeatDaily,
			Time:             "09:00",
			Enabled:          true,
		}
		workoutSelected := Task{
			ID:               "workout-selected",
			WorkoutID:        "selected",
			Title:            "Workout selected",
			Prompt:           `<persona-context kind="skill" ref="example">Example</persona-context>` + "\n\nAnalyze workout",
			PromptSelections: true,
			Repeat:           RepeatOnce,
			At:               now,
			Enabled:          true,
			Space:            identity.SpaceHealth,
		}
		setTasks(c, selected, workoutSelected)

		if err := c.validateTaskInput(ctx, selected, nil); err != nil {
			t.Fatalf("validateTaskInput(selected): %v", err)
		}
		if err := c.validateTaskInput(ctx, workoutSelected, nil); err != nil {
			t.Fatalf("validateTaskInput(workoutSelected): %v", err)
		}
		mu.Lock()
		got := append([]string(nil), seenLaunchers...)
		mu.Unlock()
		if len(got) != 2 || got[0] != "sched-cli" || got[1] != "workout-cli" {
			t.Fatalf("assistant.content launchers = %v, want [sched-cli workout-cli]", got)
		}
	})

	t.Run("model-only draft creation matches persisted save validation", func(t *testing.T) {
		// Use built-in runtime launchers with disjoint model families (claude vs agy) so ValidateLauncherModel
		// enforces family compatibility on the resolved baseline provider.
		fCompat := newFakeHubST().withMachine()
		fCompat.launcherList = []proto.Launcher{
			{Name: "claude", Agent: "claude", Source: "zshrc", Assistant: true},
			{Name: "agy", Agent: "agy", Source: "runtime-agy", Assistant: true},
		}
		cCompat := newTestServiceSK(t, fCompat)
		stHost := cCompat.host.(*hostST)
		mh := &modelsHostST{tagsModelHost: &tagsModelHost{&modelsTestHost{base: stHost.FakeBase}}, FakeBase: stHost.FakeBase, schedule: cCompat}
		stHost.models = models.New(&scheduledDefaultsModelsHost{&modelsHostSK{mh}})
		stHost.models.AllowAllDiscovered(true)
		fCompat.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
			var req struct{ Name string }
			_ = json.Unmarshal(raw, &req)
			if req.Name == "agy" {
				return proto.LauncherModels{Agent: "agy", Models: []proto.AgentModel{{ID: "gemini-test-pro", Default: true}}}, nil
			}
			return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: "claude-test-x", Default: true}}}, nil
		})
		setModel(t, cCompat, "assistant", assistantwire.ModelBinding{Provider: "launcher.claude", Model: "claude-test-x"})
		setModel(t, cCompat, models.PurposeScheduleDefault, assistantwire.ModelBinding{Provider: "launcher.agy"})

		// gemini-test-pro is valid on schedule.default (agy) and rejected on assistant (claude).
		agyModel := "gemini-test-pro"
		if err := cCompat.validateDraftTaskModel(ctx, "server", nil, &agyModel); err != nil {
			t.Fatalf("validateDraftTaskModel(gemini-test-pro) failed against schedule.default: %v", err)
		}
		created := Task{ID: "fu_model_only", Title: "Model only", Prompt: "Check status", Repeat: RepeatDaily, Time: "09:00", Enabled: true}
		setTasks(cCompat, created)
		if err := cCompat.SetTaskModel(ctx, created.ID, nil, &agyModel, nil); err != nil {
			t.Fatalf("SetTaskModel(gemini-test-pro) failed: %v", err)
		}
		rec, err := cCompat.host.Models().ModelRecord(ctx, "task."+created.ID)
		if err != nil || rec.Binding.Provider != "launcher.agy" || rec.Binding.Model != "gemini-test-pro" {
			t.Fatalf("saved model-only record = %+v, err=%v; want launcher.agy/gemini-test-pro", rec, err)
		}

		// claude-test-x belongs to assistant (claude), not schedule.default (agy): both draft and save must reject it.
		claudeModel := "claude-test-x"
		if err := cCompat.validateDraftTaskModel(ctx, "server", nil, &claudeModel); err == nil {
			t.Fatal("validateDraftTaskModel(claude-test-x) succeeded, want refusal on agy")
		}
		if err := cCompat.validateTaskModel(ctx, created.ID, nil, &claudeModel, nil); err == nil {
			t.Fatal("validateTaskModel(claude-test-x) succeeded, want refusal on agy")
		}
	})

	t.Run("old client echo compares against scheduled default baseline", func(t *testing.T) {
		task := Task{ID: "fu_legacy_echo", Title: "Legacy echo", Prompt: "Check status", Repeat: RepeatDaily, Time: "09:00", Enabled: true}
		setTasks(c, task)

		// Echoing schedule.default's own launcher/effort without model_revision is a no-op.
		sameTask := task
		rec, err := c.patchTaskExecution(ctx, &sameTask, map[string]json.RawMessage{
			"launcher": json.RawMessage(`"sched-cli"`),
			"effort":   json.RawMessage(`"low"`),
		}, models.ModelRecord{}, false)
		if err != nil {
			t.Fatalf("patchTaskExecution echoing schedule.default: %v", err)
		}
		if rec != nil {
			t.Fatalf("echoing schedule.default unexpectedly created record %+v", rec)
		}

		// Picking main-cli (assistant's launcher) differs from schedule.default and must be preserved as an explicit pin.
		mainTask := task
		rec, err = c.patchTaskExecution(ctx, &mainTask, map[string]json.RawMessage{
			"launcher": json.RawMessage(`"main-cli"`),
		}, models.ModelRecord{}, false)
		if err != nil {
			t.Fatalf("patchTaskExecution selecting main-cli: %v", err)
		}
		if rec == nil || rec.Binding.Provider != "launcher.main-cli" {
			t.Fatalf("selecting main-cli produced record %+v, want explicit launcher.main-cli pin", rec)
		}
	})
}

func TestWorkoutFallbackRerunKeepsOngoingHealthChat(t *testing.T) {
	ctx := t.Context()
	c, f, h := scheduledDefaultsDispatchFixture(t)
	now := time.Now().UTC()

	// Neither schedule.default nor health.workout is set; assistant stays on main-cli.
	workout := Task{
		ID:        "workout-fb",
		WorkoutID: "fb",
		Title:     "Morning run",
		Prompt:    "Analyze workout",
		Repeat:    RepeatOnce,
		At:        now,
		Enabled:   true,
		Space:     identity.SpaceHealth,
		fallback:  &assistantwire.ModelBinding{Provider: "launcher.sched-cli"},
	}
	setTasks(c, workout)
	f.setSessions("server", proto.Session{
		MachineID: "server",
		SessionID: "health-main-chat",
		Assistant: true,
		Cwd:       "/health",
		Launcher:  "main-cli",
		Model:     "main-model",
		Space:     identity.SpaceHealth,
	})
	h.mu.Lock()
	h.workoutRef = assistantwire.SessionRef{MachineID: "server", SessionID: "health-main-chat"}
	h.mu.Unlock()

	res := c.runTaskOnce(workout, now, now, false, false, 0, &scheduledDispatchTracker{ctx: ctx})
	if res.err != nil || !res.handled {
		t.Fatalf("fallback workout rerun failed: %+v", res)
	}
	h.mu.Lock()
	started := append([]TaskExecution(nil), h.started...)
	sourceSends := append([]string(nil), h.sourceSends...)
	h.mu.Unlock()
	if len(started) != 0 || len(sourceSends) != 1 || sourceSends[0] != "health-main-chat" {
		t.Fatalf("fallback workout rerun: started=%+v sourceSends=%v, want continuation in health-main-chat", started, sourceSends)
	}
}

func TestWorkoutSessionMatchesBindingResolvedModels(t *testing.T) {
	ctx := t.Context()
	c, _, _ := scheduledDefaultsDispatchFixture(t)

	seedPick := func(sid, launcher, model, effort string) {
		sess := proto.Session{
			MachineID: "server",
			SessionID: sid,
			Assistant: true,
			Cwd:       "/health",
			Launcher:  launcher,
			Model:     model,
			Effort:    effort,
			Space:     identity.SpaceHealth,
		}
		c.host.Models().KeepStartPick(ctx, &sess, launcher, model, effort, "", "", true)
	}

	t.Run("launcher-only binding compares resolved launcher default model", func(t *testing.T) {
		launcherOnly := assistantwire.ModelBinding{Provider: "launcher.workout-cli"}
		seedPick("chat-expensive", "workout-cli", "expensive-model", "")
		seedPick("chat-default-explicit", "workout-cli", "workout-model", "")
		seedPick("chat-default-empty", "workout-cli", "", "")

		if c.workoutSessionMatchesBinding(ctx, "server", "chat-expensive", launcherOnly) {
			t.Fatal("launcher-only binding unexpectedly matched non-default model expensive-model")
		}
		if !c.workoutSessionMatchesBinding(ctx, "server", "chat-default-explicit", launcherOnly) {
			t.Fatal("launcher-only binding did not match launcher's default model workout-model")
		}
		if !c.workoutSessionMatchesBinding(ctx, "server", "chat-default-empty", launcherOnly) {
			t.Fatal("launcher-only binding did not match empty-model pick on the same launcher")
		}
	})

	t.Run("alias and concrete model IDs match symmetrically", func(t *testing.T) {
		seedPick("chat-concrete", "workout-cli", "workout-model", "medium")
		seedPick("chat-alias", "workout-cli", "workout-fast", "medium")
		seedPick("chat-other", "workout-cli", "expensive-model", "medium")

		aliasBinding := assistantwire.ModelBinding{Provider: "launcher.workout-cli", Model: "workout-fast", Effort: "medium"}
		resolvedRowBinding := assistantwire.ModelBinding{Provider: "launcher.workout-cli", Model: "workout-alias", Effort: "medium"}
		concreteBinding := assistantwire.ModelBinding{Provider: "launcher.workout-cli", Model: "workout-model", Effort: "medium"}
		wrongEffortBinding := assistantwire.ModelBinding{Provider: "launcher.workout-cli", Model: "workout-fast", Effort: "high"}

		if !c.workoutSessionMatchesBinding(ctx, "server", "chat-concrete", aliasBinding) {
			t.Fatal("alias binding did not match concrete model pick")
		}
		if !c.workoutSessionMatchesBinding(ctx, "server", "chat-concrete", resolvedRowBinding) {
			t.Fatal("resolved-row alias binding did not match concrete model pick")
		}
		if !c.workoutSessionMatchesBinding(ctx, "server", "chat-alias", concreteBinding) {
			t.Fatal("concrete binding did not match alias pick")
		}
		if c.workoutSessionMatchesBinding(ctx, "server", "chat-other", aliasBinding) {
			t.Fatal("alias binding unexpectedly matched different model expensive-model")
		}
		if c.workoutSessionMatchesBinding(ctx, "server", "chat-concrete", wrongEffortBinding) {
			t.Fatal("binding with different effort unexpectedly matched")
		}
	})
}

func TestScheduledDefaultEffortOnlyInheritsLauncherRecovery(t *testing.T) {
	launcherWaitsSM(t, 2*time.Millisecond, 5*time.Millisecond)
	ctx := t.Context()
	now := time.Now().UTC()

	setupDisappearedLauncher := func(t *testing.T) (*Component, *hubST, *scheduledDefaultsRoutingHost) {
		t.Helper()
		c, f, h := scheduledDefaultsDispatchFixture(t)
		// Last-seen discovery records gone-cli as codex so MainChatLauncherKind knows its agent kind after disappearance.
		c.host.Models().ModelsConfigState().Zshrc = map[string][]proto.Launcher{
			"server": {{Name: "gone-cli", Source: "zshrc", Agent: "codex"}},
		}
		c.host.Models().ModelsConfigState().ZshrcSync = map[string]models.LauncherSync{}
		f.mu.Lock()
		f.hello.Models.LauncherRecovery = map[string]assistantwire.LauncherRecovery{
			"server": {WaitSeconds: 1, Fallbacks: map[string][]string{"gone-cli": {"sched-cli"}}},
		}
		f.syncLocked()
		f.mu.Unlock()
		return c, f, h
	}

	t.Run("effort-only default inherits launcher recovery", func(t *testing.T) {
		c, _, h := setupDisappearedLauncher(t)
		setModel(t, c, "assistant", assistantwire.ModelBinding{Provider: "launcher.gone-cli"})
		setModel(t, c, models.PurposeScheduleDefault, assistantwire.ModelBinding{Effort: "low"})

		task := Task{ID: "fu_effort_recover", Title: "Effort only", Prompt: "Check status", Repeat: RepeatOnce, At: now, Enabled: true}
		setTasks(c, task)

		res := c.runTaskOnce(task, now, now, false, false, 0, &scheduledDispatchTracker{ctx: ctx})
		if res.err != nil || !res.handled {
			t.Fatalf("effort-only default did not inherit launcher recovery: err=%v handled=%v", res.err, res.handled)
		}
		h.mu.Lock()
		started := append([]TaskExecution(nil), h.started...)
		h.mu.Unlock()
		if len(started) != 1 || started[0].Launcher != "sched-cli" {
			t.Fatalf("recovered execution = %+v, want sched-cli", started)
		}
	})

	t.Run("provider default skips launcher recovery", func(t *testing.T) {
		c, _, h := setupDisappearedLauncher(t)
		setModel(t, c, "assistant", assistantwire.ModelBinding{Provider: "launcher.main-cli", Model: "main-model"})
		setModel(t, c, models.PurposeScheduleDefault, assistantwire.ModelBinding{Provider: "launcher.gone-cli"})

		task := Task{ID: "fu_provider_no_recover", Title: "Explicit provider default", Prompt: "Check status", Repeat: RepeatOnce, At: now, Enabled: true}
		setTasks(c, task)

		res := c.runTaskOnce(task, now, now, false, false, 0, &scheduledDispatchTracker{ctx: ctx})
		if res.err == nil {
			t.Fatalf("provider default unexpectedly recovered or succeeded: %+v", res)
		}
		h.mu.Lock()
		started := append([]TaskExecution(nil), h.started...)
		h.mu.Unlock()
		if len(started) != 0 {
			t.Fatalf("provider default started %+v, want no start", started)
		}
	})
}
