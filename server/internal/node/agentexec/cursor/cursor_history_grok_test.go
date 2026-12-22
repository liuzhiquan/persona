package cursor

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func testCursorLine(role, text string) string {
	b, _ := json.Marshal(map[string]any{
		"role":    role,
		"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}},
	})
	return string(b)
}

func testWriteCursorChat(t *testing.T, root, native string, meta map[string]any, lines ...string) string {
	t.Helper()
	cwd, _ := meta["cwd"].(string)
	h := md5.Sum([]byte(cwd))
	ws := filepath.Join(root, "chats", hex.EncodeToString(h[:]), native)
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "store.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mb, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(ws, "meta.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}
	slug := strings.TrimLeft(cursorSlugReplacer.Replace(cwd), "-")
	tdir := filepath.Join(root, "projects", slug, "agent-transcripts", native)
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(tdir, native+".jsonl")
	body := ""
	for _, l := range lines {
		body += l + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func testWriteGrokSession(t *testing.T, gRoot, slug, native string, meta map[string]any, lines ...string) string {
	t.Helper()
	if meta != nil {
		sdir := filepath.Join(gRoot, "sessions", native)
		if err := os.MkdirAll(sdir, 0o700); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(meta)
		if err := os.WriteFile(filepath.Join(sdir, "meta.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(gRoot, "projects", slug, "agent-transcripts", native)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, native+".jsonl")
	body := ""
	for _, l := range lines {
		body += l + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCursorPromptGrokEnvelope(t *testing.T) {
	for _, c := range []struct {
		in, text string
		ts       time.Time
	}{
		{
			"<user_info>\nOS: linux\n</user_info>\n<timestamp>Wednesday, Dec 16, 2026, 11:48 PM (UTC-5)</timestamp>\n<user_query>\nactual question\n</user_query>\n<system_reminder>note</system_reminder>",
			"actual question",
			time.Date(2026, 12, 17, 4, 48, 0, 0, time.UTC),
		},
		{
			"<timestamp>Monday, Dec 7, 2026, 6:37 AM (UTC)</timestamp>\nplain body without tags",
			"plain body without tags",
			time.Date(2026, 12, 7, 6, 37, 0, 0, time.UTC),
		},
	} {
		text, ts := cursorPrompt(c.in)
		if text != c.text || !ts.Equal(c.ts) {
			t.Errorf("cursorPrompt(%q) = (%q, %v), want (%q, %v)", c.in, text, ts, c.text, c.ts)
		}
	}
}

func TestGrokHistoryScanMappingFallbackAndSubagents(t *testing.T) {
	home := t.TempDir()
	cRoot := filepath.Join(home, ".cursor")
	gRoot := filepath.Join(t.TempDir(), "grok-daemon")
	t.Setenv("PERSONA_CURSOR_HOME", cRoot)
	t.Setenv("PERSONA_GROK_HOME", gRoot)

	realProj := filepath.Join(t.TempDir(), "my_project")
	if err := os.MkdirAll(realProj, 0o700); err != nil {
		t.Fatal(err)
	}
	realSlug := strings.TrimLeft(cursorSlugReplacer.Replace(realProj), "-")

	const (
		idFull     = "aaaaaaaa-1111-4111-8111-111111111111"
		idFallback = "bbbbbbbb-2222-4222-8222-222222222222"
		idNoCwd    = "cccccccc-3333-4333-8333-333333333333"
		idArchived = "dddddddd-4444-4444-8444-444444444444"
		idSub      = "eeeeeeee-5555-4555-8555-555555555555"
	)

	now := time.Now().Truncate(time.Millisecond)
	tsFull := now.Add(-10 * time.Minute)
	tsFallback := now.Add(-20 * time.Minute)
	tsNoCwd := now.Add(-30 * time.Minute)

	testWriteGrokSession(t, gRoot, "unused-slug", idFull, map[string]any{
		"schemaVersion":  1,
		"sessionId":      idFull,
		"title":          "Grok Desktop Title",
		"workspacePaths": []string{"/work/grok-app", "/work/other"},
		"createdAtMs":    tsFull.Add(-time.Hour).UnixMilli(),
		"updatedAtMs":    tsFull.UnixMilli(),
		"isArchived":     false,
		"origin":         "desktop",
	}, testCursorLine("user", "<timestamp>Wednesday, Dec 16, 2026, 11:48 PM (UTC-5)</timestamp>\n<user_query>\nfirst grok prompt\n</user_query>"),
		testCursorLine("assistant", "grok reply"))

	subDir := filepath.Join(gRoot, "projects", "unused-slug", "agent-transcripts", idFull, "subagents", idSub)
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, idSub+".jsonl"), []byte(testCursorLine("user", "subagent prompt")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(subDir), idSub+".jsonl"), []byte(testCursorLine("user", "subagent flat")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	toolResultUser, _ := json.Marshal(map[string]any{
		"role": "user",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "tool output should not be title"},
			},
		},
	})
	mixedUser, _ := json.Marshal(map[string]any{
		"role": "user",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "t2", "content": "another tool result"},
				map[string]any{"type": "text", "text": "<user_info>OS: linux</user_info>\n<timestamp>Wednesday, Dec 16, 2026, 11:48 PM (UTC-5)</timestamp>\n<user_query>\nReal user question\n</user_query>"},
			},
		},
	})
	testWriteGrokSession(t, gRoot, realSlug, idFallback, map[string]any{
		"schemaVersion":  1,
		"sessionId":      idFallback,
		"workspacePaths": []string{},
		"updatedAtMs":    tsFallback.UnixMilli(),
		"isArchived":     false,
	}, string(toolResultUser), string(mixedUser), testCursorLine("assistant", "done"))

	testWriteGrokSession(t, gRoot, "definitely-nonexistent-slug-xyz", idNoCwd, map[string]any{
		"schemaVersion":  1,
		"sessionId":      idNoCwd,
		"title":          "No Cwd Session",
		"workspacePaths": []string{},
		"updatedAtMs":    tsNoCwd.UnixMilli(),
		"isArchived":     false,
	}, testCursorLine("user", "hello"))

	testWriteGrokSession(t, gRoot, "unused-slug", idArchived, map[string]any{
		"schemaVersion":  1,
		"sessionId":      idArchived,
		"title":          "Archived Session",
		"workspacePaths": []string{"/work/archived"},
		"updatedAtMs":    now.Add(-5 * time.Minute).UnixMilli(),
		"isArchived":     true,
	}, testCursorLine("user", "archived"))

	var store HistoryStore
	chats := store.Chats(home)
	rows := make(map[string]proto.Session, len(chats))
	for _, ch := range chats {
		rows[ch.ID] = Row(ch)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 unarchived main grok sessions (no subagents, no archived), got %d: %+v", len(rows), rows)
	}

	rFull, ok := rows[EGrokIDPrefix+idFull]
	if !ok {
		t.Fatalf("missing grok-%s: %+v", idFull, rows)
	}
	if rFull.Title != "Grok Desktop Title" || rFull.Cwd != "/work/grok-app" || !rFull.UpdatedAt.Equal(tsFull) ||
		rFull.Agent != "cursor" || rFull.Capabilities == nil || !rFull.Capabilities.Read || rFull.Capabilities.Send {
		t.Fatalf("full grok row mismatch: %+v caps=%+v", rFull, rFull.Capabilities)
	}

	rFB, ok := rows[EGrokIDPrefix+idFallback]
	if !ok || rFB.Title != "Real user question" || rFB.Cwd != realProj {
		t.Fatalf("fallback row = %+v (ok=%v), want title='Real user question' cwd=%q", rFB, ok, realProj)
	}

	rNoCwd, ok := rows[EGrokIDPrefix+idNoCwd]
	if !ok || rNoCwd.Cwd != "" {
		t.Fatalf("no-cwd row = %+v (ok=%v), want empty cwd", rNoCwd, ok)
	}

	if _, hasSub := rows[EGrokIDPrefix+idSub]; hasSub {
		t.Fatal("subagent transcript must not be listed as a main session")
	}
	if _, hasArch := rows[EGrokIDPrefix+idArchived]; hasArch {
		t.Fatal("archived grok session must be excluded")
	}

	if !IsHistoryID(EGrokIDPrefix + idFallback) {
		t.Fatal("IsHistoryID should return true for grok-<uuid>")
	}
	ch, ok := store.Chat(home, EGrokIDPrefix+idFallback)
	if !ok {
		t.Fatal("HistoryStore.Chat missed grok fallback session")
	}
	snap, err := store.SnapshotAt(ch.ID, ch.ID, ch.Path)
	if err != nil {
		t.Fatalf("SnapshotAt(grok): %v", err)
	}
	page := ItemsOf(snap, json.RawMessage(`{"limit":10}`))
	items := page["items"].([]proto.Item)
	if len(items) != 2 || items[0].Role != "user" || items[0].Text != "Real user question" || items[1].Role != "assistant" || items[1].Text != "done" {
		t.Fatalf("grok items = %+v", items)
	}
}

