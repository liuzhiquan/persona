package overviewoutline_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/overviewoutline"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

type host struct {
	st  *db.DB
	now time.Time
}

func (h *host) OutlineLanguage(context.Context) string {
	return "en"
}
func (h *host) OutlineDirectionLabels(context.Context) map[string]string {
	return map[string]string{"dir-a": "Example direction A", "dir-b": "Example direction B"}
}

type harness struct {
	t   *testing.T
	h   *host
	mux *http.ServeMux
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	url := os.Getenv("PERSONA_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PERSONA_TEST_DATABASE_URL not set")
	}
	d, err := db.Open(context.Background(), url, db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if err := d.TruncateForTest(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := &host{st: d, now: time.Date(2026, 12, 22, 9, 30, 0, 0, time.UTC)}
	mux := http.NewServeMux()
	overviewoutline.Register(func(p string, fn http.HandlerFunc) { mux.HandleFunc(p, fn) }, func() any { return h.st },
		func() time.Time { return h.now }, h.OutlineLanguage, h.OutlineDirectionLabels)
	return &harness{t: t, h: h, mux: mux}
}

// do sends one request and decodes the answer into out when the status is 200.
func (x *harness) do(method, path string, body any, out any) int {
	x.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	rec := httptest.NewRecorder()
	x.mux.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK && out != nil {
		reflect.ValueOf(out).Elem().SetZero() // omitempty fields must not keep an earlier answer's values
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			x.t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body.String())
		}
	}
	return rec.Code
}

func (x *harness) add(in assistantwire.OutlineNodeAdd) assistantwire.OutlineNode {
	x.t.Helper()
	var n assistantwire.OutlineNode
	if code := x.do("POST", "/api/v1/assistant/overview-outline/nodes", in, &n); code != http.StatusOK {
		x.t.Fatalf("add %+v = %d", in, code)
	}
	return n
}

func (x *harness) list(query string) assistantwire.OutlineAnswer {
	x.t.Helper()
	var a assistantwire.OutlineAnswer
	if code := x.do("GET", "/api/v1/assistant/overview-outline?"+query, nil, &a); code != http.StatusOK {
		x.t.Fatalf("list %s = %d", query, code)
	}
	return a
}

func titles(nodes []assistantwire.OutlineNode) []string {
	var out []string
	var walk func([]assistantwire.OutlineNode, string)
	walk = func(ns []assistantwire.OutlineNode, prefix string) {
		for _, n := range ns {
			out = append(out, prefix+n.Title)
			walk(n.Children, prefix+n.Title+" > ")
		}
	}
	walk(nodes, "")
	return out
}

func TestManualAddIsProtectedAndGroupsByDirection(t *testing.T) {
	x := newHarness(t)
	n := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", GroupTitle: "Login timeout investigation",
		Title: "Login timeout: ruled out 5 suspected causes", SourceConversationID: "conv-1", SourceMessageAnchor: "segment:7"})
	if !n.UserAdded || !n.UserLocked || n.Status != assistantwire.OutlineStatusConcluded || n.SourceKind != assistantwire.OutlineSourceChat || n.ParentID == "" {
		t.Fatalf("added node = %+v", n)
	}
	// The same group title reuses the group.
	m := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", GroupTitle: "login timeout investigation", Title: "Login timeout: cache cleared"})
	if m.ParentID != n.ParentID {
		t.Fatalf("group not reused: %s vs %s", m.ParentID, n.ParentID)
	}
	x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-b", Title: "Report export: works on large files", Status: assistantwire.OutlineStatusInProgress})

	a := x.list("")
	if a.GroupBy != assistantwire.OutlineGroupByDirection || len(a.Sections) != 2 || a.Sections[0].Key != "dir-a" || a.Sections[0].Label != "Example direction A" {
		t.Fatalf("overview sections = %+v", a.Sections)
	}
	got := strings.Join(titles(a.Sections[0].Nodes), "|")
	if got != "Login timeout investigation|Login timeout investigation > Login timeout: ruled out 5 suspected causes|Login timeout investigation > Login timeout: cache cleared" {
		t.Fatalf("tree = %s", got)
	}
	if a.Counts.All != 3 || a.Counts.Unread != 2 || a.Counts.ActiveBlocked != 1 || a.Counts.Read != 0 {
		t.Fatalf("counts = %+v", a.Counts)
	}
	// Ingest under the same source cannot touch a manual node; a missing parent is not found.
	if code := x.do("POST", "/api/v1/assistant/overview-outline/nodes", assistantwire.OutlineNodeAdd{DirectionID: "dir-a", ParentID: "missing", Title: "x"}, nil); code != http.StatusNotFound {
		t.Fatalf("missing parent = %d", code)
	}
	if code := x.do("POST", "/api/v1/assistant/overview-outline/nodes", assistantwire.OutlineNodeAdd{DirectionID: "dir-a", Title: "x", Status: "done"}, nil); code != http.StatusBadRequest {
		t.Fatalf("bad status = %d", code)
	}
}

