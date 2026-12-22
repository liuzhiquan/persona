package checkpointfork

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/modelhttp"
)

func TestCheckpointForkPropagatesTaskAgentModelSource(t *testing.T) {
	h, n := fixture(t, 1)
	register(t, h)

	w := do(t, h, assistantwire.RouteSessionCheckpointFork, http.MethodPost,
		"/api/v1/sessions/mac/s1/checkpoints/fork",
		map[string]string{"mid": "mac", "sid": "s1"},
		`{"turn":1,"parent_todo_id":"todo_parent_42"}`,
		nil,
	)
	if w.Code != http.StatusOK {
		t.Fatalf("fork status = %d %s", w.Code, w.Body.String())
	}

	starts := n.callsOf(assistantwire.DeviceSessionStart)
	if len(starts) != 1 {
		t.Fatalf("expected 1 session.start call, got %d (%+v)", len(starts), n.methods())
	}
	var got struct {
		ModelSource *modelhttp.Source `json:"model_source"`
	}
	if err := json.Unmarshal([]byte(starts[0].Raw), &got); err != nil {
		t.Fatalf("unmarshal start params: %v", err)
	}
	if got.ModelSource == nil || got.ModelSource.Role != "task_agent" || got.ModelSource.Todo != "todo_parent_42" {
		t.Fatalf("checkpoint fork model_source = %+v, want task_agent/todo_parent_42", got.ModelSource)
	}
}

func TestCheckpointForkInheritsSourceModelSourceWhenParentTodoEmpty(t *testing.T) {
	h, n := fixture(t, 1)
	h.convSources = map[string]modelhttp.Source{
		"mac/s1": {Role: "task_agent", Todo: "todo_inherited_7", Routine: "routine_sched_3"},
	}
	register(t, h)

	w := do(t, h, assistantwire.RouteSessionCheckpointFork, http.MethodPost,
		"/api/v1/sessions/mac/s1/checkpoints/fork",
		map[string]string{"mid": "mac", "sid": "s1"},
		`{"turn":1}`,
		nil,
	)
	if w.Code != http.StatusOK {
		t.Fatalf("fork status = %d %s", w.Code, w.Body.String())
	}

	starts := n.callsOf(assistantwire.DeviceSessionStart)
	if len(starts) != 1 {
		t.Fatalf("expected 1 session.start call, got %d (%+v)", len(starts), n.methods())
	}
	var got struct {
		ModelSource *modelhttp.Source `json:"model_source"`
	}
	if err := json.Unmarshal([]byte(starts[0].Raw), &got); err != nil {
		t.Fatalf("unmarshal start params: %v", err)
	}
	if got.ModelSource == nil || got.ModelSource.Role != "task_agent" ||
		got.ModelSource.Todo != "todo_inherited_7" || got.ModelSource.Routine != "routine_sched_3" {
		t.Fatalf("checkpoint fork inherited model_source = %+v, want task_agent/todo_inherited_7/routine_sched_3", got.ModelSource)
	}
}
