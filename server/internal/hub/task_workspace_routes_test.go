package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/extwire"
)

func TestTaskWorkspaceRelayFollowsTheSelectedManager(t *testing.T) {
	h, srv := healthIntakeHub(t)
	answer := func(id string, status int) func(string, json.RawMessage) (any, error) {
		return func(method string, raw json.RawMessage) (any, error) {
			if method == extwire.MethodAuthorize {
				var req extwire.Authorize
				if err := json.Unmarshal(raw, &req); err != nil {
					t.Error(err)
				}
				scope := extwire.RouteScopes[req.Pattern]
				return extwire.Authorized{OK: scope != "", Extension: "example", Scope: scope}, nil
			}
			if method != assistantwire.MethodHTTP {
				return map[string]any{}, nil
			}
			var req assistantwire.HTTPRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				t.Error(err)
			}
			if role := http.Header(req.Header).Get(assistantwire.RoleHeader); role != roleFull {
				t.Errorf("relayed role = %q, want %q", role, roleFull)
			}
			reply := struct {
				Reached bool                `json:"reached_manager"`
				Query   string              `json:"query"`
				Body    string              `json:"body"`
				Places  []map[string]string `json:"places,omitempty"`
			}{Reached: true, Query: req.Query, Body: string(req.Body)}
			if strings.HasSuffix(req.Path, "/places") {
				reply.Places = []map[string]string{{"id": "all", "kind": "all"}, {"id": "project:" + id, "kind": assistantwire.TodoPlaceKindProject}}
			}
			body, err := json.Marshal(reply)
			return assistantwire.HTTPResponse{Status: status, Body: body}, err
		}
	}
	connectGuardManager(t, h, srv.URL, assistantwire.AssistantID, answer(assistantwire.AssistantID, http.StatusNotFound))
	const enabled, second = "workspace-manager", "workspace-manager-b"
	connectGuardManager(t, h, srv.URL, enabled, answer(enabled, http.StatusOK))
	connectGuardManager(t, h, srv.URL, second, answer(second, http.StatusOK))
	mux := srv.Config.Handler
	for _, pattern := range assistantwire.Routes {
		method, path, _ := strings.Cut(pattern, " ")
		if !strings.HasPrefix(path, assistantwire.TaskWorkspacePath+"/") {
			continue
		}
		path = strings.ReplaceAll(path, "{id}", "example")
		if scope := extwire.RouteScopes[pattern]; scope != "" {
			t.Errorf("%s opens to extension scope %q", pattern, scope)
		}
		if code, _ := call(t, mux, method, path, "", ""); code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s = %d, want 401", path, code)
		}
		if code, _ := call(t, mux, method, path, extTokenPrefix+"workspace-token", ""); code != http.StatusForbidden {
			t.Errorf("extension %s = %d, want 403", pattern, code)
		}
		// Without ?manager= a path goes to the default manager, which has the module off. The places alias is joined
		// over every manager instead, like GET /api/v1/todos/places (mergeTodoPlaces, #38908): pinned below.
		wantDefault := http.StatusNotFound
		if pattern == assistantwire.TaskWorkspaceWave0Places {
			wantDefault = http.StatusOK
		}
		if code, out := call(t, mux, method, path, h.cfg.Token, ""); code != wantDefault || out["reached_manager"] != true {
			t.Errorf("module off on the default manager for %s: %d %v", path, code, out)
		}
		if code, out := call(t, mux, method, path+"?manager="+enabled, h.cfg.Token, ""); code != http.StatusOK || out["reached_manager"] != true {
			t.Errorf("module on for the selected manager for %s: %d %v", path, code, out)
		}
	}
	// The places alias without ?manager= asks every manager and joins their answers: the default (module off, 404) adds
	// nothing, a fixed place comes once, each project stays its manager's. With ?manager= only that manager is asked.
	places := func(query string) []string {
		code, out := call(t, mux, http.MethodGet, assistantwire.TaskWorkspacePath+"/places"+query, h.cfg.Token, "")
		if code != http.StatusOK {
			t.Fatalf("places%s = %d %v", query, code, out)
		}
		var got []string
		list, _ := out["places"].([]any)
		for _, p := range list {
			m, _ := p.(map[string]any)
			got = append(got, fmt.Sprintf("%v@%v", m["id"], m["manager"]))
		}
		return got
	}
	if got, want := places(""), []string{"all@<nil>", "project:" + enabled + "@" + enabled, "project:" + second + "@" + second}; !slices.Equal(got, want) {
		t.Errorf("places joined over every manager = %v, want %v", got, want)
	}
	if got, want := places("?manager="+enabled), []string{"all@<nil>", "project:" + enabled + "@" + enabled}; !slices.Equal(got, want) {
		t.Errorf("places of the selected manager = %v, want %v", got, want)
	}
	const filters = "direction=dir_release&repository=repo_web&stale=true&include_open_children=true"
	path := assistantwire.TaskWorkspacePath + "/board"
	code, out := call(t, mux, http.MethodGet, path+"?manager="+enabled+"&"+filters, h.cfg.Token, "")
	raw, _ := out["query"].(string)
	query, err := url.ParseQuery(raw)
	if code != http.StatusOK || err != nil || query.Get("direction") != "dir_release" ||
		query.Get("repository") != "repo_web" || query.Get("stale") != "true" || query.Get("include_open_children") != "true" {
		t.Fatalf("relayed board filters = %d %v (%v)", code, out, err)
	}
	historyFilters := url.Values{
		"status": {"cancelled"}, "direction": {"__uncategorized__"},
		"repository": {"repo_web,repo_api", "repo_docs"}, "q": {"Release notes"}, "limit": {"10"}, "cursor": {"opaque"},
	}
	code, out = call(t, mux, http.MethodGet, assistantwire.TaskWorkspacePath+"/history?manager="+enabled+"&"+historyFilters.Encode(), h.cfg.Token, "")
	raw, _ = out["query"].(string)
	query, err = url.ParseQuery(raw)
	query.Del("manager")
	if code != http.StatusOK || err != nil || query.Encode() != historyFilters.Encode() {
		t.Fatalf("relayed history filters = %d %v (%v)", code, out, err)
	}
	const edit = `{"digest_window_minutes":30}`
	code, out = call(t, mux, http.MethodPut, assistantwire.TaskWorkspacePath+"/attention-prefs?manager="+enabled, h.cfg.Token, edit)
	if code != http.StatusOK || out["body"] != edit {
		t.Fatalf("relayed preference write = %d %v", code, out)
	}
}
