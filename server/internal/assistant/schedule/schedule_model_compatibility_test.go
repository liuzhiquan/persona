package schedule

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func newModelCompatibilityFixture(t *testing.T, initial ...Task) (*Component, *hubST, *modelWriteFaultStore) {
	t.Helper()
	f := newFakeHubST().withMachine()
	f.launcherList = []proto.Launcher{
		{Name: "agy", Agent: "agy", Source: "runtime-agy", Assistant: true},
		{Name: "custom", Agent: "claude", Source: "zshrc"},
	}
	st := &modelWriteFaultStore{Store: &platformtest.MemStore{}}
	c := newServiceOnSK(t, f, st)
	c.host.(*hostST).serviceHostStub = serviceHostStub{&cardApplyHost{hostSK: &hostSK{}}}
	setTasks(c, initial...)
	st.mu.Lock()
	st.taskPuts = 0
	st.mu.Unlock()
	return c, f, st
}

func requireModelMismatch(t *testing.T, err error, launcher, model string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), `launcher "`+launcher+`"`) ||
		!strings.Contains(err.Error(), `model "`+model+`"`) || !strings.Contains(err.Error(), "leave model empty") {
		t.Fatalf("error = %v, want an actionable launcher/model mismatch", err)
	}
}

func TestScheduleCreateRejectsNativeModelMismatchBeforeSave(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*Component) error
	}{
		{name: "routine", call: func(c *Component) error {
			_, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"title":"Morning","prompt":"Check inbox","time":"09:00","launcher":"agy","model":"claude-test-x"}`))
			return err
		}},
		{name: "followup", call: func(c *Component) error {
			_, err := c.ToolScheduleFollowup(t.Context(), "server", "", json.RawMessage(`{"title":"Check","prompt":"Check status","every":"60m","new_conversation":true,"launcher":"agy","model":"claude-test-x"}`))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, st := newModelCompatibilityFixture(t)
			requireModelMismatch(t, tc.call(c), "agy", "claude-test-x")
			if got := len(c.TasksView(t.Context(), nil)); got != 0 {
				t.Fatalf("persisted tasks = %d, want 0", got)
			}
			if st.taskPuts != 0 {
				t.Fatalf("task writes = %d, want validation before the first write", st.taskPuts)
			}
		})
	}
}

func TestRoutinePartialUpdateChecksTheMergedModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		saved assistantwire.ModelBinding
		args  string
	}{
		{name: "launcher only", saved: assistantwire.ModelBinding{Provider: "launcher.agy", Model: "claude-test-x"}, args: `{"id":"job","launcher":"agy"}`},
		{name: "model only", saved: assistantwire.ModelBinding{Provider: "launcher.agy"}, args: `{"id":"job","model":"claude-test-x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := Task{ID: "job", Title: "Daily", Prompt: "Old prompt", Repeat: RepeatDaily, Time: "09:00", Enabled: true}
			c, _, st := newModelCompatibilityFixture(t, old)
			setModel(t, c, "task.job", tc.saved)
			before, err := c.host.Models().ModelRecord(t.Context(), "task.job")
			if err != nil || before.Binding != tc.saved {
				t.Fatalf("fixture binding = %+v, %v; want %+v", before.Binding, err, tc.saved)
			}
			_, err = c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(tc.args))
			requireModelMismatch(t, err, "agy", "claude-test-x")
			if st.taskPuts != 0 {
				t.Fatalf("task writes = %d, want validation before the edit", st.taskPuts)
			}
			got, err := c.host.Models().ModelRecord(t.Context(), "task.job")
			if err != nil || got.Binding != tc.saved {
				t.Fatalf("saved binding = %+v, %v; want %+v", got.Binding, err, tc.saved)
			}
		})
	}
}

func TestRoutineLauncherSwitchUsesTheNewDefault(t *testing.T) {
	old := Task{ID: "job", Title: "Daily", Prompt: "Old prompt", Repeat: RepeatDaily, Time: "09:00", Enabled: true}
	c, _, _ := newModelCompatibilityFixture(t, old)
	setModel(t, c, "task.job", assistantwire.ModelBinding{Provider: "launcher.claude", Model: "claude-test-x"})
	if _, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"id":"job","launcher":"agy"}`)); err != nil {
		t.Fatalf("launcher switch with its default model refused: %v", err)
	}
	got, err := c.host.Models().ModelRecord(t.Context(), "task.job")
	if err != nil || got.Binding.Provider != "launcher.agy" || got.Binding.Model != "" {
		t.Fatalf("binding after launcher switch = %+v, %v", got.Binding, err)
	}
}

func TestScheduleCreateCompatibilityFailOpen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
	}{
		{name: "matching family", extra: `,"launcher":"agy","model":"gemini-test-pro"`},
		{name: "launcher default", extra: `,"launcher":"agy"`},
		{name: "cleared launcher", extra: `,"launcher":"","model":"claude-test-x"`},
		{name: "custom launcher", extra: `,"launcher":"custom","model":"gemini-test-pro"`},
		{name: "unknown model family", extra: `,"launcher":"agy","model":"vendor-custom-z"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, _ := newModelCompatibilityFixture(t)
			args := `{"title":"Morning","prompt":"Check inbox","time":"09:00"` + tc.extra + `}`
			if _, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(args)); err != nil {
				t.Fatalf("compatible configuration refused: %v", err)
			}
			if got := len(c.TasksView(t.Context(), nil)); got != 1 {
				t.Fatalf("persisted tasks = %d, want 1", got)
			}
		})
	}
}

