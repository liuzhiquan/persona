package cardledger

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// jsonStore keeps settings as JSON bytes so tests exercise the same persistence round-trip as the real store.
type jsonStore struct {
	mu          sync.Mutex
	vals        map[string][]byte
	putErr      error
	batchErr    error
	putCalls    int
	batchHits   int
	beforeBatch func()
}

func newJSONStore() *jsonStore { return &jsonStore{vals: map[string][]byte{}} }

func (s *jsonStore) SetRaw(key string, raw []byte) {
	s.mu.Lock()
	s.vals[key] = append([]byte(nil), raw...)
	s.mu.Unlock()
}

func (s *jsonStore) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	raw, ok := s.vals[key]
	raw = append([]byte(nil), raw...)
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (s *jsonStore) PutSetting(_ context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putCalls++
	if s.putErr != nil {
		return s.putErr
	}
	s.vals[key] = raw
	return nil
}

func (s *jsonStore) PutSettings(_ context.Context, values map[string]any) error {
	encoded := make(map[string][]byte, len(values))
	for key, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		encoded[key] = raw
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batchHits++
	if s.beforeBatch != nil {
		s.beforeBatch()
	}
	if s.batchErr != nil {
		return s.batchErr
	}
	for key, raw := range encoded {
		s.vals[key] = raw
	}
	return nil
}

func devices(n int) *int { return &n }

func rowOf(t *testing.T, l *Ledger, st Store, day, source, owner string) cardpolicy.LedgerCount {
	t.Helper()
	rows, ok := l.CardsOn(context.Background(), st, day, nil)
	if !ok {
		t.Fatal("ledger failed to load")
	}
	for _, r := range rows {
		if r.Source == source && r.Owner == owner {
			return r
		}
	}
	return cardpolicy.LedgerCount{}
}

func TestRecordResultCountsOnlyActualDeviceDispatch(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	l := &Ledger{}

	// Actual dispatch and the old hub compatibility branches (Devices == nil, or a zero-value result).
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_100", assistantwire.NotifyResult{OK: true, Devices: devices(2)}, nil)
	l.RecordResult(ctx, st, now, "notify_scheduled", "owner-b", "ntf_101", assistantwire.NotifyResult{OK: true}, nil)
	l.RecordResult(ctx, st, now, "notify_scheduled", "owner-b", "ntf_101b", assistantwire.NotifyResult{}, nil)
	// Held goes to noteCardHeld, not Pushed.
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_102", assistantwire.NotifyResult{OK: true, Held: true, Reason: "ln_p1_held", Devices: devices(0)}, nil)
	// Every missed/dropped outcome must not inflate Pushed.
	for i, res := range []assistantwire.NotifyResult{
		{OK: true, Devices: devices(0), Reason: "no_device"},
		{OK: true, Devices: devices(0), Reason: "filtered"},
		{OK: true, Devices: devices(0), Kept: 1, Reason: "no_device"},
		{OK: true, Devices: devices(0), Reason: "muted"},
		{OK: true, Devices: devices(0), Reason: "ln_notify_cooldown_10m"},
	} {
		id := "ntf_miss_" + string(rune('a'+i))
		l.RecordResult(ctx, st, now, "notify_user", "owner-a", id, res, nil)
	}
	// Queued is neither pushed nor held until its replay settles.
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_queued", assistantwire.NotifyResult{OK: true, Queued: true}, nil)

	got := rowOf(t, l, st, day, "notify_user", "owner-a")
	if got.N != 1 || got.Held != 1 {
		t.Fatalf("notify_user row = %+v, want N=1 Held=1", got)
	}
	if sched := rowOf(t, l, st, day, "notify_scheduled", "owner-b"); sched.N != 2 || sched.Category != cardpolicy.LedgerCatSubscribed {
		t.Fatalf("notify_scheduled row = %+v, want subscribed N=2", sched)
	}
}

