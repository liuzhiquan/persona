package archive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthtest"
)

func TestBatchReplayReturnsOriginalReceiptAndKeepsRawFields(t *testing.T) {
	store := NewMemoryStore()
	batch := testBatch("b1", 1, 2)
	first := commitTestBatch(t, store, batch, testNow)
	if first.Inserted != 2 || first.Duplicate || first.SeqMax <= 0 || first.Reconcile != ReconcileNone {
		t.Fatalf("first: %+v", first)
	}

	again := commitTestBatch(t, store, batch, testNow)
	if !again.Duplicate || again.Inserted != 2 || again.SeqMax != first.SeqMax {
		t.Fatalf("retry must return the first answer: %+v", again)
	}
	status, ok, err := store.BatchReceipt(context.Background(), batch.Batch)
	if err != nil || !ok || status.Inserted != 2 || status.Stream != "stream-a" ||
		status.Of != "heart_rate" || status.Duplicate || !status.ReceivedAt.Time().Equal(testNow) {
		t.Fatalf("batch status: %+v %v %v", status, ok, err)
	}
	if _, ok, err := store.BatchReceipt(context.Background(), "unknown"); err != nil || ok {
		t.Fatalf("unknown batch: %v %v", ok, err)
	}

	same := commitTestBatch(t, store, testBatch("b2", 1, 2), testNow)
	if same.Unchanged != 2 || same.Inserted != 0 || same.SeqMax != first.SeqMax {
		t.Fatalf("unchanged re-upload: %+v", same)
	}
	revisedBatch := testBatch("b3", 1, 1)
	*revisedBatch.Samples[0].Value = 62
	revised := commitTestBatch(t, store, revisedBatch, testNow)
	if revised.Revised != 1 || revised.SeqMax != first.SeqMax+1 {
		t.Fatalf("revision: %+v", revised)
	}

	row := sampleByUUID(t, store, testUUID(2))
	if row.Op != OpUpsert || row.Of != "heart_rate" || row.Class != "quantity" ||
		row.Unit != "count/min" || row.SourceBundle != "com.example.health" ||
		row.SourceName != "Example Source" || row.SourceVer != "11.1" ||
		row.Device != (Device{Name: "Example Watch", Model: "Watch", Hardware: "Watch1,1", ProductType: "Watch1,1"}) ||
		row.TZ != "Europe/Berlin" || row.TZSource != TZFromStream || row.Stream != "stream-a" ||
		string(row.Metadata) != `{"HKWasUserEntered":false,"motion":1}` {
		t.Fatalf("stored raw sample: %+v", row)
	}
	if row.Revision != 1 {
		t.Fatalf("unchanged sample revision = %d", row.Revision)
	}
	updated := sampleByUUID(t, store, testUUID(1))
	if updated.Revision != 2 || updated.Value == nil || *updated.Value != 62 {
		t.Fatalf("revised sample: %+v", updated)
	}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"start":"2026-12-23T00:02:00.000Z"`) {
		t.Fatalf("millisecond UTC time: %s", raw)
	}
}

func TestTombstonesArePermanentForHealthKitDeletes(t *testing.T) {
	store := NewMemoryStore()
	commitTestBatch(t, store, testBatch("b1", 1, 2), testNow)

	deletion := testBatch("b2", 0, 0)
	deletion.Deleted = []SampleUUID{testUUID(1), testUUID(3)}
	del := commitTestBatch(t, store, deletion, testNow)
	if del.Deleted != 2 {
		t.Fatalf("deleted: %+v", del)
	}

	reupload := testBatch("b3", 1, 2)
	reupload.Samples[1] = testSample(3, 1)
	reupload.Deleted = []SampleUUID{testUUID(1)}
	again := commitTestBatch(t, store, reupload, testNow)
	if again.Inserted != 0 || again.Revived != 0 || again.Deleted != 0 || again.SeqMax != del.SeqMax {
		t.Fatalf("HealthKit deletion must never revive: %+v", again)
	}

	first := sampleByUUID(t, store, testUUID(1))
	if first.Op != OpDelete || first.Reason != DeletedByHealthKit || first.DeletedAt.IsZero() || first.Unit != "count/min" {
		t.Fatalf("tombstone keeps the last state: %+v", first)
	}
	unknown := changeByUUID(t, store, testUUID(3))
	if unknown.Op != OpDelete || unknown.Of != "heart_rate" || !unknown.Start.IsZero() {
		t.Fatalf("tombstone before insert: %+v", unknown)
	}
	if live := sampleByUUID(t, store, testUUID(2)); live.Op != OpUpsert {
		t.Fatalf("untouched sample: %+v", live)
	}
}

func TestExplicitHealthKitDeleteUpgradesReconcileTombstone(t *testing.T) {
	store := NewMemoryStore()
	initial := testBatch("b1", 1, 4)
	initial.Phase, initial.Complete = PhaseBackfill, true
	commitTestBatch(t, store, initial, testNow)

	// Two of four rows are seen: the guard allows the sweep and UUIDs 3 and 4
	// become reconcile tombstones.
	second := testBatch("b2", 1, 2)
	second.Stream.Install = "install-b"
	second.Phase, second.Complete = PhaseBackfill, true
	swept := commitTestBatch(t, store, second, testNow)
	if swept.Reconcile != ReconcileSwept || swept.Swept != 2 {
		t.Fatalf("sweep: %+v", swept)
	}

	// A reconcile tombstone is not permanent: a later upload revives UUID 3.
	revive := testBatch("b3", 3, 1)
	revive.Stream.Install = "install-b"
	reappeared := commitTestBatch(t, store, revive, testNow)
	if reappeared.Revived != 1 {
		t.Fatalf("reconcile tombstone should be revivable: %+v", reappeared)
	}

	// An explicit HealthKit deletion of UUID 4 upgrades the reason and emits a
	// new deletion change even though the row was already a tombstone.
	beforeDelete := reappeared.SeqMax
	del := testBatch("b4", 0, 0)
	del.Deleted = []SampleUUID{testUUID(4)}
	permanent := commitTestBatch(t, store, del, testNow)
	if permanent.Deleted != 1 || permanent.SeqMax != beforeDelete+1 {
		t.Fatalf("upgrade deletion: %+v, before seq %d", permanent, beforeDelete)
	}
	row := sampleByUUID(t, store, testUUID(4))
	if row.Op != OpDelete || row.Reason != DeletedByHealthKit || row.Seq != permanent.SeqMax {
		t.Fatalf("upgraded tombstone: %+v", row)
	}
	changePage, err := store.Changes(context.Background(), beforeDelete, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(changePage.Changes) != 1 || changePage.Changes[0].UUID != testUUID(4) ||
		changePage.Changes[0].Reason != DeletedByHealthKit || changePage.Changes[0].Seq != permanent.SeqMax {
		t.Fatalf("deletion change: %+v", changePage)
	}

	// A later upload cannot revive the now-permanent UUID.
	later := commitTestBatch(t, store, testBatch("b5", 4, 1), testNow)
	if later.Inserted != 0 || later.Revived != 0 || later.Revised != 0 ||
		later.Unchanged != 1 || later.SeqMax != permanent.SeqMax {
		t.Fatalf("permanent deletion revived: %+v", later)
	}
	row = sampleByUUID(t, store, testUUID(4))
	if row.Op != OpDelete || row.Reason != DeletedByHealthKit || row.Seq != permanent.SeqMax {
		t.Fatalf("row changed after suppressed upload: %+v", row)
	}

	// Repeating the same HealthKit deletion stays idempotent.
	repeat := testBatch("b6", 0, 0)
	repeat.Deleted = []SampleUUID{testUUID(4)}
	again := commitTestBatch(t, store, repeat, testNow)
	if again.Deleted != 0 || again.SeqMax != permanent.SeqMax {
		t.Fatalf("repeat deletion: %+v", again)
	}
}

func TestReconcileSweepsOnlyUnseenRowsAndAllowsRevive(t *testing.T) {
	store := NewMemoryStore()
	firstBatch := testBatch("b1", 0, 10)
	firstBatch.Phase, firstBatch.Complete = PhaseBackfill, true
	first := commitTestBatch(t, store, firstBatch, testNow)
	if first.Reconcile != ReconcileSwept || first.Swept != 0 {
		t.Fatalf("first complete round: %+v", first)
	}

	secondBatch := testBatch("b2", 0, 6)
	secondBatch.Stream.Install = "install-b"
	secondBatch.Phase = PhaseBackfill
	commitTestBatch(t, store, secondBatch, testNow)

	thirdBatch := testBatch("b3", 6, 3)
	thirdBatch.Stream.Install = "install-b"
	thirdBatch.Phase, thirdBatch.Complete = PhaseBackfill, true
	third := commitTestBatch(t, store, thirdBatch, testNow)
	if third.Reconcile != ReconcileSwept || third.Swept != 1 {
		t.Fatalf("re-read sweep: %+v", third)
	}
	swept := sampleByUUID(t, store, testUUID(9))
	if swept.Op != OpDelete || swept.Reason != DeletedByReconcile {
		t.Fatalf("swept row: %+v", swept)
	}

	fourthBatch := testBatch("b4", 9, 1)
	fourthBatch.Stream.Install = "install-b"
	fourth := commitTestBatch(t, store, fourthBatch, testNow)
	if fourth.Revived != 1 {
		t.Fatalf("reconcile deletion may reappear: %+v", fourth)
	}
	revived := sampleByUUID(t, store, testUUID(9))
	if revived.Op != OpUpsert || revived.Revision != 2 {
		t.Fatalf("revived row: %+v", revived)
	}

	status, err := store.ArchiveStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.Live != 10 || status.Deleted != 0 || len(status.Streams) != 2 || len(status.Types) != 1 || status.Types[0].Live != 10 {
		t.Fatalf("status: %+v", status)
	}
	stream := streamByID(t, status, "install-b")
	progress := stream.Types[0]
	if stream.Stream != "install-b" || progress.Phase != PhaseIncremental ||
		progress.Reconcile != ReconcileSwept || progress.CompleteAt.IsZero() || progress.Samples != 10 {
		t.Fatalf("progress: %+v", progress)
	}
}

func TestReconcileIsHeldAtZeroOrBelowHalf(t *testing.T) {
	for _, round := range []int{0, 4} {
		t.Run(fmt.Sprintf("round=%d", round), func(t *testing.T) {
			store := NewMemoryStore()
			initial := testBatch("b1", 0, 10)
			initial.Phase, initial.Complete = PhaseBackfill, true
			commitTestBatch(t, store, initial, testNow)

			next := testBatch("b2", 0, round)
			next.Stream.Install = "install-b"
			next.Phase, next.Complete = PhaseBackfill, true
			result := commitTestBatch(t, store, next, testNow)
			if result.Reconcile != ReconcileHeld || result.Swept != 0 {
				t.Fatalf("held: %+v", result)
			}
			status, _ := store.ArchiveStatus(context.Background())
			if status.Live != 10 || status.Deleted != 0 {
				t.Fatalf("history must survive: %+v", status)
			}
			if progress := streamByID(t, status, "install-b").Types[0]; progress.Reconcile != ReconcileHeld {
				t.Fatalf("progress: %+v; streams: %+v", progress, status.Streams)
			}
		})
	}
	if !SweepAllowed(5, 10) || SweepAllowed(4, 9) || SweepAllowed(0, 0) || !SweepAllowed(1, 1) {
		t.Fatal("half-set guard boundary")
	}
}

func TestChangesPagingFilterAndSamplesKeyset(t *testing.T) {
	store := NewMemoryStore()
	commitTestBatch(t, store, testBatch("b1", 0, 5), testNow)
	other := testBatch("b2", 100, 1)
	other.Of = "body_fat_percentage"
	commitTestBatch(t, store, other, testNow)

	page, err := store.Changes(context.Background(), 0, 2, nil)
	if err != nil || len(page.Changes) != 2 || !page.HasMore ||
		page.Next != strconv.FormatInt(int64(page.Changes[1].Seq), 10) || page.HighWater == "0" {
		t.Fatalf("first change page: %+v %v", page, err)
	}
	var seqs []Seq
	after := Seq(0)
	for {
		page, err := store.Changes(context.Background(), after, 2, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, change := range page.Changes {
			seqs = append(seqs, change.Seq)
		}
		next, _ := strconv.ParseInt(page.Next, 10, 64)
		after = Seq(next)
		if !page.HasMore {
			break
		}
	}
	if len(seqs) != 6 || !slices.IsSorted(seqs) {
		t.Fatalf("sequences: %v", seqs)
	}
	only, err := store.Changes(context.Background(), 0, 10, []SampleType{"body_fat_percentage"})
	if err != nil || len(only.Changes) != 1 || only.HasMore || only.Next != only.HighWater {
		t.Fatalf("filtered changes: %+v %v", only, err)
	}

	query := SampleQuery{Of: "heart_rate", Limit: 2, From: testDay.Add(time.Minute)}
	var ids []SampleUUID
	for {
		page, err := store.Samples(context.Background(), query)
		if err != nil {
			t.Fatal(err)
		}
		for _, sample := range page.Samples {
			ids = append(ids, sample.UUID)
		}
		if !page.HasMore {
			break
		}
		query.Cursor = page.NextCursor
	}
	want := []SampleUUID{testUUID(1), testUUID(2), testUUID(3), testUUID(4)}
	if !slices.Equal(ids, want) {
		t.Fatalf("sample keyset: %v", ids)
	}
	if _, err := store.Samples(context.Background(), SampleQuery{Of: "heart_rate", Limit: 2, Cursor: "!!"}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("bad cursor: %v", err)
	}

	deletion := testBatch("b3", 0, 0)
	deletion.Deleted = []SampleUUID{testUUID(0)}
	commitTestBatch(t, store, deletion, testNow)
	live, _ := store.Samples(context.Background(), SampleQuery{Of: "heart_rate", Limit: 10})
	all, _ := store.Samples(context.Background(), SampleQuery{Of: "heart_rate", Limit: 10, IncludeDeleted: true})
	if len(live.Samples) != 4 || len(all.Samples) != 5 {
		t.Fatalf("include deleted: %d %d", len(live.Samples), len(all.Samples))
	}

	for _, invalid := range []SampleQuery{
		{Of: "bad/type"},
		{Of: "heart_rate", Limit: MaxPageLimit + 1},
		{Of: "heart_rate", From: testNow, Until: testNow},
	} {
		if _, err := store.Samples(context.Background(), invalid); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("invalid query %+v: %v", invalid, err)
		}
	}
	if _, err := store.Changes(context.Background(), -1, 10, nil); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("negative after: %v", err)
	}
	if _, err := store.Changes(context.Background(), 0, 10, []SampleType{"bad/type"}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("invalid type filter: %v", err)
	}
}

func TestFailedBatchLeavesNoRowsProgressReceiptOrSequence(t *testing.T) {
	store := NewMemoryStore()
	before := commitTestBatch(t, store, testBatch("b1", 0, 1), testNow)

	bad := testBatch("b2", 4, 2)
	bad.Samples[1].Metadata = Metadata(`{not json`)
	if _, err := store.CommitBatch(context.Background(), bad, testNow); !errors.Is(err, ErrInvalidBatch) {
		t.Fatalf("bad batch: %v", err)
	}
	if _, ok, _ := store.BatchReceipt(context.Background(), "b2"); ok {
		t.Fatal("receipt of failed batch")
	}
	status, _ := store.ArchiveStatus(context.Background())
	if status.Live != 1 || len(status.Streams) != 1 || status.Streams[0].Types[0].Samples != 1 {
		t.Fatalf("partial state after rollback: %+v", status)
	}

	next := commitTestBatch(t, store, testBatch("b3", 7, 1), testNow)
	if next.Inserted != 1 || next.SeqMax != before.SeqMax+1 {
		t.Fatalf("sequence consumed by failed batch: %+v", next)
	}
}

func TestChangeCursorNeverSkipsConcurrentCommits(t *testing.T) {
	store := NewMemoryStore()
	const writers, batches, per = 6, 8, 25
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := 0; b < batches; b++ {
				base := (w*batches + b) * per
				batch := testBatch(fmt.Sprintf("w%d-b%d", w, b), base, per)
				batch.Stream.Install = StreamID(fmt.Sprintf("s%d", w))
				if _, err := store.CommitBatch(context.Background(), batch, testNow); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	seen := map[SampleUUID]bool{}
	after, last := Seq(0), Seq(0)
	finished := false
	for {
		select {
		case <-done:
			finished = true
		default:
		}
		page, err := store.Changes(context.Background(), after, 7, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, change := range page.Changes {
			if change.Seq <= last {
				t.Fatalf("sequence went back: %d after %d", change.Seq, last)
			}
			last = change.Seq
			seen[change.UUID] = true
		}
		next, _ := strconv.ParseInt(page.Next, 10, 64)
		after = Seq(next)
		if finished && !page.HasMore {
			break
		}
		if len(page.Changes) == 0 {
			runtime.Gosched()
		}
	}
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if len(seen) != writers*batches*per {
		t.Fatalf("cursor reader saw %d of %d samples", len(seen), writers*batches*per)
	}
}

func TestBatchReceiptExpiresAfterThirtyDays(t *testing.T) {
	service, store, clock := newTestArchive(t)
	first := commitTestBatch(t, store, testBatch("b1", 1, 1), testNow)

	if status, ok, err := service.Batch(context.Background(), "b1"); err != nil || !ok || status.Inserted != first.Inserted {
		t.Fatalf("retained receipt: %+v %v %v", status, ok, err)
	}
	atThirtyDays := testNow.AddDate(0, 0, 30)
	atLimit := commitTestBatch(t, store, testBatch("b1", 1, 1), atThirtyDays)
	if !atLimit.Duplicate {
		t.Fatal("receipt is retained at exactly 30 days")
	}

	afterWindow := testNow.AddDate(0, 0, 31)
	clock.Set(afterWindow)
	if _, ok, err := service.Batch(context.Background(), "b1"); err != nil || ok {
		t.Fatalf("expired status: %v %v", ok, err)
	}
	replayed := commitTestBatch(t, store, testBatch("b1", 1, 1), afterWindow)
	if replayed.Duplicate || replayed.Unchanged != 1 || replayed.SeqMax != first.SeqMax {
		t.Fatalf("after the dedupe window the same UUID is harmless but not a duplicate: %+v", replayed)
	}
}

func TestProgressKeepsAnchorAndResetsWithGeneration(t *testing.T) {
	store := NewMemoryStore()
	first := testBatch("b1", 0, 1)
	first.Phase, first.Anchor = PhaseBackfill, "anchor-1"
	commitTestBatch(t, store, first, testNow)
	second := testBatch("b2", 1, 1)
	second.Phase = PhaseBackfill
	commitTestBatch(t, store, second, testNow)

	status, _ := store.ArchiveStatus(context.Background())
	progress := status.Streams[0].Types[0]
	if progress.Anchor != "anchor-1" || progress.Samples != 2 || progress.Phase != PhaseBackfill || !progress.CompleteAt.IsZero() {
		t.Fatalf("same generation progress: %+v", progress)
	}

	third := testBatch("b3", 2, 1)
	third.Generation, third.Anchor, third.Phase = 3, "anchor-3", PhaseBackfill
	commitTestBatch(t, store, third, testNow)
	status, _ = store.ArchiveStatus(context.Background())
	progress = status.Streams[0].Types[0]
	if progress.Anchor != "anchor-3" || progress.Samples != 1 || progress.Generation != 3 ||
		progress.Reconcile != ReconcileNone || !progress.CompleteAt.IsZero() {
		t.Fatalf("new generation progress: %+v", progress)
	}
}

type settingslessStore struct{ Store }

func TestSubmissionRequiresExplicitEnableAndRevisionMatch(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	service, err := New(Options{Store: store, Clock: healthtest.NewClock(testNow), Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitBatch(ctx, testBatch("b1", 1, 1)); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled by default: %v", err)
	}
	if status, _ := store.ArchiveStatus(ctx); status.Live != 0 {
		t.Fatalf("disabled batch committed: %+v", status)
	}

	enabled, err := service.SetEnabled(ctx, 0, true)
	if err != nil || !enabled.Enabled || enabled.Revision != 1 {
		t.Fatalf("enable: %+v %v", enabled, err)
	}
	if _, err := service.SubmitBatch(ctx, testBatch("b1", 1, 1)); err != nil {
		t.Fatalf("enabled submit: %v", err)
	}
	_, err = service.SetEnabled(ctx, 0, false)
	var conflict *RevisionConflict
	if !errors.As(err, &conflict) || conflict.Current.Revision != 1 || !conflict.Current.Enabled {
		t.Fatalf("stale settings revision: %v", err)
	}
	disabled, err := service.SetEnabled(ctx, 1, false)
	if err != nil || disabled.Enabled || disabled.Revision != 2 {
		t.Fatalf("disable: %+v %v", disabled, err)
	}
	if _, err := service.SubmitBatch(ctx, testBatch("b2", 2, 1)); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled after explicit switch off: %v", err)
	}

	withoutSettings, err := New(Options{Store: settingslessStore{Store: store}, Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withoutSettings.SubmitBatch(ctx, testBatch("b3", 3, 1)); !errors.Is(err, ErrDisabled) {
		t.Fatalf("missing settings port must fail closed: %v", err)
	}
}
