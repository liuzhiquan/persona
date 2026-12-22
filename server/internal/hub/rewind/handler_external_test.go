package rewind_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/hub/rewind"
	"github.com/nwverse/persona/server/internal/rpc"
)

const rewindBody = `{"prompt":"fix the flaky test","occurrence":2,"prompts_after":3,"restore":"code_and_conversation"}`

const (
	roleFull      = "full"
	roleAnswer    = "answer"
	roleExtension = "extension"
)

type rewindRoleKey struct{}

// rewindNode is a synchronous local Port fake. It records the params the handler forwards and answers with the
// configured node result or RPC error.
type rewindNode struct {
	mu     sync.Mutex
	params []string
	answer any
	err    error
}

func newRewindNode(t *testing.T) *rewindNode {
	t.Helper()
	return &rewindNode{answer: map[string]any{
		"prompt": "x", "restore": "conversation", "code_restored": false, "input_cleared": true,
	}}
}

func (rn *rewindNode) FullDevice(ctx context.Context) bool {
	role, _ := ctx.Value(rewindRoleKey{}).(string)
	return role == roleFull
}

func (rn *rewindNode) PaneAddress(id string) bool { return strings.HasPrefix(id, "pane:") }

func (rn *rewindNode) Decode(_ http.ResponseWriter, r *http.Request, dst any, _ int64) error {
	return json.NewDecoder(r.Body).Decode(dst)
}

func (rn *rewindNode) WriteErr(w http.ResponseWriter, status int, err error) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
}

func (rn *rewindNode) WriteBodyErr(w http.ResponseWriter, err, _ error) {
	rn.WriteErr(w, http.StatusBadRequest, err)
}

func (rn *rewindNode) WriteErrCode(w http.ResponseWriter, status int, code string, err error) {
	message := err.Error()
	var rpcErr *rpc.Error
	if errors.As(err, &rpcErr) {
		message = rpcErr.Message
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "error": message})
}

func (rn *rewindNode) WriteRawJSON(w http.ResponseWriter, out json.RawMessage) {
	_, _ = w.Write(out)
}

func (rn *rewindNode) WriteJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

func (rn *rewindNode) CallNode(w http.ResponseWriter, _ *http.Request, _ string, params any, _ time.Duration, _ string, onErr func(error) bool) (json.RawMessage, bool) {
	encoded, err := json.Marshal(params)
	if err != nil {
		rn.WriteErr(w, http.StatusBadGateway, err)
		return nil, false
	}
	rn.mu.Lock()
	rn.params = append(rn.params, string(encoded))
	answer, callErr := rn.answer, rn.err
	rn.mu.Unlock()
	if callErr != nil {
		if onErr != nil && onErr(callErr) {
			return nil, false
		}
		code := ""
		var rpcErr *rpc.Error
		if errors.As(callErr, &rpcErr) {
			code = rpcErr.Code
			if code == "" && strings.HasPrefix(rpcErr.Message, "unknown method") {
				code = "node_outdated"
			}
		}
		if code == "" {
			rn.WriteErr(w, http.StatusBadGateway, callErr)
		} else {
			rn.WriteErrCode(w, http.StatusConflict, code, callErr)
		}
		return nil, false
	}
	out, err := json.Marshal(answer)
	if err != nil {
		rn.WriteErr(w, http.StatusBadGateway, err)
		return nil, false
	}
	return out, true
}

func (rn *rewindNode) post(role, sid, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/v1/sessions/m1/"+sid+"/rewind", strings.NewReader(body))
	r.SetPathValue("mid", "m1")
	r.SetPathValue("sid", sid)
	r = r.WithContext(context.WithValue(r.Context(), rewindRoleKey{}, role))
	w := httptest.NewRecorder()
	rewind.Handler(rn)(w, r)
	return w
}

// Rewinding restores files and drops the conversation: a full device only, refused before the node hears of it.
func TestRewindNeedsAFullDevice(t *testing.T) {
	rn := newRewindNode(t)
	for _, role := range []string{roleAnswer, roleExtension} {
		if w := rn.post(role, "s1", rewindBody); w.Code != http.StatusForbidden {
			t.Errorf("%s was let through: %d", role, w.Code)
		}
	}
	if len(rn.params) != 0 {
		t.Fatalf("the node heard of a refused request: %q", rn.params)
	}
}