func TestSettleOutboxIsIdempotentAndDistinguishesHeldFromDispatch(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	l := &Ledger{}
	cards := map[string][2]string{
		"ntf_ok":      {"notify_user", "owner-a"},
		"ntf_held":    {"notify_scheduled", "owner-a"},
		"ntf_missed":  {"notify_user", "owner-a"},
		"ntf_unknown": {"notify_user", "owner-a"},
	}
	identity := func(id string) (string, string, bool) {
		c, ok := cards[id]
		return c[0], c[1], ok
	}
	settle := func(l *Ledger, st Store, results ...assistantwire.OutboxNotificationResult) {
		l.SettleOutboxWithCards(ctx, st, now, results, identity, nil)
	}
	entry := func(id string, res assistantwire.NotifyResult) assistantwire.OutboxNotificationResult {
		return assistantwire.OutboxNotificationResult{ID: assistantwire.NotificationID(id), Result: res}
	}

	// Before settlement nothing is counted.
	if r := rowOf(t, l, st, day, "notify_user", "owner-a"); r.N != 0 || r.Held != 0 {
		t.Fatalf("before settlement: %+v, want zero", r)
	}
	// Unknown or unacknowledged replay outcomes leave the card unsettled for the final answer.
	settle(l, st, entry("ntf_unknown", assistantwire.NotifyResult{OK: true, Unknown: true}))
	if r := rowOf(t, l, st, day, "notify_user", "owner-a"); r.N != 0 || r.Held != 0 {
		t.Fatalf("unknown replay counted: %+v", r)
	}

	final := []assistantwire.OutboxNotificationResult{
		entry("ntf_ok", assistantwire.NotifyResult{OK: true, Devices: devices(1)}),
		entry("ntf_held", assistantwire.NotifyResult{OK: true, Held: true, Reason: "ln_p1_held", Devices: devices(0)}),
		entry("ntf_missed", assistantwire.NotifyResult{OK: true, Devices: devices(0), Reason: "no_device"}),
	}
	settle(l, st, final...)
	// Replaying the exact same final outcomes must not double count.
	settle(l, st, final...)

	if r := rowOf(t, l, st, day, "notify_user", "owner-a"); r.N != 1 || r.Held != 0 {
		t.Fatalf("notify_user row = %+v, want one dispatched push", r)
	}
	if r := rowOf(t, l, st, day, "notify_scheduled", "owner-a"); r.N != 0 || r.Held != 1 || r.Category != cardpolicy.LedgerCatSubscribed {
		t.Fatalf("notify_scheduled row = %+v, want one held subscribed notice", r)
	}

	// A restart reads the settled state and never counts a duplicate again.
	restarted := &Ledger{}
	settle(restarted, st, final...)
	if r := rowOf(t, restarted, st, day, "notify_user", "owner-a"); r.N != 1 {
		t.Fatalf("after restart duplicate settle: %+v, want N=1", r)
	}
	// The unknown card still settles once after a restart.
	settle(restarted, st, entry("ntf_unknown", assistantwire.NotifyResult{OK: true, Devices: devices(3)}))
	restarted2 := &Ledger{}
	settle(restarted2, st, entry("ntf_unknown", assistantwire.NotifyResult{OK: true, Devices: devices(3)}))
	if r := rowOf(t, restarted2, st, day, "notify_user", "owner-a"); r.N != 2 {
		t.Fatalf("unknown replay after restart: %+v, want N=2", r)
	}
}

func TestPendingCardSurvivesRestartBeforeReplay(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	seedPending(t, st, now, "ntf_restart", "notify_owner_asked", "owner-a")

	after := &Ledger{}
	after.SettleOutbox(ctx, st, now, []assistantwire.OutboxNotificationResult{{
		ID: "ntf_restart", Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)},
	}}, nil)
	if r := rowOf(t, after, st, day, "notify_owner_asked", "owner-a"); r.N != 1 || r.Category != cardpolicy.LedgerCatSubscribed {
		t.Fatalf("restart replay row = %+v, want subscribed N=1", r)
	}
}

