package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/rpc"
)

const rewindBody = `{"prompt":"fix the flaky test","occurrence":2,"prompts_after":3,"restore":"code_and_conversation"}`

// Rewinding restores files and drops the conversation: the route itself is full-credentials-only. The handler's
// full-device check and refusal before the node are covered in internal/hub/rewind's external tests.
func TestRewindNeedsAFullDevice(t *testing.T) {
	for _, role := range []string{roleAnswer, roleExtension} {
		if allowed(principal{ID: "dev", Role: role}, http.MethodPost, "/api/v1/sessions/m1/s1/rewind") && role == roleAnswer {
			t.Errorf("an answer-only device may POST the route")
		}
	}
	if allowed(principal{ID: "dev_link", Role: roleLink}, http.MethodPost, "/api/v1/sessions/m1/s1/rewind") {
		t.Error("a link may POST the route")
	}
	data, err := os.ReadFile("testdata/route_scopes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "-                    POST /api/v1/sessions/{mid}/{sid}/rewind") {
		t.Error("the route is not full-credentials-only in the extension scopes")
	}
}

// Track A / #18238: GET /api/v1/sessions/{mid}/{sid}/items preserves tail_branches from session.items.
func TestSessionItemsPreservesTailBranches(t *testing.T) {
	rn := newRewindNode(t)
	ctx, cancel := context.WithCancel(context.Background())
	h2nR, h2nW := io.Pipe()
	n2hR, n2hW := io.Pipe()
	hubSide, nodeSide := rpc.New("h2", h2nW), rpc.New("n2", n2hW)
	nodeSide.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "session.items" {
			return map[string]any{
				"items":   []any{},
				"history": "h2",
				"tail_branches": []map[string]any{{
					"branch_id":      "br_tail1",
					"group_id":       "bg_tail1",
					"anchor_item_id": "",
					"kind":           "rewind",
					"preview":        "first prompt",
					"item_count":     2,
					"source":         "hub",
				}},
			}, nil
		}
		return map[string]any{}, nil
	}
	go func() { _ = hubSide.Serve(ctx, n2hR) }()
	go func() { _ = nodeSide.Serve(ctx, h2nR) }()
	t.Cleanup(func() { cancel(); _ = h2nW.Close(); _ = n2hW.Close() })
	rn.hub.byID["m1"].peer = hubSide

	r := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items", nil)
	r.SetPathValue("mid", "m1")
	r.SetPathValue("sid", "s1")
	r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{Role: roleFull, ID: "dev"}))
	w := httptest.NewRecorder()
	rn.hub.withMachine(rn.hub.sessionItems)(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("sessionItems failed: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"tail_branches"`) || !strings.Contains(w.Body.String(), `"br_tail1"`) {
		t.Fatalf("expected tail_branches preserved in sessionItems response, got %s", w.Body.String())
	}
}
