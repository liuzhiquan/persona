package knowledge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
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