func TestMissedReplayOutcomesClearPendingWithoutCounting(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	l := &Ledger{}
	results := []assistantwire.NotifyResult{
		{OK: true, Devices: devices(0), Reason: "no_device"},
		{OK: true, Devices: devices(0), Reason: "filtered"},
		{OK: true, Devices: devices(0), Kept: 1, Reason: "no_device"},
		{OK: true, Devices: devices(0), Reason: "muted"},
		{OK: true, Devices: devices(0), Reason: "ln_notify_cooldown_10m"},
	}
	for i := range results {
		seedPending(t, st, now, "ntf_miss_"+string(rune('a'+i)), "notify_user", "owner-a")
	}
	for i, res := range results {
		id := "ntf_miss_" + string(rune('a'+i))
		l.SettleOutbox(ctx, st, now, []assistantwire.OutboxNotificationResult{{ID: assistantwire.NotificationID(id), Result: res}}, nil)
	}
	// Settling them again with a delivered outcome must not revive a cleared pending entry.
	for i := range 5 {
		id := "ntf_miss_" + string(rune('a'+i))
		l.SettleOutbox(ctx, st, now, []assistantwire.OutboxNotificationResult{{ID: assistantwire.NotificationID(id), Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)}}}, nil)
	}
	if rows, _ := l.CardsOn(ctx, st, day, nil); len(rows) != 0 {
		t.Fatalf("missed replay outcomes counted rows: %+v", rows)
	}
	if p := storedPending(t, st); len(p) != 0 {
		t.Fatalf("missed replay outcomes left pending entries: %+v", p)
	}
}

func storedPending(t *testing.T, st *jsonStore) map[string]pendingEntry {
	t.Helper()
	st.mu.Lock()
	raw, ok := st.vals[PendingKey]
	st.mu.Unlock()
	if !ok {
		return map[string]pendingEntry{}
	}
	var out map[string]pendingEntry
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("stored pending: %v", err)
	}
	return out
}

func storedDays(t *testing.T, st *jsonStore) map[string][]cardpolicy.LedgerCount {
	t.Helper()
	st.mu.Lock()
	raw, ok := st.vals[DaysKey]
	st.mu.Unlock()
	if !ok {
		return map[string][]cardpolicy.LedgerCount{}
	}
	var out map[string][]cardpolicy.LedgerCount
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("stored days: %v", err)
	}
	return out
}

// A settlement write failure leaves storage and memory unchanged, returns the error, and a retry commits the
// settled ID atomically once without under- or over-counting. A settled ID is never counted again by a repeated
// replay or a direct retry.
func TestSettleOutboxWriteFailureRollsBackAndRetriesAtomically(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	seedPending(t, st, now, "ntf_retry", "notify_scheduled", "owner-a")
	l := &Ledger{}
	res := []assistantwire.OutboxNotificationResult{{
		ID: "ntf_retry", Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)},
	}}
	putsBefore := st.putCalls
	st.mu.Lock()
	st.batchErr = errors.New("settings transaction failed")
	st.mu.Unlock()
	if err := l.SettleOutbox(ctx, st, now, res, nil); err == nil {
		t.Fatal("settlement with failing batch store returned nil, want error")
	}
	if st.putCalls != putsBefore {
		t.Fatalf("failed settlement fell back to sequential PutSetting: calls %d -> %d", putsBefore, st.putCalls)
	}
	if got := rowOf(t, l, st, day, "notify_scheduled", "owner-a"); got.N != 0 || got.Held != 0 {
		t.Fatalf("in-memory row after failed settlement = %+v, want zero", got)
	}
	if rows := storedDays(t, st); len(rows) != 0 {
		t.Fatalf("stored days after failed settlement = %+v, want none", rows)
	}
	if p := storedPending(t, st); len(p) != 1 || p["ntf_retry"].Source != "notify_scheduled" {
		t.Fatalf("stored pending after failed settlement = %+v, want ntf_retry preserved", p)
	}

	st.mu.Lock()
	st.batchErr = nil
	st.mu.Unlock()
	if err := l.SettleOutbox(ctx, st, now, res, nil); err != nil {
		t.Fatalf("retry settlement: %v", err)
	}
	if got := rowOf(t, l, st, day, "notify_scheduled", "owner-a"); got.N != 1 || got.Held != 0 {
		t.Fatalf("row after retry = %+v, want N=1", got)
	}
	if p := storedPending(t, st); len(p) != 0 {
		t.Fatalf("stored pending after retry = %+v, want empty", p)
	}
	batchAfter := st.batchHits
	if err := l.SettleOutbox(ctx, st, now, res, nil); err != nil {
		t.Fatalf("duplicate settlement: %v", err)
	}
	if st.batchHits != batchAfter {
		t.Fatalf("duplicate settlement wrote again: batch hits %d -> %d", batchAfter, st.batchHits)
	}

	restarted := &Ledger{}
	if err := restarted.SettleOutbox(ctx, st, now, res, nil); err != nil {
		t.Fatalf("replayed settlement after restart: %v", err)
	}
	if got := rowOf(t, restarted, st, day, "notify_scheduled", "owner-a"); got.N != 1 {
		t.Fatalf("row after restart duplicate replay = %+v, want N=1", got)
	}
}