func TestDailyFeedAndFiveViews(t *testing.T) {
	x := newHarness(t)
	yesterday := x.h.now.Add(-24 * time.Hour)
	x.h.now = yesterday
	old := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", GroupTitle: "Build speed", Title: "Build speed: cache hit rate is 40%"})
	x.h.now = yesterday.Add(24 * time.Hour)
	fresh := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", GroupTitle: "Build speed", Title: "Build speed: blocked on runner quota", Status: assistantwire.OutlineStatusBlocked})

	a := x.list("direction_id=dir-a")
	if a.GroupBy != assistantwire.OutlineGroupByDay || len(a.Sections) != 3 {
		t.Fatalf("one direction defaults to the daily feed: %+v", a)
	}
	if got := strings.Join(titles(a.Sections[0].Nodes), "|"); got != "Build speed|Build speed > Build speed: blocked on runner quota" {
		t.Fatalf("today = %s", got)
	}
	if got := strings.Join(titles(a.Sections[1].Nodes), "|"); got != "Build speed|Build speed > Build speed: cache hit rate is 40%" {
		t.Fatalf("yesterday = %s", got)
	}

	// ✓ then ✓✓: read; DELETE takes it back.
	var n assistantwire.OutlineNode
	if code := x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(old.ID)+"/ack", nil, &n); code != http.StatusOK || !n.Read || n.AckedAt == nil {
		t.Fatalf("ack = %d %+v", code, n)
	}
	if got := x.list("direction_id=dir-a&view=read&group_by=direction"); len(got.Sections) != 1 || strings.Join(titles(got.Sections[0].Nodes), "|") != "Build speed|Build speed > Build speed: cache hit rate is 40%" {
		t.Fatalf("read view = %+v", got)
	}
	if got := x.list("direction_id=dir-a&view=unread"); got.Counts.Unread != 0 || got.Counts.Read != 1 {
		t.Fatalf("counts after ack = %+v", got.Counts)
	}
	if got := x.list("direction_id=dir-a&view=active_blocked&group_by=direction"); strings.Join(titles(got.Sections[0].Nodes), "|") != "Build speed|Build speed > Build speed: blocked on runner quota" {
		t.Fatalf("active view = %+v", got)
	}
	if code := x.do("DELETE", "/api/v1/assistant/overview-outline/nodes/"+string(old.ID)+"/ack", nil, &n); code != http.StatusOK || n.Read {
		t.Fatalf("unack = %d %+v", code, n)
	}
	// Groups are not acknowledged.
	if code := x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(fresh.ParentID)+"/ack", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("group ack = %d", code)
	}

	// Clear one, undo it, then clear all read.
	if code := x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(fresh.ID)+"/clear", nil, nil); code != http.StatusOK {
		t.Fatalf("clear = %d", code)
	}
	if got := x.list("direction_id=dir-a&view=cleared&group_by=direction"); got.Counts.Cleared != 1 || len(titles(got.Sections[0].Nodes)) != 2 {
		t.Fatalf("cleared view = %+v", got)
	}
	if code := x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(fresh.ID)+"/restore", nil, nil); code != http.StatusOK {
		t.Fatalf("restore = %d", code)
	}
	x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(old.ID)+"/ack", nil, nil)
	var cleared map[string]int64
	if code := x.do("POST", "/api/v1/assistant/overview-outline/clear-read", assistantwire.OutlineClearRead{}, &cleared); code != http.StatusOK || cleared["cleared"] != 1 {
		t.Fatalf("clear read = %d %v", code, cleared)
	}
	if got := x.list("direction_id=dir-a"); got.Counts.All != 1 || got.Counts.Cleared != 1 {
		t.Fatalf("after clear read = %+v", got.Counts)
	}
	// Clearing a group takes its items; restoring brings them back.
	x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(fresh.ParentID)+"/clear", nil, nil)
	if got := x.list("direction_id=dir-a"); got.Counts.All != 0 || got.Counts.Cleared != 2 {
		t.Fatalf("after group clear = %+v", got.Counts)
	}
	x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(fresh.ParentID)+"/restore", nil, nil)
	if got := x.list("direction_id=dir-a"); got.Counts.All != 2 {
		t.Fatalf("after group restore = %+v", got.Counts)
	}
}

