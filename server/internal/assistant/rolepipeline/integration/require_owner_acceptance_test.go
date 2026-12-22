package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/kernel"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// TestRequireOwnerAcceptanceKeepsAcceptedTasksForTheOwner: with tasks.require_owner_acceptance on, a supervisor's
// bare accepted review leaves the task open in user_check for the owner's Pass; off (the default) it closes (#38708).
func TestRequireOwnerAcceptanceKeepsAcceptedTasksForTheOwner(t *testing.T) {
	ctx := context.Background()
	for _, on := range []bool{false, true} {
		mem := &platformtest.MemStore{}
		require := on
		if err := mem.PutSetting(ctx, "assistant", assistant.Settings{MachineID: "server", Main: "conv1", RequireOwnerAcceptance: &require}); err != nil {
			t.Fatal(err)
		}
		svc := assistant.New(assistant.Options{Hub: &roleTestHub{}, Store: func() assistant.Store { return mem },
			Logf: func(string, ...any) {}, Modules: kernel.Builtin(), ID: "assistant"})
		id := createReviewTodo(t, svc, "Example task")
		if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "note": "Done"}); res.IsError {
			t.Fatalf("on=%v: accepted: %s", on, toolResultText(res))
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/todos/"+id, nil)
		req.Header.Set(assistantwire.ManagerHeader, "assistant")
		req.Header.Set(assistantwire.RoleHeader, "full")
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, req)
		var got struct {
			Todo struct {
				DoneAt      *string `json:"done_at"`
				Supervision struct {
					State   string `json:"state"`
					Reviews []struct {
						UserCheck bool `json:"user_check"`
					} `json:"reviews"`
				} `json:"supervision"`
			} `json:"todo"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("on=%v: GET todo = %d %v", on, w.Code, err)
		}
		closed := got.Todo.DoneAt != nil
		userCheck := len(got.Todo.Supervision.Reviews) > 0 && got.Todo.Supervision.Reviews[len(got.Todo.Supervision.Reviews)-1].UserCheck
		if on && (closed || !userCheck || got.Todo.Supervision.State != "user_check") {
			t.Fatalf("require on: closed=%v user_check=%v state=%q", closed, userCheck, got.Todo.Supervision.State)
		}
		if !on && (!closed || userCheck) {
			t.Fatalf("require off: closed=%v user_check=%v", closed, userCheck)
		}
	}
}