func TestGrokHistoryDedupAcrossRoots(t *testing.T) {
	home := t.TempDir()
	cRoot := filepath.Join(home, ".cursor")
	gRoot := filepath.Join(t.TempDir(), "grok-daemon")
	t.Setenv("PERSONA_CURSOR_HOME", cRoot)
	t.Setenv("PERSONA_GROK_HOME", gRoot)

	const (
		sharedUUID = "7925825c-1111-4111-8111-111111111111"
		legacyOnly = "7925825c-2222-4222-8222-222222222222"
		grokOnly   = "7925825c-3333-4333-8333-333333333333"
	)

	now := time.Now().Truncate(time.Millisecond)
	testWriteCursorChat(t, cRoot, sharedUUID, map[string]any{"cwd": "/legacy/shared", "hasConversation": true, "title": "Legacy Shared"},
		testCursorLine("user", "old prompt"))
	testWriteGrokSession(t, gRoot, "shared-slug", sharedUUID, map[string]any{
		"schemaVersion":  1,
		"sessionId":      sharedUUID,
		"title":          "Grok Shared",
		"workspacePaths": []string{"/grok/shared"},
		"updatedAtMs":    now.Add(-2 * time.Minute).UnixMilli(),
		"isArchived":     false,
	}, testCursorLine("user", "new prompt"))

	testWriteCursorChat(t, cRoot, legacyOnly, map[string]any{"cwd": "/legacy/only", "hasConversation": true, "title": "Legacy Only"},
		testCursorLine("user", "legacy prompt"))
	testWriteGrokSession(t, gRoot, "grok-only", grokOnly, map[string]any{
		"schemaVersion":  1,
		"sessionId":      grokOnly,
		"title":          "Grok Only",
		"workspacePaths": []string{"/grok/only"},
		"updatedAtMs":    now.Add(-time.Minute).UnixMilli(),
		"isArchived":     false,
	}, testCursorLine("user", "grok prompt"))

	var store HistoryStore
	rows := map[string]proto.Session{}
	for _, ch := range store.Chats(home) {
		rows[ch.ID] = Row(ch)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 deduplicated rows, got %d: %+v", len(rows), rows)
	}
	if _, hasOld := rows[IDPrefix+sharedUUID]; hasOld {
		t.Fatal("legacy cursor-cli row must be dropped when Grok has the same native UUID")
	}
	shared, ok := rows[EGrokIDPrefix+sharedUUID]
	if !ok || shared.Title != "Grok Shared" || shared.Cwd != "/grok/shared" {
		t.Fatalf("grok row must win for shared UUID: %+v", shared)
	}
	if _, ok := rows[IDPrefix+legacyOnly]; !ok {
		t.Fatal("legacy-only session should remain with cursor-cli- prefix")
	}
	if _, ok := rows[EGrokIDPrefix+grokOnly]; !ok {
		t.Fatal("grok-only session should appear with grok- prefix")
	}
}

