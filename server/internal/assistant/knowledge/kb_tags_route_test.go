package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/kb"
)

func TestKBTags(t *testing.T) {
	s := kbServiceOn(t, newFakeHub(), newKBStore(), t.TempDir(), nil)
	e := kbEng(t, s)

	if err := e.Store.PutProject(&kb.Project{
		Slug: "alpha", Name: "Alpha", Status: "active",
		Tagging: kb.Tagging{Tags: []string{"oncall-public", "infra", "oncall-public"}},
	}); err != nil {
		t.Fatal(err)
	}
	topicMeta, _ := json.Marshal(&kb.Topic{
		Slug: "release-faq", Name: "Release FAQ", Points: 1,
		Tagging: kb.Tagging{Tags: []string{"oncall-public", "faq"}},
	})
	if err := os.MkdirAll(filepath.Join(e.Store.Dir, kb.KindTopic, "release-faq"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Store.Dir, kb.KindTopic, "release-faq", "meta.json"), topicMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.PutItem(&kb.Item{
		Kind: kb.KindDoc, ID: "d1", Title: "Runbook",
		Tagging: kb.Tagging{Tags: []string{"oncall-public", "infra"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.PutChat(&kb.Chat{
		ID: "lark-c1", Source: "lark", SourceID: "c1", Kind: "group", Name: "Private Chat",
		Tagging: kb.Tagging{Tags: []string{"chat-only"}},
	}); err != nil {
		t.Fatal(err)
	}

	get := func(path string) (int, assistantwire.KBTagsResponse) {
		t.Helper()
		rec := httptest.NewRecorder()
		serveHTTP(s, rec, httptest.NewRequest(http.MethodGet, path, nil))
		var out assistantwire.KBTagsResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, out := get("/api/v1/kb/tags?kinds=projects,topics,docs")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	want := []assistantwire.KBTagCount{
		{Name: "oncall-public", Count: 3},
		{Name: "infra", Count: 2},
		{Name: "faq", Count: 1},
	}
	if len(out.Tags) != len(want) {
		t.Fatalf("tags = %+v, want %+v", out.Tags, want)
	}
	for i := range want {
		if out.Tags[i] != want[i] {
			t.Fatalf("tags[%d] = %+v, want %+v (all=%+v)", i, out.Tags[i], want[i], out.Tags)
		}
	}

	// Duplicate kinds in query must not double-count.
	code, dupOut := get("/api/v1/kb/tags?kinds=projects,projects")
	if code != http.StatusOK || len(dupOut.Tags) != 2 || dupOut.Tags[0].Count != 1 {
		t.Fatalf("duplicate kinds = %d %+v", code, dupOut)
	}

	// Omitting kinds aggregates all kinds including chats.
	code, allOut := get("/api/v1/kb/tags")
	if code != http.StatusOK {
		t.Fatalf("all kinds status = %d", code)
	}
	foundChatOnly := false
	for _, tc := range allOut.Tags {
		if tc.Name == "chat-only" && tc.Count == 1 {
			foundChatOnly = true
		}
	}
	if !foundChatOnly {
		t.Fatalf("expected chat-only tag when kinds omitted, got %+v", allOut.Tags)
	}

	// Unknown kind fails with 400.
	if code, _ := get("/api/v1/kb/tags?kinds=projects,bogus"); code != http.StatusBadRequest {
		t.Fatalf("unknown kind status = %d, want 400", code)
	}
}

func TestScopedKBGetScrubsAgentWriterAndTakesVisibleTail(t *testing.T) {
	s := newKBService(t, newFakeHub())
	e := kbEng(t, s)
	if _, err := e.Apply(kb.KindProject, "Alpha", kb.Update{Dirs: []string{"owner-mac:/code/alpha"}}); err != nil {
		t.Fatal(err)
	}
	// Real Agent writer (kb_bus.go:313) including separator " · " in the session title.
	raw, _ := json.Marshal(assistantwire.KBAgentTurn{
		MachineID: "owner-mac",
		SessionID: "s1",
		Cwd:       "/code/alpha",
		Title:     "SECRET_AGENT_TITLE · SECRET_PART2",
		Line:      "VISIBLE_AGENT_PROGRESS",
	})
	if ok, err := s.Event(context.Background(), assistantwire.EventKBAgentTurn, raw); !ok || err != nil {
		t.Fatalf("EventKBAgentTurn: ok=%v err=%v", ok, err)
	}
	// Append 35 hidden Moments lines after the visible Agent line so default/compact views must scrub BEFORE slicing last 30.
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for i := range 35 {
		_ = e.Store.AppendLog("alpha", at.Add(time.Duration(i+1)*time.Minute), "公司圈 · SECRET_AUTHOR", "SECRET_MOMENT_LINE")
	}

	allow := func(kind, id string) bool { return kind == kb.KindProject && id == "alpha" }
	for _, sec := range []string{"", "all", "compact", "log"} {
		out, err := RenderScopedKBGetTool(e, kb.KindProject, "alpha", sec, 0, 0, 0, allow, time.UTC, i18n.En)
		if err != nil {
			t.Fatalf("section=%q: %v", sec, err)
		}
		if !strings.Contains(out, "VISIBLE_AGENT_PROGRESS") {
			t.Fatalf("section=%q missing visible Agent line behind 35 hidden lines:\n%s", sec, out)
		}
		for _, secret := range []string{"SECRET_AGENT_TITLE", "SECRET_PART2", "owner-mac", "SECRET_AUTHOR", "SECRET_MOMENT_LINE"} {
			if strings.Contains(out, secret) {
				t.Fatalf("section=%q leaked %q:\n%s", sec, secret, out)
			}
		}
	}
}