// seedPending writes a legacy pending entry directly (as an older manager would have) to exercise the fallback.
func seedPending(t *testing.T, st *jsonStore, at time.Time, id, source, owner string) {
	t.Helper()
	p := storedPending(t, st)
	p[id] = pendingEntry{Source: source, Owner: owner, At: at}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	st.SetRaw(PendingKey, raw)
}

// Concurrent duplicate replays and direct receipts for the same IDs serialize through the ledger: every ID counts
// once and the persisted totals stay exact under the race detector.
func TestConcurrentReplayAndDirectSettlementCountsEachIDOnce(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	l := &Ledger{}
	const n = 24
	results := make([]assistantwire.OutboxNotificationResult, 0, n)
	cards := map[string][2]string{}
	for i := range n {
		id := "ntf_concurrent_" + string(rune('a'+i))
		results = append(results, assistantwire.OutboxNotificationResult{
			ID: assistantwire.NotificationID(id), Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)},
		})
		cards[id] = [2]string{"notify_scheduled", "owner-a"}
	}
	identity := func(id string) (string, string, bool) {
		c, ok := cards[id]
		return c[0], c[1], ok
	}
	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			if g%2 == 0 {
				if err := l.SettleOutboxWithCards(ctx, st, now, results, identity, nil); err != nil {
					t.Errorf("concurrent replay settlement: %v", err)
				}
				return
			}
			for _, r := range results {
				l.RecordResult(ctx, st, now, "notify_scheduled", "owner-a", string(r.ID), r.Result, nil)
			}
		}(g)
	}
	wg.Wait()
	if got := rowOf(t, l, st, day, "notify_scheduled", "owner-a"); got.N != n || got.Held != 0 || got.Category != cardpolicy.LedgerCatSubscribed {
		t.Fatalf("concurrent ledger row = %+v, want N=%d", got, n)
	}
	restarted := &Ledger{}
	if err := restarted.SettleOutboxWithCards(ctx, st, now, results, identity, nil); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, restarted, st, day, "notify_scheduled", "owner-a"); got.N != n {
		t.Fatalf("restarted duplicate row = %+v, want N=%d", got, n)
	}
}