func TestEditLocksAndRefusesCycles(t *testing.T) {
	x := newHarness(t)
	item := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", GroupTitle: "Group one", Title: "Item one: fixed"})
	other := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", GroupTitle: "Group two", Title: "Item two: fixed"})
	sub := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", ParentID: other.ParentID, Kind: assistantwire.OutlineKindSubgroup, Title: "Group two · cross-check"})
	title, order := "Group one renamed", int64(9)
	var n assistantwire.OutlineNode
	if code := x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(item.ParentID), assistantwire.OutlineNodeEdit{Title: &title, SortOrder: &order}, &n); code != http.StatusOK || n.Title != title || n.SortOrder != 9 || !n.UserLocked {
		t.Fatalf("rename group = %d %+v", code, n)
	}
	// Move an item into a subgroup of another group.
	if code := x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(item.ID), assistantwire.OutlineNodeEdit{ParentID: &sub.ID}, &n); code != http.StatusOK || n.ParentID != sub.ID {
		t.Fatalf("move = %d %+v", code, n)
	}
	// A group cannot move under its own descendant, an item cannot be a parent, a leaf cannot become a group.
	if code := x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(other.ParentID), assistantwire.OutlineNodeEdit{ParentID: &sub.ID}, nil); code != http.StatusBadRequest {
		t.Fatalf("cycle = %d", code)
	}
	if code := x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(other.ID), assistantwire.OutlineNodeEdit{ParentID: &item.ID}, nil); code != http.StatusBadRequest {
		t.Fatalf("leaf parent = %d", code)
	}
	group := assistantwire.OutlineKindGroup
	if code := x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(other.ID), assistantwire.OutlineNodeEdit{Kind: &group}, nil); code != http.StatusBadRequest {
		t.Fatalf("leaf to group = %d", code)
	}
	if code := x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(other.ID), assistantwire.OutlineNodeEdit{MoveToRoot: true}, &n); code != http.StatusOK || n.ParentID != "" {
		t.Fatalf("to root = %d %+v", code, n)
	}
	if code := x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/missing", assistantwire.OutlineNodeEdit{Title: &title}, nil); code != http.StatusNotFound {
		t.Fatalf("missing = %d", code)
	}
}

func TestIngestMergesIncrementallyAndNeverTouchesOwnerNodes(t *testing.T) {
	x := newHarness(t)
	ingest := func(c ...assistantwire.OutlineCandidate) assistantwire.OutlineIngestResult {
		t.Helper()
		var r assistantwire.OutlineIngestResult
		if code := x.do("POST", "/api/v1/assistant/overview-outline/ingest", assistantwire.OutlineIngest{DirectionID: "dir-a", Candidates: c}, &r); code != http.StatusOK {
			t.Fatalf("ingest = %d", code)
		}
		return r
	}
	q1 := assistantwire.OutlineCandidate{SourceKey: "q1", Group: "Login timeout investigation", Subgroup: "Cross-check",
		Title: "Login timeout: proxy ruled out", Status: assistantwire.OutlineStatusInProgress, SourceConversationID: "conv-1", SourceMessageAnchor: "segment:3"}
	q2 := assistantwire.OutlineCandidate{SourceKey: "q2", Group: "Login timeout investigation", Kind: assistantwire.OutlineKindTaskRef,
		Title: "Login timeout: load test running", Status: assistantwire.OutlineStatusInProgress, SourceTodoID: "todo-1"}
	if r := ingest(q1, q2); r.Created != 2 {
		t.Fatalf("first ingest = %+v", r)
	}
	if r := ingest(q1); r.Unchanged != 1 {
		t.Fatalf("same again = %+v", r)
	}
	a := x.list("direction_id=dir-a&group_by=direction")
	if got := strings.Join(titles(a.Sections[0].Nodes), "|"); got != "Login timeout investigation|Login timeout investigation > Cross-check|Login timeout investigation > Cross-check > Login timeout: proxy ruled out|Login timeout investigation > Login timeout: load test running" {
		t.Fatalf("tree = %s", got)
	}
	leaf := a.Sections[0].Nodes[0].Children[0].Children[0]
	task := a.Sections[0].Nodes[0].Children[1]
	if task.SourceKind != assistantwire.OutlineSourceTask || task.Kind != assistantwire.OutlineKindTaskRef || leaf.SourceMessageAnchor != "segment:3" {
		t.Fatalf("tracks = %+v / %+v", task, leaf)
	}

	// The owner reads q1; a new conclusion makes it unread again at a higher revision.
	x.do("POST", "/api/v1/assistant/overview-outline/nodes/"+string(leaf.ID)+"/ack", nil, nil)
	q1.Status, q1.Summary = assistantwire.OutlineStatusConcluded, "The proxy adds 20 ms; not the cause."
	if r := ingest(q1); r.Reopened != 1 {
		t.Fatalf("new conclusion = %+v", r)
	}
	a = x.list("direction_id=dir-a&view=unread&group_by=direction")
	if a.Counts.Unread != 1 || a.Counts.Read != 0 {
		t.Fatalf("after new conclusion = %+v", a.Counts)
	}

	// The owner renames the group and edits q2; the extractor keeps filing into the renamed group but never changes q2.
	renamed := "Login timeout (owner's wording)"
	x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(a.Sections[0].Nodes[0].ID), assistantwire.OutlineNodeEdit{Title: &renamed}, nil)
	ownTitle := "Load test: owner's title"
	x.do("PATCH", "/api/v1/assistant/overview-outline/nodes/"+string(task.ID), assistantwire.OutlineNodeEdit{Title: &ownTitle}, nil)
	q2.Title, q2.Status = "Login timeout: load test passed", assistantwire.OutlineStatusConcluded
	q3 := assistantwire.OutlineCandidate{SourceKey: "q3", Group: "Login timeout investigation", Title: "Login timeout: DNS ruled out", Status: assistantwire.OutlineStatusConcluded}
	if r := ingest(q2, q3); r.Protected != 1 || r.Created != 1 {
		t.Fatalf("protected ingest = %+v", r)
	}
	a = x.list("direction_id=dir-a&group_by=direction")
	got := strings.Join(titles(a.Sections[0].Nodes), "|")
	if !strings.Contains(got, renamed+" > "+ownTitle) || !strings.Contains(got, renamed+" > Login timeout: DNS ruled out") || strings.Contains(got, "load test passed") {
		t.Fatalf("owner structure lost: %s", got)
	}
	// Every automatic candidate needs a stable key.
	bad := assistantwire.OutlineIngest{DirectionID: "dir-a", Candidates: []assistantwire.OutlineCandidate{{Title: "x", Status: "concluded"}}}
	if code := x.do("POST", "/api/v1/assistant/overview-outline/ingest", bad, nil); code != http.StatusBadRequest {
		t.Fatalf("empty key = %d", code)
	}
}

