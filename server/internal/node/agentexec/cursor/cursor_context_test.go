package cursor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestPreCompactStoreParsePersistReloadAndCompactionCount(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run", PreCompactSnapshotsFile)
	conv := "d347d7ba-2fc0-455e-b4b4-cc1af2b96f96"

	// Non-preCompact events still parse as non-PreCompact (node rejects them when pane is empty).
	stopIn, ok := ParseHookInput(json.RawMessage(`{"event":"stop","conversation":"` + conv + `"}`))
	if !ok || stopIn.IsPreCompact() {
		t.Fatalf("stop hook parse = (%+v, %v), want non-PreCompact ok=true", stopIn, ok)
	}

	// PascalCase PreCompact payload parses, records, and persists.
	payload := `{"event":"PreCompact","conversation":"` + conv + `","trigger":"auto","context_usage_percent":90.2,` +
		`"context_tokens":180400,"context_window_size":200000,"message_count":40,"messages_to_compact":28,"is_first_compaction":true}`
	in, ok := ParseHookInput(json.RawMessage(payload))
	if !ok || !in.IsPreCompact() {
		t.Fatalf("PreCompact parse = (%+v, %v), want IsPreCompact=true", in, ok)
	}
	var store PreCompactStore
	snap := store.Record(path, in.Conversation(), in.PreCompactReport(), time.Now(), nil)
	if snap.trigger != "auto" || snap.contextTokens != 180400 || snap.contextWindowSize != 200000 ||
		snap.messageCount != 40 || snap.messagesToCompact != 28 || !snap.isFirstCompaction || snap.compactions != 1 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Fresh store reloads persisted snapshot from disk.
	var store2 PreCompactStore
	reloaded, ok := store2.Get(path, conv)
	if !ok || reloaded.contextTokens != 180400 || reloaded.contextWindowSize != 200000 || reloaded.compactions != 1 {
		t.Fatalf("reloaded snapshot = %+v (ok=%v)", reloaded, ok)
	}

	// Second compaction increments count and preserves history.
	payload2 := `{"event":"preCompact","conversation":"` + conv + `","trigger":"manual","context_tokens":175000,"context_window_size":200000,"is_first_compaction":false}`
	in2, ok := ParseHookInput(json.RawMessage(payload2))
	if !ok || !in2.IsPreCompact() {
		t.Fatalf("second preCompact parse failed")
	}
	snap2 := store2.Record(path, in2.Conversation(), in2.PreCompactReport(), time.Now(), nil)
	if snap2.compactions != 2 || snap2.trigger != "manual" || snap2.isFirstCompaction {
		t.Fatalf("second snapshot = %+v", snap2)
	}

	// LookupPreCompactSessionInfo populates context_tokens, compactions, and last_compaction.
	info := LookupPreCompactSessionInfo(&proto.Session{SessionID: IDPrefix + conv, ContextTokens: 150000}, path, &store2)
	if info.ContextTokens() != 150000 || info.Compactions() != 2 || !info.ClearUsageUnknown() {
		t.Fatalf("LookupPreCompactSessionInfo = %+v", info)
	}
	if info.LastCompaction() == nil {
		t.Fatalf("missing last_compaction in info: %+v", info)
	}
	rawLast, err := json.Marshal(info.LastCompaction())
	if err != nil {
		t.Fatalf("marshal LastCompaction: %v", err)
	}
	var lastWire struct {
		Trigger           string `json:"trigger"`
		ContextTokens     int    `json:"context_tokens"`
		ContextWindowSize int    `json:"context_window_size"`
		IsFirstCompaction bool   `json:"is_first_compaction"`
	}
	if err := json.Unmarshal(rawLast, &lastWire); err != nil {
		t.Fatalf("unmarshal LastCompaction: %v", err)
	}
	if lastWire.Trigger != "manual" || lastWire.ContextTokens != 175000 || lastWire.ContextWindowSize != 200000 || lastWire.IsFirstCompaction {
		t.Fatalf("LastCompaction JSON = %s", string(rawLast))
	}
}