// A direct final receipt and an outbox replay share the notification-ID tombstone: replay-then-direct and
// direct-then-replay each count once, including across restarts.
func TestDirectResultAndOutboxReplayShareIdempotentTombstone(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	l := &Ledger{}
	delivered := assistantwire.NotifyResult{OK: true, Devices: devices(1)}
	replay := []assistantwire.OutboxNotificationResult{{ID: "ntf_replay_then_direct", Result: delivered}}
	identity := func(id string) (string, string, bool) {
		return "minutes_ready", "owner-a", id == "ntf_replay_then_direct" || id == "ntf_direct_then_replay"
	}
	if err := l.SettleOutboxWithCards(ctx, st, now, replay, identity, nil); err != nil {
		t.Fatal(err)
	}
	// Direct retry of the same ID (e.g., a stable daily recap ID after a restart) must not double count.
	l.RecordResult(ctx, st, now, "minutes_ready", "owner-a", "ntf_replay_then_direct", delivered, nil)
	if got := rowOf(t, l, st, day, "minutes_ready", "owner-a"); got.N != 1 || got.Category != cardpolicy.LedgerCatSubscribed {
		t.Fatalf("replay then direct row = %+v, want N=1", got)
	}

	// Direct first, then replay: same tombstone prevents a second count.
	l.RecordResult(ctx, st, now, "minutes_ready", "owner-a", "ntf_direct_then_replay", delivered, nil)
	if err := l.SettleOutboxWithCards(ctx, st, now, []assistantwire.OutboxNotificationResult{{
		ID: "ntf_direct_then_replay", Result: delivered,
	}}, identity, nil); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, l, st, day, "minutes_ready", "owner-a"); got.N != 2 || got.Category != cardpolicy.LedgerCatSubscribed {
		t.Fatalf("direct then replay row = %+v, want N=2", got)
	}

	restarted := &Ledger{}
	restarted.RecordResult(ctx, st, now, "minutes_ready", "owner-a", "ntf_replay_then_direct", delivered, nil)
	if got := rowOf(t, restarted, st, day, "minutes_ready", "owner-a"); got.N != 2 {
		t.Fatalf("restart direct duplicate row = %+v, want N=2", got)
	}
}

// Unknown and queued direct results never count or tombstone; a final receipt still settles once.
func TestDirectUnknownAndQueuedDoNotSettle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	l := &Ledger{}
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_pending", assistantwire.NotifyResult{OK: true, Queued: true}, nil)
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_pending", assistantwire.NotifyResult{OK: true, Unknown: true}, nil)
	if rows := storedDays(t, st); len(rows) != 0 {
		t.Fatalf("queued/unknown direct results counted: %+v", rows)
	}
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_pending", assistantwire.NotifyResult{OK: true, Devices: devices(1)}, nil)
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_pending", assistantwire.NotifyResult{OK: true, Devices: devices(1)}, nil)
	if got := rowOf(t, l, st, day, "notify_user", "owner-a"); got.N != 1 {
		t.Fatalf("final direct receipt row = %+v, want N=1", got)
	}
	// A legacy pending entry for the same ID is removed by the direct settlement too.
	seedPending(t, st, now, "ntf_legacy_direct", "notify_scheduled", "owner-a")
	restarted := &Ledger{}
	restarted.RecordResult(ctx, st, now, "notify_scheduled", "owner-a", "ntf_legacy_direct", assistantwire.NotifyResult{OK: true, Devices: devices(2)}, nil)
	if p := storedPending(t, st); len(p) != 0 {
		t.Fatalf("legacy pending not removed by direct settlement: %+v", p)
	}
	if got := rowOf(t, restarted, st, day, "notify_scheduled", "owner-a"); got.N != 1 {
		t.Fatalf("direct legacy pending row = %+v, want N=1", got)
	}
}