func TestGrokHistoryWindowAndMaxTruncation(t *testing.T) {
	home := t.TempDir()
	cRoot := filepath.Join(home, ".cursor")
	gRoot := filepath.Join(t.TempDir(), "grok-daemon")
	t.Setenv("PERSONA_CURSOR_HOME", cRoot)
	t.Setenv("PERSONA_GROK_HOME", gRoot)

	now := time.Now().Truncate(time.Millisecond)
	for i := 0; i < 50; i++ {
		uid := fmt.Sprintf("10000000-0000-4000-8000-%012d", i)
		ts := now.Add(-time.Duration(i*2) * time.Minute)
		testWriteGrokSession(t, gRoot, "bulk-grok", uid, map[string]any{
			"schemaVersion":  1,
			"sessionId":      uid,
			"title":          fmt.Sprintf("grok-%02d", i),
			"workspacePaths": []string{"/work/bulk"},
			"updatedAtMs":    ts.UnixMilli(),
			"isArchived":     false,
		}, testCursorLine("user", "hi"))
	}
	for i := 0; i < 45; i++ {
		uid := fmt.Sprintf("20000000-0000-4000-8000-%012d", i)
		p := testWriteCursorChat(t, cRoot, uid, map[string]any{
			"cwd": "/work/legacy", "hasConversation": true, "title": fmt.Sprintf("legacy-%02d", i),
		}, testCursorLine("user", "hi"))
		ts := now.Add(-time.Duration(i*2+1) * time.Minute)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	const oldGrok = "30000000-0000-4000-8000-000000000001"
	testWriteGrokSession(t, gRoot, "old-grok", oldGrok, map[string]any{
		"schemaVersion":  1,
		"sessionId":      oldGrok,
		"title":          "Too Old Grok",
		"workspacePaths": []string{"/work/old"},
		"updatedAtMs":    now.Add(-(RecentDays + 2) * 24 * time.Hour).UnixMilli(),
		"isArchived":     false,
	}, testCursorLine("user", "ancient"))

	var store HistoryStore
	since := time.Now().Add(-RecentDays * 24 * time.Hour)
	var list []proto.Session
	for _, ch := range store.Chats(home) {
		if len(list) >= RecentMax || ch.Modified.Before(since) {
			break
		}
		list = append(list, Row(ch))
	}
	if len(list) != RecentMax {
		t.Fatalf("expected %d rows (truncated), got %d", RecentMax, len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i].UpdatedAt.After(list[i-1].UpdatedAt) {
			t.Fatalf("rows not sorted descending at %d: %v > %v", i, list[i].UpdatedAt, list[i-1].UpdatedAt)
		}
	}
	if list[0].SessionID != EGrokIDPrefix+"10000000-0000-4000-8000-000000000000" {
		t.Fatalf("newest row = %s, want grok-10000000-...-000000000000", list[0].SessionID)
	}
	if list[1].SessionID != IDPrefix+"20000000-0000-4000-8000-000000000000" {
		t.Fatalf("second newest row = %s, want cursor-cli-20000000-...-000000000000", list[1].SessionID)
	}
	for _, r := range list {
		if r.SessionID == EGrokIDPrefix+oldGrok {
			t.Fatal("session older than 7 days must be filtered out of live list")
		}
	}
}
