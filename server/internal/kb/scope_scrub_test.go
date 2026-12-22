package kb

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSearchExtraDirNoticeMeetingRoomVsGroupScope(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutProject(&Project{Slug: "a", Name: "A", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSummary(KindProject, "a", "needle\n"); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	prevProbe, prevBudget := probeExtraDir, extraDirProbeBudget
	probeExtraDir, extraDirProbeBudget = func(string) error { <-release; return nil }, 50*time.Millisecond
	t.Cleanup(func() {
		close(release)
		probeExtraDir, extraDirProbeBudget = prevProbe, prevBudget
	})
	e := &Engine{Store: st, ExtraDirs: []string{"/dev/shm/kb-hung-extra-dir"}}
	roomSkip := func(rel string) bool {
		top, _, _ := strings.Cut(strings.TrimPrefix(rel, "/"), "/")
		return top != KindProject && top != KindDoc
	}
	roomOut, _, _, _, _ := e.SearchCoverage("needle", "", false, 10, roomSkip)
	if !strings.Contains(roomOut, "did not answer") {
		t.Fatalf("meeting-room SearchCoverage lost extra-dir notice: %s", roomOut)
	}
	groupOut, _, _, _, _ := e.SearchCoverageScoped("needle", "", false, 10, roomSkip, nil)
	if strings.Contains(groupOut, "did not answer") {
		t.Fatalf("group SearchCoverageScoped probed extra dirs: %s", groupOut)
	}
}

func TestScrubGuestLogLineAndText(t *testing.T) {
	raw := strings.Join([]string{
		"# Timeline",
		"- 2026-12-20 10:00 · SECRET_PRIVATE_CHAT · Shipped release v2",
		"- 2026-12-20 10:05 · 录音 · SECRET_RECORDING_TITLE · Confirmed rollout",
		"- 2026-12-20 10:10 · 待办 · SECRET_TODO_TITLE · 结论：Done",
		"- 2026-12-20 10:12 · Agent · SECRET_SESSION_TITLE · secret-mac-host · Agent update text",
		"- 2026-12-20 10:13 · Alice · SECRET_CHAT_PART2 · Chat body dropped",
		"- 2026-12-20 10:14 · 录音 · 1:1 · SECRET_REC_PART2 · Recording body dropped",
		"- 2026-12-20 10:15 · 公司圈 · SECRET_AUTHOR · SECRET_MOMENT_BODY",
		"- 2026-12-20 10:20 · Moments · SECRET_AUTHOR2 · SECRET_MOMENT_BODY2",
		"- 2026-12-20 10:21 · Persona · 合并了项目「SECRET_MERGED_PROJ」（手动合并）",
		"- 2026-12-20 10:22 · Persona · 拆开了项目「SECRET_SPLIT_PROJ」",
		"- 2026-12-20 10:23 · Persona · Ordinary persona note",
		"UNPARSEABLE FREEFORM LINE WITH SECRET_RAW_LINE",
		"- bad-date · src · body",
		"- 2026-12-20 10:25 · only-two-parts",
	}, "\n")
	got := ScrubGuestLogText(raw)
	for _, want := range []string{
		"- 2026-12-20 10:00 · Shipped release v2",
		"- 2026-12-20 10:05 · Confirmed rollout",
		"- 2026-12-20 10:10 · 结论：Done",
		"- 2026-12-20 10:12 · Agent update text",
		"- 2026-12-20 10:23 · Ordinary persona note",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing scrubbed line %q in:\n%s", want, got)
		}
	}
	for _, secret := range []string{
		"SECRET_PRIVATE_CHAT", "SECRET_RECORDING_TITLE", "SECRET_TODO_TITLE",
		"SECRET_SESSION_TITLE", "secret-mac-host",
		"SECRET_CHAT_PART2", "SECRET_REC_PART2",
		"SECRET_AUTHOR", "SECRET_MOMENT_BODY",
		"SECRET_MERGED_PROJ", "SECRET_SPLIT_PROJ",
		"SECRET_RAW_LINE", "only-two-parts", "bad-date",
	} {
		if strings.Contains(got, secret) {
			t.Fatalf("leaked %q in scrubbed log:\n%s", secret, got)
		}
	}
}

func TestLogSourcePartSanitizesWriterNames(t *testing.T) {
	if got := LogSourcePart("Alice · SECRET salary\nline"); got != "Alice SECRET salary line" || strings.Contains(got, logSep) {
		t.Fatalf("LogSourcePart = %q", got)
	}
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{Store: st}
	if err := st.PutProject(&Project{Slug: "alpha", Name: "Alpha", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	// Real chat writer (projects.go:462 via evolveProject).
	chat := &Chat{ID: "c1", Source: "lark", SourceID: "s1", Name: "Alice · SECRET_CHAT_NAME"}
	ts := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	e.evolveProject("Alpha", "short", nil, "", chat, true, "VISIBLE_CHAT_UPDATE", ts, ts)
	lines := st.Log("alpha", 10)
	if len(lines) != 1 || strings.Count(lines[0], logSep) != 2 {
		t.Fatalf("chat writer wrote malformed log line: %q", lines)
	}
	clean, ok := ScrubGuestLogLine(lines[0])
	if !ok || !strings.Contains(clean, "VISIBLE_CHAT_UPDATE") || strings.Contains(clean, "SECRET_CHAT_NAME") {
		t.Fatalf("scrubbed chat writer line = (%q, %v)", clean, ok)
	}

	// Real recording writer (recordings_summary.go:214 via SummarizeRecordings) with " · " in the recording title.
	m := &captureModel{reply: `{"title":"1:1 · SECRET_REC_SUFFIX","summary":"## What\nSync","one_line":"Sync","importance":"P2","relevance":50,"projects":[{"name":"Alpha","update":"VISIBLE_REC_UPDATE"}]}`}
	e2 := goldenEngine(t, m)
	if err := e2.Store.PutProject(&Project{Slug: "alpha", Name: "Alpha", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, goldenZone)
	putRecording(t, e2, "11111111-1111-4111-8111-111111111111", recUpload(1, now.Add(-time.Hour), true, "Discussed alpha launch."), now)
	if n := e2.SummarizeRecordings(context.Background(), 1); n != 1 {
		t.Fatalf("SummarizeRecordings = %d, want 1", n)
	}
	recLines := e2.Store.Log("alpha", 10)
	if len(recLines) != 1 || strings.Count(recLines[0], logSep) != 3 {
		t.Fatalf("recording writer wrote malformed log line: %q", recLines)
	}
	recClean, recOK := ScrubGuestLogLine(recLines[0])
	if !recOK || !strings.Contains(recClean, "VISIBLE_REC_UPDATE") || strings.Contains(recClean, "SECRET_REC_SUFFIX") {
		t.Fatalf("scrubbed recording writer line = (%q, %v)", recClean, recOK)
	}
}

func TestProjectTreeOfFilteredHidesGrandparentWhenDirectParentHidden(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*Project{
		{Slug: "grand", Name: "Grand", Status: "active"},
		{Slug: "mid-secret", Name: "Mid Secret", Status: "active", Parent: "grand"},
		{Slug: "leaf", Name: "Leaf", Status: "active", Parent: "mid-secret"},
	} {
		if err := st.PutProject(p); err != nil {
			t.Fatal(err)
		}
	}
	e := &Engine{Store: st}
	hidden := func(kind, id string) bool { return id == "mid-secret" }
	tree, ok := e.ProjectTreeOfFiltered("leaf", hidden)
	if !ok {
		t.Fatal("ProjectTreeOfFiltered returned false")
	}
	if tree.Parent != nil || len(tree.Ancestors) != 0 || tree.Depth != 1 {
		t.Fatalf("hidden direct parent promoted grandparent: %+v", tree)
	}
}

func TestForgetSourceRemovesSanitizedChatTimelineLines(t *testing.T) {
	// Live and trashed projects, covering ordinary, double-spaced, full-width, NBSP,
	// leading/trailing-spaced, and separator-bearing chat names via the real Ingest + evolveProject path.
	for _, trashed := range []bool{false, true} {
		for _, name := range []string{
			"Release plan",
			"Release  plan (Q1)",
			"项目\u3000沟通群",
			"Team\u00a0Chat",
			"  Trimmed Chat  ",
			"Alice · Private Sync",
		} {
			e := testEngine(t, nil)
			st, ctx, now := e.Store, context.Background(), time.Now()
			if _, err := e.Ingest(ctx, named("subs"), SourceChat{ID: "t1", Name: name, Kind: "group"}, []SourceMessage{
				{ID: "m1", Text: "hello", At: now, SenderID: "u", SenderName: "U"},
			}); err != nil {
				t.Fatal(err)
			}
			c, ok := st.Chat(ChatID("subs", "t1"))
			if !ok || c.Name != name {
				t.Fatalf("control: chat %+v", c)
			}
			slug := e.evolveProject("Alpha", "short", nil, "", c, !trashed, "FORGET_PRIVATE_WORDS", now, now)
			if trashed {
				if _, err := e.DeleteProject(slug, now); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := e.ForgetSource("subs"); err != nil {
				t.Fatal(err)
			}
			if trashed {
				if left := st.trashedProjects(); len(left) != 0 {
					t.Errorf("name %q: trashed project still holds the forgotten chat's line", name)
				}
			} else if got := st.Log(slug, 9); len(got) != 0 {
				t.Errorf("name %q: still in timeline: %q", name, got)
			}
		}
	}

	// Surviving chat from another connector sharing the same sanitized name protects the shared timeline lines.
	e := testEngine(t, nil)
	st, ctx, now := e.Store, context.Background(), time.Now()
	if _, err := e.Ingest(ctx, named("subs"), SourceChat{ID: "t1", Name: "Release  plan", Kind: "group"}, []SourceMessage{
		{ID: "m1", Text: "from subs", At: now, SenderID: "u", SenderName: "U"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Ingest(ctx, named("other"), SourceChat{ID: "t2", Name: "Release plan", Kind: "group"}, []SourceMessage{
		{ID: "m2", Text: "from other", At: now, SenderID: "u", SenderName: "U"},
	}); err != nil {
		t.Fatal(err)
	}
	otherChat, ok := st.Chat(ChatID("other", "t2"))
	if !ok {
		t.Fatal("missing surviving chat")
	}
	slug := e.evolveProject("Shared", "short", nil, "", otherChat, true, "KEEP_SHARED_LINE", now, now)
	if _, err := e.ForgetSource("subs"); err != nil {
		t.Fatal(err)
	}
	if got := st.Log(slug, 9); len(got) != 1 || !strings.Contains(got[0], "KEEP_SHARED_LINE") {
		t.Fatalf("forgetting subs removed surviving chat's shared-name timeline line: %q", got)
	}
}