// A settlement tombstone must outlive the hub's 25-hour durable receipt replay window even after more than the old
// fixed 1,000-entry capacity of newer IDs settled: a late direct retry of A still counts once.
func TestSettledTombstoneSurvivesManyNewerSettlements(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	st := newJSONStore()
	l := &Ledger{}
	identity := func(string) (string, string, bool) { return "notify_scheduled", "owner-a", true }
	entry := func(id string) assistantwire.OutboxNotificationResult {
		return assistantwire.OutboxNotificationResult{ID: assistantwire.NotificationID(id), Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)}}
	}
	if err := l.SettleOutboxWithCards(ctx, st, now, []assistantwire.OutboxNotificationResult{entry("ntf_a")}, identity, nil); err != nil {
		t.Fatal(err)
	}
	newer := make([]assistantwire.OutboxNotificationResult, 0, PendingMax+25)
	for i := range PendingMax + 25 {
		newer = append(newer, entry("ntf_new_"+strconv.Itoa(i)))
	}
	if err := l.SettleOutboxWithCards(ctx, st, now, newer, identity, nil); err != nil {
		t.Fatal(err)
	}
	retryAt := now.Add(25*time.Hour - time.Minute)
	l.RecordResult(ctx, st, retryAt, "notify_scheduled", "owner-a", "ntf_a", assistantwire.NotifyResult{OK: true, Devices: devices(1)}, nil)
	firstDay := rowOf(t, l, st, now.Format(time.DateOnly), "notify_scheduled", "owner-a")
	if firstDay.N != PendingMax+26 {
		t.Fatalf("first day row = %+v, want N=%d (A plus %d newer, A duplicate not added)", firstDay, PendingMax+26, PendingMax+25)
	}
	lateDay := rowOf(t, l, st, retryAt.Format(time.DateOnly), "notify_scheduled", "owner-a")
	if lateDay.N != 0 {
		t.Fatalf("late retry counted a second push on %s: %+v", retryAt.Format(time.DateOnly), lateDay)
	}
	st.mu.Lock()
	var settled map[string]time.Time
	raw := st.vals[SettledKey]
	st.mu.Unlock()
	if err := json.Unmarshal(raw, &settled); err != nil {
		t.Fatal(err)
	}
	if _, ok := settled["ntf_a"]; !ok {
		t.Fatal("ntf_a tombstone was evicted by newer settlements")
	}
}

func TestSettledTombstonesTTLAndHighWaterAfterRestart(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	identity := func(string) (string, string, bool) { return "notify_scheduled", "owner-a", true }
	entry := func(id string, when time.Time) assistantwire.OutboxNotificationResult {
		return assistantwire.OutboxNotificationResult{ID: assistantwire.NotificationID(id), Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)}}
	}
	settle := func(st *jsonStore, l *Ledger, when time.Time, id string) {
		t.Helper()
		if err := l.SettleOutboxWithCards(ctx, st, when, []assistantwire.OutboxNotificationResult{entry(id, when)}, identity, nil); err != nil {
			t.Fatal(err)
		}
	}
	preload := func(st *jsonStore, settled map[string]time.Time) {
		t.Helper()
		raw, err := json.Marshal(settled)
		if err != nil {
			t.Fatal(err)
		}
		st.SetRaw(SettledKey, raw)
	}

	t.Run("ttl boundary survives restart then ages out", func(t *testing.T) {
		st := newJSONStore()
		preload(st, map[string]time.Time{
			"ttl_gone": at.Add(-pendingMaxAge - time.Second),
			"ttl_edge": at.Add(-pendingMaxAge),
			"recent":   at.Add(-time.Hour),
		})
		l := &Ledger{}
		settle(st, l, at, "ntf_new")
		l2 := &Ledger{}
		if _, ok := l2.CardsOn(ctx, st, at.Format(time.DateOnly), nil); !ok {
			t.Fatal("restarted ledger failed to load")
		}
		if _, exists := l2.settled["ttl_gone"]; exists {
			t.Fatal("tombstone older than TTL survived restart")
		}
		for _, id := range []string{"ttl_edge", "recent", "ntf_new"} {
			if _, exists := l2.settled[id]; !exists {
				t.Fatalf("tombstone %q at or inside TTL boundary missing after restart", id)
			}
		}
		l3 := &Ledger{}
		settle(st, l3, at.Add(time.Minute), "ntf_later")
		if _, exists := l3.settled["ttl_edge"]; exists {
			t.Fatal("tombstone at TTL edge survived past its TTL")
		}
		if _, exists := l3.settled["recent"]; !exists {
			t.Fatal("recent tombstone removed before TTL")
		}
	})

	t.Run("high water trims only history older than replay window", func(t *testing.T) {
		st := newJSONStore()
		initial := map[string]time.Time{"replay_edge": at.Add(-settledReplayWindow)}
		for i := 0; i < 10; i++ {
			initial["recent_"+strconv.Itoa(i)] = at.Add(-time.Duration(i+1) * time.Minute)
		}
		for i := 0; i < settledHighWater; i++ {
			initial["hist_"+strconv.Itoa(i)] = at.Add(-settledReplayWindow - time.Duration(settledHighWater-i)*time.Second)
		}
		preload(st, initial)
		l := &Ledger{}
		settle(st, l, at, "ntf_new")
		l2 := &Ledger{}
		if _, ok := l2.CardsOn(ctx, st, at.Format(time.DateOnly), nil); !ok {
			t.Fatal("restarted ledger failed to load")
		}
		if got := len(l2.settled); got > settledHighWater {
			t.Fatalf("settled tombstones = %d, want <= high water %d", got, settledHighWater)
		}
		if _, exists := l2.settled["replay_edge"]; !exists {
			t.Fatal("tombstone at replay-window edge was evicted")
		}
		for i := 0; i < 10; i++ {
			id := "recent_" + strconv.Itoa(i)
			if _, exists := l2.settled[id]; !exists {
				t.Fatalf("tombstone %q inside replay window was evicted", id)
			}
		}
		if _, exists := l2.settled["ntf_new"]; !exists {
			t.Fatal("new tombstone missing after high-water trim")
		}
		if _, exists := l2.settled["hist_0"]; exists {
			t.Fatal("oldest historical tombstone was not evicted by high-water trim")
		}
		if _, exists := l2.settled["hist_"+strconv.Itoa(settledHighWater-1)]; !exists {
			t.Fatal("newest historical tombstone was over-evicted by high-water trim")
		}
	})
}