func TestStoreRefusesAutomaticWritesToOwnerNodes(t *testing.T) {
	x := newHarness(t)
	n := x.add(assistantwire.OutlineNodeAdd{DirectionID: "dir-a", Title: "Owner item: kept"})
	row, err := x.h.st.GetOutlineNode(context.Background(), string(n.ID))
	if err != nil {
		t.Fatal(err)
	}
	row.Title = "overwritten"
	if err := x.h.st.UpdateOutlineNodeAuto(context.Background(), row); err != db.ErrOutlineNodeProtected {
		t.Fatalf("auto write to owner node = %v", err)
	}
}

func TestPromptConfigInheritsOverridesAndResets(t *testing.T) {
	x := newHarness(t)
	var c assistantwire.OutlinePromptConfig
	if code := x.do("GET", "/api/v1/assistant/overview-outline/prompt-config", nil, &c); code != http.StatusOK ||
		c.Scope != "global" || !c.Inherited || c.InheritedFrom != "default" || !c.RequireExplicitSubject || !strings.Contains(c.EffectivePrompt, "names its own subject") {
		t.Fatalf("default = %d %+v", code, c)
	}
	x.do("PUT", "/api/v1/assistant/overview-outline/prompt-config", assistantwire.OutlinePromptConfig{Scope: "global", CustomInstructions: "Group by service.", RequireExplicitSubject: true}, &c)
	if c.Inherited || c.CustomInstructions != "Group by service." || c.UpdatedAt == nil {
		t.Fatalf("global put = %+v", c)
	}
	x.do("GET", "/api/v1/assistant/overview-outline/prompt-config?scope=dir-a", nil, &c)
	if !c.Inherited || c.InheritedFrom != "global" || c.CustomInstructions != "Group by service." || !strings.Contains(c.EffectivePrompt, "Example direction A") {
		t.Fatalf("direction inherits = %+v", c)
	}
	x.do("PUT", "/api/v1/assistant/overview-outline/prompt-config", assistantwire.OutlinePromptConfig{Scope: "dir-a", CustomInstructions: "Name the experiment.", RequireExplicitSubject: false}, &c)
	if c.Inherited || c.RequireExplicitSubject || strings.Contains(c.EffectivePrompt, "names its own subject") || !strings.Contains(c.EffectivePrompt, "Name the experiment.") {
		t.Fatalf("direction override = %+v", c)
	}
	x.do("DELETE", "/api/v1/assistant/overview-outline/prompt-config?scope=dir-a", nil, &c)
	if !c.Inherited || c.InheritedFrom != "global" || c.CustomInstructions != "Group by service." {
		t.Fatalf("reset = %+v", c)
	}
	long := strings.Repeat("x", 8001)
	if code := x.do("PUT", "/api/v1/assistant/overview-outline/prompt-config", assistantwire.OutlinePromptConfig{Scope: "global", CustomInstructions: long}, nil); code != http.StatusBadRequest {
		t.Fatalf("too long = %d", code)
	}
}
