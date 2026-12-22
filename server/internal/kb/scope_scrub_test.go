package kb

import (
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
		"- 2026-12-20 10:15 · 公司圈 · SECRET_AUTHOR · SECRET_MOMENT_BODY",
		"- 2026-12-20 10:20 · Moments · SECRET_AUTHOR2 · SECRET_MOMENT_BODY2",
		"UNPARSEABLE FREEFORM LINE WITH SECRET_RAW_LINE",
		"- bad-date · src · body",
		"- 2026-12-20 10:25 · only-two-parts",
	}, "\n")
	got := ScrubGuestLogText(raw)
	for _, want := range []string{
		"- 2026-12-20 10:00 · Shipped release v2",
		"- 2026-12-20 10:05 · Confirmed rollout",
		"- 2026-12-20 10:10 · 结论：Done",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing scrubbed line %q in:\n%s", want, got)
		}
	}
	for _, secret := range []string{
		"SECRET_PRIVATE_CHAT", "SECRET_RECORDING_TITLE", "SECRET_TODO_TITLE",
		"SECRET_AUTHOR", "SECRET_MOMENT_BODY", "SECRET_RAW_LINE", "only-two-parts", "bad-date",
	} {
		if strings.Contains(got, secret) {
			t.Fatalf("leaked %q in scrubbed log:\n%s", secret, got)
		}
	}
}