// A direct receipt has no durable outbox row to settle it again: a transient settings write failure keeps its
// count and tombstone in memory, and the next successful direct push persists both counts without double counting.
func TestDirectSettlementRetainsUnsavedCountsAndPersistsWithNextPush(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	l := &Ledger{}
	delivered := assistantwire.NotifyResult{OK: true, Devices: devices(1)}
	st.mu.Lock()
	st.batchErr = errors.New("settings transaction failed")
	st.mu.Unlock()
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_direct_first", delivered, nil)
	if got := rowOf(t, l, st, day, "notify_user", "owner-a"); got.N != 1 {
		t.Fatalf("in-memory row after failed direct save = %+v, want N=1", got)
	}
	if rows := storedDays(t, st); len(rows) != 0 {
		t.Fatalf("stored days after failed direct save = %+v, want none", rows)
	}
	st.mu.Lock()
	st.batchErr = nil
	st.mu.Unlock()
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_direct_second", delivered, nil)
	if got := rowOf(t, l, st, day, "notify_user", "owner-a"); got.N != 2 {
		t.Fatalf("in-memory row after second direct push = %+v, want N=2", got)
	}
	stored := storedDays(t, st)[day]
	if len(stored) != 1 || stored[0].Source != "notify_user" || stored[0].Owner != "owner-a" || stored[0].N != 2 {
		t.Fatalf("stored days after second direct push = %+v, want N=2", stored)
	}
	l.RecordResult(ctx, st, now, "notify_user", "owner-a", "ntf_direct_first", delivered, nil)
	if got := rowOf(t, l, st, day, "notify_user", "owner-a"); got.N != 2 {
		t.Fatalf("row after duplicate direct replay = %+v, want N=2", got)
	}
}