func TestCursorContextConcurrentAccess(t *testing.T) {
	if proto.ContextNearlyFullShare != 0.85 {
		t.Fatalf("ContextNearlyFullShare = %v, want 0.85", proto.ContextNearlyFullShare)
	}
	if ContextWarnShare != 0.75 {
		t.Fatalf("ContextWarnShare = %v, want 0.75", ContextWarnShare)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "run", PreCompactSnapshotsFile)
	conv := "55555555-6666-4777-8888-999999999999"
	var store PreCompactStore

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload := `{"event":"preCompact","conversation":"` + conv + `","trigger":"auto","context_tokens":180000,"context_window_size":200000}`
			if in, ok := ParseHookInput(json.RawMessage(payload)); ok {
				store.Record(path, in.Conversation(), in.PreCompactReport(), time.Now(), nil)
			}
			_, _ = store.Get(path, conv)
			store.SetCalibration(path, conv, 1.25)
		}(i)
	}
	wg.Wait()

	snap, ok := store.Get(path, conv)
	if !ok || snap.compactions != 8 {
		t.Fatalf("concurrent compactions = %d (ok=%v), want 8", snap.compactions, ok)
	}
}

func TestCursorContextWindowResolution(t *testing.T) {
	lookup1M := func(string, int, int) int { return 1_000_000 }
	lookupZero := func(string, int, int) int { return 0 }
	if w := ResolveContextWindow(lookup1M, "claude-opus-4-6", "200k", 128_000, 0); w != 128_000 {
		t.Fatalf("preCompact window priority failed: got %d, want 128000", w)
	}
	if w := ResolveContextWindow(nil, "auto", "256k", 0, 0); w != 256_000 {
		t.Fatalf("ACP config window priority failed: got %d, want 256000", w)
	}
	if w := ResolveContextWindow(lookup1M, "claude-opus-4-6", "", 0, 0); w != 1_000_000 {
		t.Fatalf("model lookup priority failed: got %d, want 1000000", w)
	}
	if w := ResolveContextWindow(lookupZero, "auto", "", 0, 0); w != DefaultContextWindow {
		t.Fatalf("default fallback failed: got %d, want %d", w, DefaultContextWindow)
	}
}

func TestCursorHooksIncludesPreCompactPreservesUserAndOptOut(t *testing.T) {
	home := t.TempDir()
	cursorHome := filepath.Join(home, ".cursor")
	if err := os.MkdirAll(cursorHome, 0o755); err != nil {
		t.Fatal(err)
	}
	hooksPath := filepath.Join(cursorHome, "hooks.json")

	// Pre-populate a user-defined preCompact hook that Persona must preserve.
	existing := `{"version":1,"hooks":{"preCompact":[{"command":"/usr/local/bin/my-precompact.sh"}]}}`
	if err := os.WriteFile(hooksPath, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	wanted := HooksWanted("/usr/local/bin/personad", filepath.Join(home, ".persona"), home)
	if _, has := wanted["preCompact"]; !has {
		t.Fatalf("HooksWanted missing preCompact: %v", wanted)
	}
	changed, err := EditHooks(hooksPath, wanted)
	if err != nil || !changed {
		t.Fatalf("EditHooks = (%v, %v), want (true, nil)", changed, err)
	}

	raw, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse hooks.json: %v", err)
	}
	pre := doc.Hooks["preCompact"]
	var sawUser, sawPersona bool
	for _, entry := range pre {
		if entry.Command == "/usr/local/bin/my-precompact.sh" {
			sawUser = true
		}
		if strings.Contains(entry.Command, "--cursor preCompact") {
			sawPersona = true
		}
	}
	if !sawUser || !sawPersona {
		t.Fatalf("preCompact hooks = %+v, want both user hook and Persona hook", pre)
	}
}