func TestScheduleCreateKeepsAnExplicitlyListedCrossFamilyModel(t *testing.T) {
	c, f, _ := newModelCompatibilityFixture(t)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(string, json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "agy", Models: []proto.AgentModel{{ID: "claude-test-x"}, {ID: "gemini-test-pro", Default: true}}}, nil
	})
	_, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"title":"Morning","prompt":"Check inbox","time":"09:00","launcher":"agy","model":"claude-test-x"}`))
	if err != nil {
		t.Fatalf("a model the launcher explicitly lists was refused: %v", err)
	}
}

func TestScheduleValidationUsesAssistantCatalog(t *testing.T) {
	for _, tc := range []struct {
		name            string
		update          bool
		agentOffers     bool
		assistantOffers bool
	}{
		{name: "create allows an assistant-only model", assistantOffers: true},
		{name: "create rejects an agent-only model", agentOffers: true},
		{name: "update allows an assistant-only model", update: true, assistantOffers: true},
		{name: "update rejects an agent-only model", update: true, agentOffers: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c *Component
			var f *hubST
			if tc.update {
				old := Task{ID: "job", Title: "Daily", Prompt: "Old prompt", Repeat: RepeatDaily, Time: "09:00", Enabled: true}
				c, f, _ = newModelCompatibilityFixture(t, old)
				setModel(t, c, "task.job", assistantwire.ModelBinding{Provider: "launcher.agy"})
			} else {
				c, f, _ = newModelCompatibilityFixture(t)
			}
			f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
				var p struct{ Purpose string }
				_ = json.Unmarshal(raw, &p)
				offered := tc.agentOffers
				agent := "agy"
				if p.Purpose == "assistant" {
					offered = tc.assistantOffers
					agent = "claude"
				}
				models := []proto.AgentModel{{ID: "gemini-test-pro", Default: true}}
				if offered {
					models = append(models, proto.AgentModel{ID: "claude-test-x"})
				}
				return proto.LauncherModels{Agent: agent, Models: models}, nil
			})
			launcher, model := "agy", "claude-test-x"
			var err error
			if tc.update {
				err = c.validateTaskModel(t.Context(), "job", nil, &model, nil)
			} else {
				err = c.validateDraftTaskModel(t.Context(), "server", &launcher, &model)
			}
			if !tc.assistantOffers {
				requireModelMismatch(t, err, "agy", "claude-test-x")
				return
			}
			if err != nil {
				t.Fatalf("Assistant catalog allows the model, got %v", err)
			}
		})
	}
}

func TestLegacyMismatchCanBePausedDeletedOrRepaired(t *testing.T) {
	newLegacy := func(t *testing.T) *Component {
		c, _, _ := newModelCompatibilityFixture(t, Task{ID: "job", Title: "Daily", Prompt: "Old prompt", Repeat: RepeatDaily, Time: "09:00", Enabled: true})
		setModel(t, c, "task.job", assistantwire.ModelBinding{Provider: "launcher.agy", Model: "claude-test-x"})
		return c
	}
	t.Run("pause and delete", func(t *testing.T) {
		c := newLegacy(t)
		if _, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"id":"job","enabled":false}`)); err != nil {
			t.Fatalf("pause refused: %v", err)
		}
		if got, _ := taskByID(c, "job"); got.Enabled {
			t.Fatal("pause did not persist")
		}
		deleted, err := c.DeleteTask(t.Context(), "job")
		if err != nil || !deleted {
			t.Fatalf("delete = %v, %v", deleted, err)
		}
	})
	t.Run("repair", func(t *testing.T) {
		c := newLegacy(t)
		if _, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"id":"job","model":"gemini-test-pro"}`)); err != nil {
			t.Fatalf("repair refused: %v", err)
		}
		got, err := c.host.Models().ModelRecord(t.Context(), "task.job")
		if err != nil || got.Binding.Provider != "launcher.agy" || got.Binding.Model != "gemini-test-pro" {
			t.Fatalf("repaired binding = %+v, %v", got.Binding, err)
		}
	})
}
