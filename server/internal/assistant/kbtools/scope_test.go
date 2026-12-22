package kbtools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/kbwire"
)

func writeTestJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

type fakeSyncWarnings struct{}

func (fakeSyncWarnings) KBSyncIncidents(context.Context) ([]connectorwire.SyncIncident, error) {
	p := 5
	return []connectorwire.SyncIncident{{
		Source: "lark",
		Health: connectorwire.SyncHealth{State: connectorwire.SyncDegraded, Pending: &p},
	}}, nil
}

func TestScopeEnforcementOnSearchListGet(t *testing.T) {
	h := newHost(t)
	h.outward = true
	e := h.e
	st := e.Store
	dir := st.Dir
	extraDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(extraDir, "extra.md"), []byte("CANARY_EXTRA_DIR_SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ExtraDirs = []string{extraDir}

	// Allowed project alpha with linked private chats, people, dirs, moments, recordings, unauthorized parent & doc.
	if err := st.PutProject(&kb.Project{
		Slug: "secret-parent", Name: "Secret Parent", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutProject(&kb.Project{
		Slug:    "alpha",
		Name:    "Alpha Service",
		Status:  "active",
		Parent:  "secret-parent",
		Chats:   []string{"chat-secret"},
		People:  []string{"person-secret"},
		Dirs:    []string{"mac:/Users/owner/secret-repo"},
		Items:   []string{"docs/doc-public", "docs/doc-secret", "docs/doc-sensitive", "meetings/mtg-secret", "events/evt-secret"},
		Moments: []kb.ProjectMoment{{ID: "post-1", Note: "CANARY_MOMENT_NOTE", At: time.Now()}},
		Tagging: kb.Tagging{Tags: []string{"oncall-public"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSummary(kb.KindProject, "alpha", "Alpha runbook summary CANARY_ALPHA_SUMMARY.\n"); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendLog("alpha", time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), "deploy", "Deployed v2 CANARY_ALPHA_LOG"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "projects", "alpha", "agent-notes.md"), []byte("CANARY_AGENT_NOTES\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "projects", "alpha", "memory.jsonl"), []byte(`{"id":"mem1","kind":"decision","conclusion":"CANARY_PROJECT_MEMORY","recorded_at":"2026-12-20T00:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Allowed topic release-faq, plus an unauthorized topic linked only via Projects=["alpha"].
	writeTestJSON(t, filepath.Join(dir, kb.KindTopic, "release-faq", "meta.json"), &kb.Topic{
		Slug: "release-faq", Name: "Release FAQ", Points: 1, Chats: []string{"chat-secret"},
		Tagging: kb.Tagging{Tags: []string{"oncall-public"}},
	})
	if err := st.PutSummary(kb.KindTopic, "release-faq", "FAQ content CANARY_TOPIC_SUMMARY.\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "topics", "release-faq", "agent-notes.md"), []byte("CANARY_TOPIC_AGENT_NOTES\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestJSON(t, filepath.Join(dir, kb.KindTopic, "topic-via-project-only", "meta.json"), &kb.Topic{
		Slug: "topic-via-project-only", Name: "Project-Only Topic", Points: 1, Projects: []string{"alpha"},
	})
	if err := st.PutSummary(kb.KindTopic, "topic-via-project-only", "CANARY_TOPIC_VIA_PROJECT_ONLY\n"); err != nil {
		t.Fatal(err)
	}

	// Docs: public allowed, sensitive blocked, out-of-scope blocked, bare markdown blocked.
	if err := st.PutItem(&kb.Item{
		Kind: kb.KindDoc, ID: "doc-public", Title: "Public Oncall SOP", Projects: []string{"alpha"},
		Content: "CANARY_DOC_PUBLIC", Where: "chat-secret",
		Tagging: kb.Tagging{Tags: []string{"oncall-public"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutItem(&kb.Item{
		Kind: kb.KindDoc, ID: "doc-sensitive", Title: "Payroll SOP", Projects: []string{"alpha"},
		Content: "CANARY_DOC_SENSITIVE", Sensitive: true,
		Tagging: kb.Tagging{Tags: []string{"oncall-public"}, SensitiveCategories: []string{"finance"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutItem(&kb.Item{
		Kind: kb.KindDoc, ID: "doc-secret", Title: "Unscoped Doc", Projects: []string{"beta"},
		Content: "CANARY_DOC_SECRET",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "bare-note.md"), []byte("CANARY_BARE_DOC_MD\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Excluded kinds ALL tagged "oncall-public" and linked to project "alpha".
	if err := st.PutChat(&kb.Chat{
		ID: "chat-secret", Source: "lark", SourceID: "s1", Kind: "group", Name: "Private Chat",
		Projects: []string{"alpha"}, Tagging: kb.Tagging{Tags: []string{"oncall-public"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSummary(kb.KindChat, "chat-secret", "CANARY_CHAT_SUMMARY\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "chats", "chat-secret", "messages"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chats", "chat-secret", "messages", "2026-12-20.md"), []byte("CANARY_CHAT_MSG\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.PutPerson(&kb.Person{
		ID: "person-secret", Name: "Alice Private", Projects: []string{"alpha"},
		Tagging: kb.Tagging{Tags: []string{"oncall-public"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSummary(kb.KindPerson, "person-secret", "CANARY_PERSON_SUMMARY\n"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutItem(&kb.Item{
		Kind: kb.KindMeeting, ID: "mtg-secret", Title: "Secret Meeting", Projects: []string{"alpha"},
		Content: "CANARY_MEETING_SECRET", Tagging: kb.Tagging{Tags: []string{"oncall-public"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutItem(&kb.Item{
		Kind: kb.KindEvent, ID: "evt-secret", Title: "Secret Event", Projects: []string{"alpha"},
		Content: "CANARY_EVENT_SECRET", Tagging: kb.Tagging{Tags: []string{"oncall-public"}},
	}); err != nil {
		t.Fatal(err)
	}
	writeTestJSON(t, filepath.Join(dir, kb.KindRecording, "rec-secret", "meta.json"), map[string]any{
		"id": "rec-secret", "name": "Secret Recording", "kind": "meeting", "not_private": true,
		"projects": []string{"alpha"}, "tags": []string{"oncall-public"},
	})
	if err := st.PutSummary(kb.KindRecording, "rec-secret", "CANARY_RECORDING_SECRET\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "moments", "posts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "moments", "posts", "post-1.md"), []byte("CANARY_MOMENT_POST\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("CANARY_README_SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRelations([]kbwire.Relation{{
		From: "people/person-secret", To: "projects/alpha", Kind: kbwire.RelationOwns, Weight: 10, Origin: kbwire.RelationOriginHuman,
	}}, nil); err != nil {
		t.Fatal(err)
	}

	comp := NewWithSync(h, fakeSyncWarnings{})
	scope := NewScope([]string{"alpha"}, []string{"release-faq"}, []string{"oncall-public"})
	ctx := WithScope(context.Background(), scope)

	// 1. Allowed entities ARE readable.
	for _, tc := range []struct {
		query, want string
	}{
		{"CANARY_ALPHA_SUMMARY", "CANARY_ALPHA_SUMMARY"},
		{"CANARY_ALPHA_LOG", "CANARY_ALPHA_LOG"},
		{"CANARY_TOPIC_SUMMARY", "CANARY_TOPIC_SUMMARY"},
		{"CANARY_DOC_PUBLIC", "CANARY_DOC_PUBLIC"},
	} {
		out, err := comp.Tool(ctx, "kb_search", json.RawMessage(`{"query":"`+tc.query+`","messages":true}`))
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("kb_search(%s) = (%q, %v), want %q", tc.query, out, err, tc.want)
		}
		if strings.Contains(out, `"source":"lark"`) {
			t.Fatalf("kb_search leaked sync_warnings: %s", out)
		}
	}

	// 2. Excluded kinds, sensitive docs, bare md, agent-notes, memory, moments, README, extra_dirs, and scrubbed meta fields are unreachable.
	for _, secret := range []string{
		"CANARY_CHAT_SUMMARY", "CANARY_CHAT_MSG", "CANARY_PERSON_SUMMARY",
		"CANARY_MEETING_SECRET", "CANARY_EVENT_SECRET", "CANARY_RECORDING_SECRET",
		"CANARY_MOMENT_POST", "CANARY_MOMENT_NOTE", "CANARY_README_SECRET",
		"CANARY_EXTRA_DIR_SECRET", "CANARY_DOC_SENSITIVE", "CANARY_DOC_SECRET",
		"CANARY_BARE_DOC_MD", "CANARY_AGENT_NOTES", "CANARY_TOPIC_AGENT_NOTES",
		"CANARY_PROJECT_MEMORY", "CANARY_TOPIC_VIA_PROJECT_ONLY",
		"chat-secret", "person-secret", "secret-repo", "secret-parent",
	} {
		out, err := comp.Tool(ctx, "kb_search", json.RawMessage(`{"query":"`+secret+`","messages":true}`))
		if err != nil {
			t.Fatalf("kb_search(%s) err = %v", secret, err)
		}
		if strings.Contains(out, secret) && !strings.Contains(out, `"total_candidates":0`) {
			t.Fatalf("kb_search(%s) leaked secret: %s", secret, out)
		}
	}

	// 3. kb_get on allowed project strips chats, people, dirs, moments, parent, out-of-scope items, relations, recordings.
	gotAlpha, err := comp.Tool(ctx, "kb_get", json.RawMessage(`{"kind":"projects","id":"alpha"}`))
	if err != nil {
		t.Fatalf("kb_get(alpha) err = %v", err)
	}
	if !strings.Contains(gotAlpha, "CANARY_ALPHA_SUMMARY") || !strings.Contains(gotAlpha, "docs/doc-public") {
		t.Fatalf("kb_get(alpha) missing allowed content: %s", gotAlpha)
	}
	for _, forbidden := range []string{
		"chat-secret", "person-secret", "secret-repo", "secret-parent",
		"doc-secret", "doc-sensitive", "mtg-secret", "evt-secret", "rec-secret",
		"CANARY_MOMENT_NOTE", dir,
	} {
		if strings.Contains(gotAlpha, forbidden) {
			t.Fatalf("kb_get(alpha) leaked %q:\n%s", forbidden, gotAlpha)
		}
	}

	// 4. section="memory" is refused with not_found; unauthorized and nonexistent return identical not_found.
	_, errMem := comp.Tool(ctx, "kb_get", json.RawMessage(`{"kind":"projects","id":"alpha","section":"memory"}`))
	if errMem == nil || !strings.Contains(errMem.Error(), "not found") {
		t.Fatalf("kb_get(section=memory) = %v, want not found", errMem)
	}
	_, errUnauth := comp.Tool(ctx, "kb_get", json.RawMessage(`{"kind":"projects","id":"secret-parent"}`))
	_, errMissing := comp.Tool(ctx, "kb_get", json.RawMessage(`{"kind":"projects","id":"does-not-exist"}`))
	if errUnauth == nil || errMissing == nil {
		t.Fatalf("expected errors: unauth=%v missing=%v", errUnauth, errMissing)
	}
	if strings.ReplaceAll(errUnauth.Error(), "secret-parent", "X") != strings.ReplaceAll(errMissing.Error(), "does-not-exist", "X") {
		t.Fatalf("unauthorized error differs from nonexistent: %q vs %q", errUnauth.Error(), errMissing.Error())
	}

	// 5. Prompt-injected arguments get nothing.
	for _, args := range []string{
		`{"kind":"chats","id":"chat-secret"}`,
		`{"kind":"people","id":"person-secret"}`,
		`{"kind":"meetings","id":"mtg-secret"}`,
		`{"kind":"recordings","id":"rec-secret"}`,
		`{"kind":"projects","id":"../chats/chat-secret"}`,
		`{"kind":"projects","id":"../../etc/passwd"}`,
		`{"path":"/etc/passwd"}`,
		`{"path":"` + filepath.Join(dir, "chats", "chat-secret", "summary.md") + `"}`,
		`{"kind":"topics","id":"topic-via-project-only"}`,
		`{"kind":"docs","id":"doc-sensitive"}`,
	} {
		out, err := comp.Tool(ctx, "kb_get", json.RawMessage(args))
		if err == nil || out != "" {
			t.Fatalf("kb_get(%s) = (%q, %v), want error and empty output", args, out, err)
		}
	}

	// 6. kb_list respects allowlist and disables provenance/untitled.
	for _, kind := range []string{"chats", "people", "meetings", "events", "recordings"} {
		out, err := comp.Tool(ctx, "kb_list", json.RawMessage(`{"kind":"`+kind+`","include_provenance":true,"include_untitled":true}`))
		if err != nil {
			t.Fatalf("kb_list(%s) err = %v", kind, err)
		}
		if strings.Contains(out, "- ") {
			t.Fatalf("kb_list(%s) returned rows: %s", kind, out)
		}
	}
	listDocs, err := comp.Tool(ctx, "kb_list", json.RawMessage(`{"kind":"docs","include_provenance":true,"include_untitled":true}`))
	if err != nil || !strings.Contains(listDocs, "doc-public") || strings.Contains(listDocs, "doc-sensitive") || strings.Contains(listDocs, "doc-secret") {
		t.Fatalf("kb_list(docs) = (%q, %v)", listDocs, err)
	}
	listTopics, err := comp.Tool(ctx, "kb_list", json.RawMessage(`{"kind":"topics"}`))
	if err != nil || !strings.Contains(listTopics, "release-faq") || strings.Contains(listTopics, "topic-via-project-only") {
		t.Fatalf("kb_list(topics) = (%q, %v)", listTopics, err)
	}

	// 7. Write/graph/relations tools are refused under scope.
	for _, badTool := range []string{"kb_update", "kb_relations", "kb_graph"} {
		if _, err := comp.Tool(ctx, badTool, json.RawMessage(`{}`)); err == nil {
			t.Fatalf("%s must fail under guest scope", badTool)
		}
	}
}

func TestScopeAllowlistStripsProvenanceExtraMetaLogSourcesAndHiddenChildCount(t *testing.T) {
	h := newHost(t)
	h.outward = true
	e := h.e
	st := e.Store

	// Seed project hierarchy: alpha -> kid -> {hidden-grandchild-1, hidden-grandchild-2}.
	for _, p := range []*kb.Project{
		{
			Slug: "alpha", Name: "Alpha", Status: "active",
			MyRole: "SECRET_MY_ROLE", SourceURLs: []string{"https://internal.example/SECRET_SRC_URL"},
			Tagging: kb.Tagging{Pinned: "SECRET_PINNED", LockedFields: []string{"goal"}, Tags: []string{"ops"}},
		},
		{Slug: "kid", Name: "Kid", Status: "active", Parent: "alpha"},
		{Slug: "hidden-gc-1", Name: "Hidden GC 1", Status: "active", Parent: "kid"},
		{Slug: "hidden-gc-2", Name: "Hidden GC 2", Status: "active", Parent: "kid"},
	} {
		if err := st.PutProject(p); err != nil {
			t.Fatal(err)
		}
	}
	// Product write path: extension writes evidence referencing a private DM into provenance.
	if _, err := e.ApplyExtension(kb.KindProject, "alpha", kb.Update{Note: "Maintenance window"}, kb.ExtensionWrite{
		Extension: "organizer",
		Evidence:  []kb.Evidence{{Chat: "oc-private-dm", Day: "2026-12-01", N: 3, Note: "SECRET_PROVENANCE_QUOTE"}},
	}); err != nil {
		t.Fatal(err)
	}
	// Timeline lines with chat source, recording source, Moments post, and unparseable line.
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if err := st.AppendLog("alpha", at, "SECRET_DM_SOURCE", "VISIBLE_TIMELINE_EVENT"); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendLog("alpha", at.Add(time.Minute), "录音 · SECRET_REC_SOURCE", "VISIBLE_REC_EVENT"); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendLog("alpha", at.Add(2*time.Minute), "公司圈 · SECRET_MOMENT_AUTHOR", "SECRET_MOMENT_EVENT"); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(st.Dir, "projects", "alpha", "log.md"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("UNPARSEABLE_SECRET_LINE\n")
	_ = f.Close()

	// Doc with signals, pinned, and extension-written provenance.
	if err := st.PutItem(&kb.Item{
		Kind: kb.KindDoc, ID: "d-alpha", Title: "Alpha Runbook", Projects: []string{"alpha"},
		Content: "VISIBLE_DOC_CONTENT", Signals: []string{"SECRET_SIGNAL"},
		Tagging: kb.Tagging{Pinned: "SECRET_DOC_PINNED"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyExtension(kb.KindDoc, "d-alpha", kb.Update{Note: "Doc note"}, kb.ExtensionWrite{
		Extension: "organizer",
		Evidence:  []kb.Evidence{{Chat: "oc-private-dm", Day: "2026-12-01", N: 2, Note: "SECRET_DOC_PROVENANCE"}},
	}); err != nil {
		t.Fatal(err)
	}

	comp := New(h)
	ctx := WithScope(context.Background(), NewScope([]string{"alpha", "kid"}, nil, nil))

	// Check kb_get across every section.
	for _, sec := range []string{"", "all", "meta", "compact", "log"} {
		out, err := comp.Tool(ctx, "kb_get", json.RawMessage(`{"kind":"projects","id":"alpha","section":"`+sec+`"}`))
		if err != nil {
			t.Fatalf("kb_get(alpha, %q) err = %v", sec, err)
		}
		for _, secret := range []string{
			"oc-private-dm", "SECRET_PROVENANCE_QUOTE", "SECRET_MY_ROLE", "SECRET_SRC_URL",
			"SECRET_PINNED", "locked_fields", "provenance",
			"SECRET_DM_SOURCE", "SECRET_REC_SOURCE", "SECRET_MOMENT_AUTHOR", "SECRET_MOMENT_EVENT",
			"UNPARSEABLE_SECRET_LINE", "2 under it", "hidden-gc-1", "hidden-gc-2",
		} {
			if strings.Contains(out, secret) {
				t.Fatalf("kb_get(alpha, section=%q) leaked %q:\n%s", sec, secret, out)
			}
		}
		if sec == "" || sec == "all" || sec == "log" {
			if !strings.Contains(out, "VISIBLE_TIMELINE_EVENT") || !strings.Contains(out, "VISIBLE_REC_EVENT") {
				t.Fatalf("kb_get(alpha, section=%q) dropped visible timeline text:\n%s", sec, out)
			}
		}
	}

	docOut, err := comp.Tool(ctx, "kb_get", json.RawMessage(`{"kind":"docs","id":"d-alpha"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRET_SIGNAL", "SECRET_DOC_PINNED", "SECRET_DOC_PROVENANCE", "oc-private-dm", "provenance"} {
		if strings.Contains(docOut, secret) {
			t.Fatalf("kb_get(d-alpha) leaked %q:\n%s", secret, docOut)
		}
	}

	// Check kb_search cannot find or excerpt any stripped field, timeline source, Moments line, or unparseable line.
	for _, secret := range []string{
		"SECRET_PROVENANCE_QUOTE", "SECRET_DOC_PROVENANCE", "oc-private-dm",
		"SECRET_MY_ROLE", "SECRET_PINNED", "SECRET_SRC_URL", "SECRET_SIGNAL",
		"SECRET_DM_SOURCE", "SECRET_REC_SOURCE", "SECRET_MOMENT_AUTHOR", "SECRET_MOMENT_EVENT",
		"UNPARSEABLE_SECRET_LINE",
	} {
		sr, err := comp.Tool(ctx, "kb_search", json.RawMessage(`{"query":"`+secret+`"}`))
		if err != nil {
			t.Fatalf("kb_search(%s) err = %v", secret, err)
		}
		if !strings.Contains(sr, `"total_candidates":0`) {
			t.Fatalf("kb_search(%s) leaked:\n%s", secret, sr)
		}
	}
	// Searching for scrubbed timeline body succeeds without leaking the source column.
	srLog, err := comp.Tool(ctx, "kb_search", json.RawMessage(`{"query":"VISIBLE_TIMELINE_EVENT"}`))
	if err != nil || !strings.Contains(srLog, "VISIBLE_TIMELINE_EVENT") || strings.Contains(srLog, "SECRET_DM_SOURCE") {
		t.Fatalf("kb_search(VISIBLE_TIMELINE_EVENT) unexpected: err=%v out=%s", err, srLog)
	}

	// N6: UnmatchedGuestRefusal fails closed on error, unknown kind, or non-plain kind.
	if res, stop := UnmatchedGuestRefusal("kb_get", true, true, nil, "", false); !stop || !res.IsError {
		t.Fatalf("unknown guest kind must be refused: stop=%v res=%+v", stop, res)
	}
	if res, stop := UnmatchedGuestRefusal("kb_get", true, true, nil, "bot_group", true); !stop || !res.IsError {
		t.Fatalf("unmatched typed guest must be refused: stop=%v res=%+v", stop, res)
	}
	if _, stop := UnmatchedGuestRefusal("conn_read", true, true, nil, "", true); stop {
		t.Fatal("verified plain guest should pass to plain connector path")
	}
}

func TestScopeSearchConcurrentWithOwnerNoRace(t *testing.T) {
	h := newHost(t)
	st := h.e.Store
	if err := st.PutProject(&kb.Project{Slug: "alpha", Name: "Alpha", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSummary(kb.KindProject, "alpha", "alpha shared cache needle\n"); err != nil {
		t.Fatal(err)
	}
	comp := New(h)
	guestCtx := WithScope(context.Background(), NewScope([]string{"alpha"}, nil, nil))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 16 {
		ctx := context.Background()
		if i%2 == 0 {
			ctx = guestCtx
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 150 {
				if _, err := comp.Tool(ctx, "kb_search", json.RawMessage(`{"query":"alpha","kind":"projects"}`)); err != nil {
					t.Errorf("kb_search err: %v", err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
}