// A tombstone older than the eight-day TTL expires even during a quiet period: the next reuse of the same ID counts,
// and pruning itself is persisted even when a duplicate result changes no count.
func TestSettledTombstoneExpiresDuringQuietPeriod(t *testing.T) {
	ctx := context.Background()
	first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	st := newJSONStore()
	l := &Ledger{}
	identity := func(string) (string, string, bool) { return "notify_scheduled", "owner-a", true }
	entry := func(id string) assistantwire.OutboxNotificationResult {
		return assistantwire.OutboxNotificationResult{ID: assistantwire.NotificationID(id), Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)}}
	}
	if err := l.SettleOutboxWithCards(ctx, st, first, []assistantwire.OutboxNotificationResult{entry("ntf_reuse")}, identity, nil); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, l, st, first.Format(time.DateOnly), "notify_scheduled", "owner-a"); got.N != 1 {
		t.Fatalf("first settlement row = %+v, want N=1", got)
	}
	later := first.Add(pendingMaxAge + time.Second)
	if err := l.SettleOutboxWithCards(ctx, st, later, []assistantwire.OutboxNotificationResult{entry("ntf_reuse")}, identity, nil); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, l, st, later.Format(time.DateOnly), "notify_scheduled", "owner-a"); got.N != 1 {
		t.Fatalf("reused ID after TTL row = %+v, want N=1", got)
	}
	if got := rowOf(t, l, st, first.Format(time.DateOnly), "notify_scheduled", "owner-a"); got.N != 1 {
		t.Fatalf("original day row = %+v, want its earlier count kept once", got)
	}
	stored := storedDays(t, st)
	if rows := stored[first.Format(time.DateOnly)]; len(rows) != 1 || rows[0].N != 1 {
		t.Fatalf("stored original day = %+v, want N=1", rows)
	}
	if rows := stored[later.Format(time.DateOnly)]; len(rows) != 1 || rows[0].N != 1 {
		t.Fatalf("stored reused day = %+v, want N=1", rows)
	}

	st2 := newJSONStore()
	preload := map[string]time.Time{
		"ntf_expired": first.Add(-pendingMaxAge - time.Second),
		"ntf_live":    first.Add(-time.Hour),
	}
	raw, err := json.Marshal(preload)
	if err != nil {
		t.Fatal(err)
	}
	st2.SetRaw(SettledKey, raw)
	l2 := &Ledger{}
	if err := l2.SettleOutboxWithCards(ctx, st2, first, []assistantwire.OutboxNotificationResult{entry("ntf_live")}, identity, nil); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, l2, st2, first.Format(time.DateOnly), "notify_scheduled", "owner-a"); got.N != 0 {
		t.Fatalf("duplicate live ID counted: %+v", got)
	}
	st2.mu.Lock()
	raw = st2.vals[SettledKey]
	st2.mu.Unlock()
	var settled map[string]time.Time
	if err := json.Unmarshal(raw, &settled); err != nil {
		t.Fatal(err)
	}
	if _, ok := settled["ntf_expired"]; ok {
		t.Fatal("expired tombstone was not pruned and persisted on a duplicate-only settlement")
	}
	if _, ok := settled["ntf_live"]; !ok {
		t.Fatal("live tombstone missing after duplicate-only settlement")
	}
}

// Resolving a card forgets its settled tombstone so reopening the same card and settling it again counts, while
// pending metadata for an unsettled card ID is left alone.
func TestForgetSettledAllowsResolvedCardRetryAndKeepsPending(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	st := newJSONStore()
	seedPending(t, st, now, "card:task-failed:other", "task_failed", "owner-a")
	l := &Ledger{}
	cardID := "card:task-failed:todo1"
	identity := func(id string) (string, string, bool) { return "task_failed", "owner-a", id == cardID }
	settle := func(l *Ledger) error {
		return l.SettleOutboxWithCards(ctx, st, now, []assistantwire.OutboxNotificationResult{{
			ID: assistantwire.NotificationID(cardID), Result: assistantwire.NotifyResult{OK: true, Devices: devices(1)},
		}}, identity, nil)
	}
	if err := settle(l); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, l, st, day, "task_failed", "owner-a"); got.N != 1 {
		t.Fatalf("first card settlement row = %+v, want N=1", got)
	}
	if err := settle(l); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, l, st, day, "task_failed", "owner-a"); got.N != 1 {
		t.Fatalf("duplicate card settlement row = %+v, want N=1", got)
	}
	l.ForgetSettled(st, cardID, nil)
	retried := &Ledger{}
	if err := settle(retried); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, retried, st, day, "task_failed", "owner-a"); got.N != 2 {
		t.Fatalf("resolved card retry row = %+v, want N=2", got)
	}
	if p := storedPending(t, st); len(p) != 1 || p["card:task-failed:other"].Source != "task_failed" {
		t.Fatalf("stored pending after ForgetSettled = %+v, want unsettled card pending kept", p)
	}
}