func TestCursorACPPreCompactRoutesToLiveSessionCalibratesAndResetsWarning(t *testing.T) {
	if proto.ContextNearlyFullShare != 0.85 {
		t.Fatalf("ContextNearlyFullShare = %v, want 0.85", proto.ContextNearlyFullShare)
	}
	if ContextWarnShare != 0.75 {
		t.Fatalf("ContextWarnShare = %v, want 0.75", ContextWarnShare)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "run", PreCompactSnapshotsFile)
	conv := "a1b2c3d4-e5f6-4789-abcd-ef0123456789"
	sid := IDPrefix + conv
	windowLookup := func(model string, recorded, used int) int {
		if recorded > 0 {
			return recorded
		}
		return 200_000
	}

	bridge := NewBridgeForTest(dir)
	bridge.SetContextWindowLookup(windowLookup)
	s := NewSessionForTest(sid, conv, proto.StatusIdle, false, nil)
	s.SetModelForTest("claude-opus-4-6")
	bridge.SessionsForTest()[sid] = s

	// Below 75% of 200k (~50k tokens): no warning emitted.
	s.MuLockForTest()
	s.AppendItemLockedForTest(proto.Item{Role: "user", Kind: proto.KindText, Text: strings.Repeat("a", 200_000)})
	if _, warned := s.MaybeEmitContextWarningLockedForTest(windowLookup); warned {
		s.MuUnlockForTest()
		t.Fatal("warned below 75% threshold")
	}
	if s.ContextTokensForTest() < 45_000 || s.ContextWindowForTest() != 200_000 {
		s.MuUnlockForTest()
		t.Fatalf("usage = %d / %d", s.ContextTokensForTest(), s.ContextWindowForTest())
	}

	// Push over 75% (~160k / 200k = 80%, still below 85% Claude/Codex share).
	s.AppendItemLockedForTest(proto.Item{Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("b", 440_000)})
	warn1, warned := s.MaybeEmitContextWarningLockedForTest(windowLookup)
	if !warned {
		s.MuUnlockForTest()
		t.Fatalf("expected 75%% early warning at %d/%d", s.ContextTokensForTest(), s.ContextWindowForTest())
	}
	if warn1.Role != "system" || warn1.Kind != proto.KindNotice || !strings.Contains(warn1.Text, "90%") {
		s.MuUnlockForTest()
		t.Fatalf("unexpected warning notice: %+v", warn1)
	}
	// Deduplicated before compaction.
	if _, again := s.MaybeEmitContextWarningLockedForTest(windowLookup); again {
		s.MuUnlockForTest()
		t.Fatal("emitted duplicate 75% warning before compaction")
	}
	s.MuUnlockForTest()

	row := s.RowMapForTest()
	if row["context_tokens"].(int) < 150_000 || row["context_window"].(int) != 200_000 {
		t.Fatalf("rowMap context = %v / %v", row["context_tokens"], row["context_window"])
	}

	// Deliver pane-less PreCompact ground truth (180k / 200k) through PreCompactStore.Record.
	payload := `{"event":"preCompact","conversation":"` + conv + `","trigger":"auto","context_usage_percent":90,` +
		`"context_tokens":180000,"context_window_size":200000,"message_count":20,"messages_to_compact":16,"is_first_compaction":true}`
	in, ok := ParseHookInput(json.RawMessage(payload))
	if !ok || !in.IsPreCompact() {
		t.Fatal("failed to parse preCompact hook input")
	}
	var store PreCompactStore
	store.Record(path, in.Conversation(), in.PreCompactReport(), time.Now(), bridge)

	s.MuLockForTest()
	if s.CompactionsForTest() != 1 {
		s.MuUnlockForTest()
		t.Fatalf("compactions = %d, want 1", s.CompactionsForTest())
	}
	if s.ContextWarnedForTest() {
		s.MuUnlockForTest()
		t.Fatal("contextWarned was not reset after PreCompact")
	}
	if s.CalibrationRatioForTest() <= 1.0 || s.CalibrationRatioForTest() > 1.3 {
		s.MuUnlockForTest()
		t.Fatalf("calibrationRatio = %v, expected ~1.125", s.CalibrationRatioForTest())
	}
	if s.ContextTokensForTest() >= 150_000 {
		s.MuUnlockForTest()
		t.Fatalf("post-compaction contextTokens = %d, expected drop well below 75%%", s.ContextTokensForTest())
	}
	items := s.ItemsForTest()
	lastItem := items[len(items)-1]
	if lastItem.Kind != proto.KindNotice || lastItem.Compact == nil || lastItem.Compact.PreTokens != 180000 || lastItem.Compact.Trigger != "auto" {
		s.MuUnlockForTest()
		t.Fatalf("expected compaction notice item, got %+v", lastItem)
	}

	// After compaction, crossing 75% again triggers a fresh calibrated warning.
	s.AppendItemLockedForTest(proto.Item{Role: "user", Kind: proto.KindText, Text: strings.Repeat("c", 500_000)})
	warn2, warned2 := s.MaybeEmitContextWarningLockedForTest(windowLookup)
	s.MuUnlockForTest()
	if !warned2 || !strings.Contains(warn2.Text, "90%") {
		t.Fatalf("expected fresh warning after compaction reset, got warned=%v item=%+v", warned2, warn2)
	}
}
