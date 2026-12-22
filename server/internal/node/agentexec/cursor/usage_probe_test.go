package cursor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestCollectCLIUsageDebounceBackoffAndManual(t *testing.T) {
	t.Setenv("PERSONA_CURSOR_HOME", "")
	home := t.TempDir()
	cursorDir := filepath.Join(home, ".cursor")
	if err := os.MkdirAll(cursorDir, 0o700); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	origBin := cursorUsageFindBin
	origAbout := cursorUsageAboutRun
	origPTY := cursorUsagePTYRun
	origNow := cursorUsageNow
	t.Cleanup(func() {
		cursorUsageFindBin = origBin
		cursorUsageAboutRun = origAbout
		cursorUsagePTYRun = origPTY
		cursorUsageNow = origNow
	})

	cursorUsageNow = func() time.Time { return now }
	cursorUsageFindBin = func() string { return "/usr/local/bin/cursor-agent" }

	aboutCalls := 0
	ptyCalls := 0
	var ptyErr error
	panelOut := []byte(`
 Usage • Ultra                                      Resets Jan 11
 Category        Current             Usage
 Included        41% used            ████████░░░░░░░░
   Auto          33% used            ██████░░░░░░░░░░
   API           100% used           ████████████████
 On-Demand       Disabled            ————————————————
 Esc to close
`)
	cursorUsageAboutRun = func(_ context.Context, _ string, _ []string) ([]byte, error) {
		aboutCalls++
		return []byte(`{"cliVersion":"2026.11.17","subscriptionTier":"Ultra","userEmail":"me@example.com"}`), nil
	}
	cursorUsagePTYRun = func(_ context.Context, _ string, _ []string) ([]byte, error) {
		ptyCalls++
		if ptyErr != nil {
			return nil, ptyErr
		}
		return panelOut, nil
	}

	env := UsageProbeEnv{home: home}

	// 1. First poll runs once and populates Cursor Ultra + opaque SHA-256 AccountKey.
	found := map[string]proto.UsageNodeAccount{}
	probe, ran := CollectCLIUsage(context.Background(), env, UsageProbe{}, found, false)
	if !ran || !probe.seen || !probe.hasWindows || aboutCalls != 1 || ptyCalls != 1 {
		t.Fatalf("first poll: ran=%v probe=%+v about=%d pty=%d", ran, probe, aboutCalls, ptyCalls)
	}
	wantKey := usagequota.CursorAccountKey("me@example.com")
	wantSource := usagequota.CursorUsagePrefix + wantKey[:16]
	acct, ok := found[wantSource]
	if !ok {
		t.Fatalf("missing source %q in %+v", wantSource, found)
	}
	if acct.Provider != "cursor" || acct.Name != "Cursor Ultra" || acct.Plan != "Ultra" || acct.AccountLabel != "me@example.com" || acct.AccountKey != wantKey {
		t.Fatalf("unexpected cursor account: %+v", acct)
	}
	if len(acct.Windows) != 3 {
		t.Fatalf("expected 3 windows, got %+v", acct.Windows)
	}

	// 2. Idle machine after 10 minutes must NOT re-probe.
	now = now.Add(10 * time.Minute)
	found2 := map[string]proto.UsageNodeAccount{}
	_, ran = CollectCLIUsage(context.Background(), env, probe, found2, false)
	if ran || ptyCalls != 1 {
		t.Fatalf("idle machine should not re-probe: ran=%v pty=%d", ran, ptyCalls)
	}

	// 3. Touch nested chats/<hash>/<session>/store.db-wal while keeping parent dirs older than probe.At.
	nestedSession := filepath.Join(cursorDir, "chats", "hash-a", "sess-1")
	if err := os.MkdirAll(nestedSession, 0o700); err != nil {
		t.Fatal(err)
	}
	walFile := filepath.Join(nestedSession, "store.db-wal")
	if err := os.WriteFile(walFile, []byte("wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := probe.at.Add(-2 * time.Hour)
	activeTime := now.Add(-1 * time.Minute)
	_ = os.Chtimes(walFile, activeTime, activeTime)
	_ = os.Chtimes(nestedSession, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(cursorDir, "chats", "hash-a"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(cursorDir, "chats"), oldTime, oldTime)

	found3 := map[string]proto.UsageNodeAccount{}
	probe3, ran := CollectCLIUsage(context.Background(), env, probe, found3, false)
	if !ran || ptyCalls != 2 || !probe3.hasWindows {
		t.Fatalf("active machine with nested WAL write should re-probe: ran=%v pty=%d probe=%+v", ran, ptyCalls, probe3)
	}

	// 4. Failed probe backs off for 30 minutes even when active.
	now = now.Add(6 * time.Minute)
	activeTime = now.Add(-30 * time.Second)
	_ = os.Chtimes(walFile, activeTime, activeTime)
	ptyErr = errors.New("pty timeout")
	found4 := map[string]proto.UsageNodeAccount{}
	probe4, ran := CollectCLIUsage(context.Background(), env, probe3, found4, false)
	if !ran || probe4.hasWindows || ptyCalls != 3 || len(found4) != 0 {
		t.Fatalf("failed probe: ran=%v probe=%+v pty=%d found=%+v", ran, probe4, ptyCalls, found4)
	}

	// 20 minutes later while still active -> suppressed by 30m backoff.
	now = now.Add(20 * time.Minute)
	activeTime = now.Add(-30 * time.Second)
	_ = os.Chtimes(walFile, activeTime, activeTime)
	if _, ran := CollectCLIUsage(context.Background(), env, probe4, map[string]proto.UsageNodeAccount{}, false); ran {
		t.Fatal("failed probe should back off for 30m even while active")
	}

	// 5. Manual refresh bypasses 30m backoff immediately.
	ptyErr = nil
	found5 := map[string]proto.UsageNodeAccount{}
	probe5, ran := CollectCLIUsage(context.Background(), env, probe4, found5, true)
	if !ran || !probe5.hasWindows || ptyCalls != 4 || len(found5) != 1 {
		t.Fatalf("manual refresh should bypass backoff: ran=%v probe=%+v pty=%d", ran, probe5, ptyCalls)
	}
}

func TestCollectCLIUsageHonorsPersonaCursorHomeAndNestedActivity(t *testing.T) {
	homeWithoutCursor := t.TempDir()
	customCursorHome := filepath.Join(t.TempDir(), "custom-cursor")
	if err := os.MkdirAll(customCursorHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PERSONA_CURSOR_HOME", customCursorHome)

	now := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	origBin := cursorUsageFindBin
	origAbout := cursorUsageAboutRun
	origPTY := cursorUsagePTYRun
	origNow := cursorUsageNow
	t.Cleanup(func() {
		cursorUsageFindBin = origBin
		cursorUsageAboutRun = origAbout
		cursorUsagePTYRun = origPTY
		cursorUsageNow = origNow
	})

	cursorUsageNow = func() time.Time { return now }
	cursorUsageFindBin = func() string { return "/usr/local/bin/cursor-agent" }

	calls := 0
	cursorUsageAboutRun = func(_ context.Context, _ string, _ []string) ([]byte, error) {
		return []byte(`{"subscriptionTier":"Pro","userEmail":"me@example.com"}`), nil
	}
	cursorUsagePTYRun = func(_ context.Context, _ string, _ []string) ([]byte, error) {
		calls++
		return []byte("Usage • Pro   Resets Jan 11\nIncluded 20% used\n"), nil
	}

	// homeWithoutCursor has no ~/.cursor, yet PERSONA_CURSOR_HOME enables probing.
	env := UsageProbeEnv{home: homeWithoutCursor}
	probe, ran := CollectCLIUsage(context.Background(), env, UsageProbe{}, map[string]proto.UsageNodeAccount{}, false)
	if !ran || !probe.hasWindows || calls != 1 {
		t.Fatalf("expected PERSONA_CURSOR_HOME to enable probe: ran=%v probe=%+v calls=%d", ran, probe, calls)
	}

	// Verify nested projects/<slug>/agent-transcripts/<uuid>.jsonl triggers activity even when
	// parent directory mtimes remain older than probe.at.
	now = now.Add(6 * time.Minute)
	transcriptsDir := filepath.Join(customCursorHome, "projects", "demo-slug", "agent-transcripts")
	if err := os.MkdirAll(transcriptsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	transcriptFile := filepath.Join(transcriptsDir, "12345678-1234-1234-1234-1234567890ab.jsonl")
	if err := os.WriteFile(transcriptFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := probe.at.Add(-1 * time.Hour)
	activeTime := now.Add(-30 * time.Second)
	_ = os.Chtimes(transcriptFile, activeTime, activeTime)
	_ = os.Chtimes(transcriptsDir, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(customCursorHome, "projects", "demo-slug"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(customCursorHome, "projects"), oldTime, oldTime)

	if _, ran := CollectCLIUsage(context.Background(), env, probe, map[string]proto.UsageNodeAccount{}, false); !ran || calls != 2 {
		t.Fatalf("expected nested transcript write under PERSONA_CURSOR_HOME to trigger re-probe: ran=%v calls=%d", ran, calls)
	}
}