// Only the named fields reach the node; the answer comes back as the node gave it.
func TestRewindPassesOnlyItsFields(t *testing.T) {
	rn := newRewindNode(t)
	w := rn.post(roleFull, "s1", `{"prompt":"fix the flaky test","occurrence":2,"prompts_after":3,"restore":"code_and_conversation","keys":["enter"],"cwd":"/etc","session_id":"other"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"input_cleared":true`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(rn.params[0]), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got["session_id"] != "s1" || got["prompt"] != "fix the flaky test" || got["occurrence"] != float64(2) || got["prompts_after"] != float64(3) || got["restore"] != "code_and_conversation" {
		t.Fatalf("the node was sent %v", got)
	}
	// prompts_after is optional.
	rn.post(roleFull, "s1", `{"prompt":"x","occurrence":1,"restore":"conversation"}`)
	if strings.Contains(rn.params[1], "prompts_after") {
		t.Errorf("an absent prompts_after was sent: %s", rn.params[1])
	}
}

func TestRewindRejectsBadRequestsBeforeTheNode(t *testing.T) {
	rn := newRewindNode(t)
	for name, body := range map[string]string{
		"no body":          ``,
		"not json":         `rewind`,
		"no prompt":        `{"occurrence":1,"restore":"conversation"}`,
		"blank prompt":     `{"prompt":"  ","occurrence":1,"restore":"conversation"}`,
		"no occurrence":    `{"prompt":"x","restore":"conversation"}`,
		"huge occurrence":  `{"prompt":"x","occurrence":1000000,"restore":"conversation"}`,
		"negative after":   `{"prompt":"x","occurrence":1,"prompts_after":-1,"restore":"conversation"}`,
		"no restore":       `{"prompt":"x","occurrence":1}`,
		"summarize":        `{"prompt":"x","occurrence":1,"restore":"summarize"}`,
		"code only":        `{"prompt":"x","occurrence":1,"restore":"code"}`,
		"oversized prompt": `{"prompt":"` + strings.Repeat("a", rewind.MaxPrompt+1) + `","occurrence":1,"restore":"conversation"}`,
	} {
		if w := rn.post(roleFull, "s1", body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := rn.post(roleFull, "pane:w1:p2", rewindBody); w.Code != http.StatusBadRequest {
		t.Errorf("a pane address: %d", w.Code)
	}
	if len(rn.params) != 0 {
		t.Fatalf("a refused request reached the node: %q", rn.params)
	}
}

// The node's refusals come back as 409 with their code and message; an older node is node_outdated.
func TestRewindRefusalsAndOldNodes(t *testing.T) {
	rn := newRewindNode(t)
	for _, code := range []string{"dialog_open", "input_draft", "rewind_busy", "rewind_unsupported", "rewind_nothing", "rewind_mismatch", "rewind_failed"} {
		rn.mu.Lock()
		rn.err = &rpc.Error{Code: code, Message: "说明 " + code} // i18n-ignore: the node's words
		rn.mu.Unlock()
		w := rn.post(roleFull, "s1", rewindBody)
		var body struct{ Code, Error string }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != http.StatusConflict || body.Code != code || body.Error != "说明 "+code { // i18n-ignore: the node's words
			t.Errorf("%s: %d %s", code, w.Code, w.Body.String())
		}
	}
	rn.mu.Lock()
	rn.err = &rpc.Error{Message: "unknown method session.rewind"}
	rn.mu.Unlock()
	w := rn.post(roleFull, "s1", rewindBody)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"node_outdated"`) {
		t.Fatalf("old node: %d %s", w.Code, w.Body.String())
	}
}

// #18238: optional target_item_id, expected_history, and reason fields pass through cleanly.
func TestRewindTargetItemIDAndOptionalFields(t *testing.T) {
	rn := newRewindNode(t)
	rn.answer = map[string]any{
		"prompt":          "edited msg",
		"restore":         "conversation",
		"code_restored":   false,
		"input_cleared":   true,
		"branch_id":       "br_abc123",
		"branch_group_id": "bg_def456",
		"history":         "h2",
	}
	w := rn.post(roleFull, "s1", `{"target_item_id":"u2#0","expected_history":"h1","reason":"edit","restore":"conversation"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("target_item_id rewind failed: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"branch_id":"br_abc123"`) || !strings.Contains(w.Body.String(), `"branch_group_id":"bg_def456"`) {
		t.Fatalf("expected branch ids in reply, got %s", w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(rn.params[0]), &got); err != nil {
		t.Fatal(err)
	}
	if got["target_item_id"] != "u2#0" || got["expected_history"] != "h1" || got["reason"] != "edit" || got["restore"] != "conversation" {
		t.Fatalf("unexpected forwarded params: %v", got)
	}
	// Invalid reason rejected before the node.
	if w := rn.post(roleFull, "s1", `{"target_item_id":"u2#0","reason":"bogus","restore":"conversation"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid reason, got %d", w.Code)
	}
	// New boundary refusal codes map to 409 with their wire code.
	for _, code := range []string{"rewind_before_compact", "rewind_retired_segment"} {
		rn.mu.Lock()
		rn.err = &rpc.Error{Code: code, Message: "blocked " + code}
		rn.mu.Unlock()
		w := rn.post(roleFull, "s1", `{"target_item_id":"u1#0","restore":"conversation"}`)
		var body struct{ Code, Error string }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != http.StatusConflict || body.Code != code {
			t.Fatalf("%s: expected 409 with code, got %d %s", code, w.Code, w.Body.String())
		}
	}
}
