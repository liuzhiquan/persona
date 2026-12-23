package relayrows

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

type testMsg struct {
	OnceID string `json:"once_id,omitempty"`
	Text   string `json:"text"`
}

type testHop struct {
	Hop int `json:"hop"`
}

type testSpawned struct {
	By string `json:"by"`
}

type testDoc struct {
	Queue   map[string][]testMsg   `json:"queue,omitempty"`
	Hops    map[string]testHop     `json:"hops,omitempty"`
	Spawned map[string]testSpawned `json:"spawned,omitempty"`
	Spoke   map[string]time.Time   `json:"spoke,omitempty"`
}

func cloneTestDoc(in testDoc) testDoc {
	raw, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	var out testDoc
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

func mergeTestDocDelta(base, target, fresh testDoc) testDoc {
	out := cloneTestDoc(fresh)
	mergeQueue := func(b, t, f []testMsg) []testMsg {
		if string(canonicalMust(b)) == string(canonicalMust(t)) {
			return slices.Clone(f)
		}
		res := slices.Clone(f)
		has := func(list []testMsg, m testMsg) bool {
			return slices.ContainsFunc(list, func(o testMsg) bool {
				if m.OnceID != "" && o.OnceID != "" {
					return m.OnceID == o.OnceID
				}
				return o == m
			})
		}
		for _, m := range b {
			if !has(t, m) {
				res = slices.DeleteFunc(res, func(o testMsg) bool { return o == m })
			}
		}
		for _, m := range t {
			if !has(b, m) && !has(res, m) {
				res = append(res, m)
			}
		}
		return res
	}
	if len(base.Queue) > 0 || len(target.Queue) > 0 {
		if out.Queue == nil {
			out.Queue = map[string][]testMsg{}
		}
		keys := map[string]bool{}
		for k := range base.Queue {
			keys[k] = true
		}
		for k := range target.Queue {
			keys[k] = true
		}
		for k := range keys {
			if merged := mergeQueue(base.Queue[k], target.Queue[k], out.Queue[k]); len(merged) == 0 {
				delete(out.Queue, k)
			} else {
				out.Queue[k] = merged
			}
		}
	}
	mergeMap(&out.Hops, base.Hops, target.Hops)
	mergeMap(&out.Spawned, base.Spawned, target.Spawned)
	mergeMap(&out.Spoke, base.Spoke, target.Spoke)
	return out
}

func mergeMap[V comparable](out *map[string]V, base, target map[string]V) {
	keys := map[string]bool{}
	for k := range base {
		keys[k] = true
	}
	for k := range target {
		keys[k] = true
	}
	for k := range keys {
		bv, bok := base[k]
		tv, tok := target[k]
		if bok == tok && bv == tv {
			continue
		}
		if !tok {
			delete(*out, k)
			continue
		}
		if *out == nil {
			*out = map[string]V{}
		}
		(*out)[k] = tv
	}
}

func canonicalMust(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return canonical(raw)
}

type fakeEntry struct {
	rev int64
	raw json.RawMessage
}

type fakeStore struct {
	mu               sync.Mutex
	entries          map[string]fakeEntry
	onCompare        func(key string, expected int64, value any) (handled bool, rev int64, saved bool, err error)
	onRead           func(key string) (handled bool, rev int64, ok bool, err error)
	onAfterBatchRead func()
}

func newFakeStore() *fakeStore {
	return &fakeStore{entries: map[string]fakeEntry{}}
}

func (f *fakeStore) putDirect(key string, value any) int64 {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[key]
	e.rev++
	e.raw = canonical(raw)
	f.entries[key] = e
	return e.rev
}

func (f *fakeStore) SettingsPrefix(_ context.Context, prefix string) (map[string]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]json.RawMessage{}
	for k, e := range f.entries {
		if strings.HasPrefix(k, prefix) {
			out[k] = slices.Clone(e.raw)
		}
	}
	return out, nil
}

func (f *fakeStore) SettingsWithRevisions(_ context.Context, dest map[string]any) (map[string]int64, error) {
	f.mu.Lock()
	revs := make(map[string]int64, len(dest))
	for k, target := range dest {
		if e, ok := f.entries[k]; ok {
			revs[k] = e.rev
			if err := json.Unmarshal(e.raw, target); err != nil {
				f.mu.Unlock()
				return nil, err
			}
		}
	}
	hook := f.onAfterBatchRead
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return revs, nil
}

func (f *fakeStore) SettingWithRevision(_ context.Context, key string, out any) (int64, bool, error) {
	f.mu.Lock()
	hook := f.onRead
	f.mu.Unlock()
	if hook != nil {
		if handled, rev, ok, err := hook(key); handled {
			return rev, ok, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[key]
	if !ok {
		return 0, false, nil
	}
	return e.rev, true, json.Unmarshal(e.raw, out)
}

func (f *fakeStore) CompareSettingRevision(_ context.Context, key string, expected int64, value any) (int64, bool, error) {
	f.mu.Lock()
	hook := f.onCompare
	f.mu.Unlock()
	if hook != nil {
		if handled, rev, saved, err := hook(key, expected, value); handled {
			return rev, saved, err
		}
	}
	return f.compare(key, expected, value)
}

func (f *fakeStore) compare(key string, expected int64, value any) (int64, bool, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return 0, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[key]
	if e.rev != expected {
		return 0, false, nil
	}
	e.rev++
	e.raw = canonical(raw)
	f.entries[key] = e
	return e.rev, true, nil
}

func (f *fakeStore) CompareSettingsRevisions(_ context.Context, expected map[string]int64, values map[string]any) (map[string]int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, want := range expected {
		if f.entries[k].rev != want {
			return nil, false, nil
		}
	}
	revs := make(map[string]int64, len(values))
	for k, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, false, err
		}
		e := f.entries[k]
		e.rev++
		e.raw = canonical(raw)
		f.entries[k] = e
		revs[k] = e.rev
	}
	return revs, true, nil
}

func (f *fakeStore) DeleteSetting(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.entries, key)
	return nil
}

func openReadyBook(t *testing.T, st *fakeStore, initial testDoc) (*Book, testDoc) {
	t.Helper()
	t.Setenv("PERSONA_RELAY_ROW_WRITES", "1")
	var book Book
	var doc testDoc
	rev, engaged, err := book.Open(context.Background(), st, "assistant.relay", &doc)
	if err != nil || !engaged {
		t.Fatalf("Open: engaged=%v err=%v", engaged, err)
	}
	if _, saved, err := book.CompareSettingRevision(context.Background(), "assistant.relay", rev, initial); err != nil || !saved {
		t.Fatalf("seed CompareSettingRevision: saved=%v err=%v", saved, err)
	}
	return &book, cloneTestDoc(initial)
}

func TestAdmitUnlockedDoesNotExposeBeforeCommitAndHandlesWriterLeaseLost(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "existing"}}}}
	book, live := openReadyBook(t, st, initial)
	persisted := cloneTestDoc(live)

	entered := make(chan struct{})
	release := make(chan struct{})
	st.onCompare = func(key string, _ int64, _ any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			close(entered)
			<-release
			return true, 0, false, db.ErrWriterLeaseLost
		}
		return false, 0, false, nil
	}

	var mu sync.Mutex
	loaded := true
	done := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "uncommitted"})
			},
			mergeTestDocDelta, nil, nil)
	}()

	<-entered
	// While DB write & writer-lease check are in flight, drainers reading live MUST NOT see m1.
	mu.Lock()
	if len(live.Queue["conv-a"]) != 1 || live.Queue["conv-a"][0].OnceID != "m0" {
		mu.Unlock()
		t.Fatalf("uncommitted message exposed before DB lease check: %+v", live.Queue["conv-a"])
	}
	mu.Unlock()

	close(release)
	err := <-done
	if !errors.Is(err, db.ErrWriterLeaseLost) {
		t.Fatalf("err = %v, want ErrWriterLeaseLost", err)
	}
	if !loaded {
		t.Fatalf("ErrWriterLeaseLost should not mark state uncertain: loaded=%v", loaded)
	}
	if len(live.Queue["conv-a"]) != 1 || live.Queue["conv-a"][0].OnceID != "m0" {
		t.Fatalf("failed lease write mutated live: %+v", live.Queue["conv-a"])
	}
}

func TestAdmitUnlockedDistinguishesRollbackFromUncertainTimeoutAndConflict(t *testing.T) {
	t.Run("rollback error keeps loaded and leaves live untouched", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)
		st.onCompare = func(string, int64, any) (bool, int64, bool, error) {
			return true, 0, false, &db.SettingsRollbackError{Err: io.ErrUnexpectedEOF}
		}
		var mu sync.Mutex
		loaded := true
		mu.Lock()
		err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "rolled-back"})
			}, mergeTestDocDelta, nil, nil)
		mu.Unlock()
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want io.ErrUnexpectedEOF", err)
		}
		if !loaded {
			t.Fatal("definite SettingsRollbackError should not invalidate loaded")
		}
		if len(live.Queue["conv-a"]) != 1 {
			t.Fatalf("live changed on rollback: %+v", live.Queue["conv-a"])
		}
	})

	t.Run("uncertain timeout after commit invalidates loaded without rolling back DB", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			// Simulate DB committing the write right before the reply times out.
			_, _, _ = st.compare(key, expected, value)
			return true, 0, false, context.DeadlineExceeded
		}
		var mu sync.Mutex
		loaded := true
		mu.Lock()
		err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "committed-on-db"})
			}, mergeTestDocDelta, nil, nil)
		mu.Unlock()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if loaded {
			t.Fatal("uncertain timeout must mark loaded = false so next reader reloads from DB")
		}
		// Reloading from DB recovers the committed message cleanly.
		var reloaded testDoc
		if _, _, err := book.Open(context.Background(), st, "assistant.relay", &reloaded); err != nil {
			t.Fatal(err)
		}
		if len(reloaded.Queue["conv-a"]) != 2 || reloaded.Queue["conv-a"][1].OnceID != "m1" {
			t.Fatalf("DB did not retain committed message on reload: %+v", reloaded.Queue["conv-a"])
		}
	})

	t.Run("exhausted CAS conflicts return ErrConflict without invalidating loaded", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)
		st.onCompare = func(string, int64, any) (bool, int64, bool, error) {
			return true, 0, false, nil
		}
		var mu sync.Mutex
		loaded := true
		mu.Lock()
		err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "conflict"})
			}, mergeTestDocDelta, nil, nil)
		mu.Unlock()
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("err = %v, want ErrConflict", err)
		}
		if !loaded || len(live.Queue["conv-a"]) != 1 {
			t.Fatalf("loaded=%v live=%+v", loaded, live.Queue["conv-a"])
		}
	})
}

func TestAdmitUnlockedMergesExternalDBWriteOnConflict(t *testing.T) {
	st := newFakeStore()
	t1 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	book, live := openReadyBook(t, st, testDoc{
		Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}},
		Spoke: map[string]time.Time{"conv-a": t1},
	})
	persisted := cloneTestDoc(live)

	// External writer appends m_ext to conv-a directly in DB while Book still has rev 1.
	st.putDirect("assistant.relay.conv:conv-a", map[string]any{
		"queue": []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "m_ext", Text: "external"}},
		"spoke": t1,
	})

	var mu sync.Mutex
	loaded := true
	mu.Lock()
	err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
		cloneTestDoc,
		func(cand *testDoc) {
			cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "local"})
		}, mergeTestDocDelta, nil, nil)
	mu.Unlock()
	if err != nil {
		t.Fatalf("AdmitUnlocked: %v", err)
	}
	if len(live.Queue["conv-a"]) != 3 || live.Queue["conv-a"][1].OnceID != "m_ext" || live.Queue["conv-a"][2].OnceID != "m1" {
		t.Fatalf("external DB message lost on CAS conflict: %+v", live.Queue["conv-a"])
	}
}

func TestKeepInFlightMergesDeltaWithoutClobberingDBFields(t *testing.T) {
	st := newFakeStore()
	t1 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	initial := testDoc{
		Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}},
		Hops:  map[string]testHop{"conv-a": {Hop: 2}},
		Spoke: map[string]time.Time{"conv-a": t1},
	}
	book, live := openReadyBook(t, st, initial)
	persisted := cloneTestDoc(live)

	entered := make(chan struct{})
	release := make(chan struct{})
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			close(entered)
			<-release
		}
		return false, 0, false, nil
	}

	var mu sync.Mutex
	loaded := true
	// Simulate userSpoke("conv-a"): updates Spoke and clears Hops, does NOT touch Queue or Spawned.
	mu.Lock()
	live.Spoke["conv-a"] = t2
	delete(live.Hops, "conv-a")
	done := make(chan error, 1)
	go func() {
		done <- book.Unlocked(context.Background(), &mu, &live, &persisted, &loaded, "conv-a")
		mu.Unlock()
	}()

	<-entered
	mu.Lock()
	// DB fresh snapshot has a new external queue message AND a new Spawned entry on conv-a.
	fresh := testDoc{
		Queue:   map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}, {OnceID: "m_db", Text: "from-db"}}},
		Hops:    map[string]testHop{"conv-a": {Hop: 2}},
		Spawned: map[string]testSpawned{"conv-a": {By: "ext"}},
		Spoke:   map[string]time.Time{"conv-a": t1},
	}
	merged := KeepInFlight(book, fresh, live, mergeTestDocDelta)
	mu.Unlock()

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Unlocked: %v", err)
	}

	if len(merged.Queue["conv-a"]) != 2 || merged.Queue["conv-a"][1].OnceID != "m_db" {
		t.Fatalf("KeepInFlight clobbered DB queue message: %+v", merged.Queue["conv-a"])
	}
	if merged.Spawned["conv-a"].By != "ext" {
		t.Fatalf("KeepInFlight clobbered DB spawned entry: %+v", merged.Spawned)
	}
	if !merged.Spoke["conv-a"].Equal(t2) {
		t.Fatalf("KeepInFlight dropped in-flight Spoke update: %v", merged.Spoke["conv-a"])
	}
	if _, still := merged.Hops["conv-a"]; still {
		t.Fatalf("KeepInFlight failed to apply in-flight Hops deletion: %+v", merged.Hops)
	}
}

func TestFlushDoesNotBackfillStaleCacheAcrossInvalidate(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "kept"}}}}
	book, _ := openReadyBook(t, st, initial)

	// Start a Flush for conv-a writing [m0, m1] and pause after CompareSettingRevision succeeds,
	// before Flush backfills b.rows.
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var revMu sync.Mutex
	var expectedRevs []int64
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			revMu.Lock()
			expectedRevs = append(expectedRevs, expected)
			revMu.Unlock()
			rev, saved, err := st.compare(key, expected, value)
			once.Do(func() {
				close(entered)
				<-release
			})
			return true, rev, saved, err
		}
		return false, 0, false, nil
	}

	var wantMu sync.Mutex
	want := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "kept"}, {OnceID: "m1", Text: "flushed"}}}}
	done := make(chan error, 1)
	go func() {
		done <- book.Flush(context.Background(), "conv-a", func() (json.RawMessage, bool) {
			wantMu.Lock()
			defer wantMu.Unlock()
			raw, err := section(&want, "conv-a")
			return raw, err == nil
		})
	}()

	<-entered
	// Simulate CommitTodoAnswer writing conv-a out-of-band (appending "ans") and updating in-memory
	// state + invalidating the Book, exactly as ask_todo_choices.go does under s.relays.mu.
	ansQueue := []testMsg{{OnceID: "m0", Text: "kept"}, {OnceID: "m1", Text: "flushed"}, {OnceID: "ans", Text: "answer"}}
	st.putDirect("assistant.relay.conv:conv-a", map[string]any{"queue": ansQueue})
	wantMu.Lock()
	want.Queue["conv-a"] = slices.Clone(ansQueue)
	wantMu.Unlock()
	book.Invalidate()

	// Verify keep() rejects same-rev backfill when existing.val == nil.
	book.mu.Lock()
	prevRev := book.rows["assistant.relay.conv:conv-a"].rev
	book.keep("assistant.relay.conv:conv-a", row{rev: prevRev, val: []byte(`{"queue":[{"once_id":"m0","text":"kept"}]}`)})
	if book.rows["assistant.relay.conv:conv-a"].val != nil {
		book.mu.Unlock()
		t.Fatal("keep() overwrote invalidated nil val at the same revision")
	}
	book.mu.Unlock()

	// Release Flush: its first iteration must skip backfilling stale val across invalidateGen,
	// so the second CompareSettingRevision still expects revision 1 (not the stale rev 2 from
	// before Invalidate), rereads DB, and preserves "ans" without clobbering it.
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Flush: %v", err)
	}
	revMu.Lock()
	gotRevs := slices.Clone(expectedRevs)
	revMu.Unlock()
	if len(gotRevs) < 2 || gotRevs[0] != 1 || gotRevs[1] != 1 {
		t.Fatalf("expected second CompareSettingRevision to expect rev 1 across Invalidate fence, got %v", gotRevs)
	}
	var dbRow struct {
		Queue []testMsg `json:"queue"`
	}
	if _, ok, err := st.SettingWithRevision(context.Background(), "assistant.relay.conv:conv-a", &dbRow); err != nil || !ok {
		t.Fatalf("read conv-a from DB: ok=%v err=%v", ok, err)
	}
	if !slices.ContainsFunc(dbRow.Queue, func(m testMsg) bool { return m.OnceID == "ans" && m.Text == "answer" }) {
		t.Fatalf("Flush clobbered out-of-band ans row in DB: %+v", dbRow.Queue)
	}
	if len(dbRow.Queue) != 3 || dbRow.Queue[0].OnceID != "m0" || dbRow.Queue[1].OnceID != "m1" || dbRow.Queue[2].OnceID != "ans" {
		t.Fatalf("unexpected DB queue after Flush across Invalidate: %+v", dbRow.Queue)
	}
}

func TestSettingWithRevisionMergesInsteadOfRegressingConcurrentFlush(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "v1"}}}}
	book, _ := openReadyBook(t, st, initial)

	readDone := make(chan struct{})
	resumeRead := make(chan struct{})
	st.onAfterBatchRead = func() {
		close(readDone)
		<-resumeRead
	}

	var out testDoc
	readRes := make(chan int64, 1)
	readErr := make(chan error, 1)
	go func() {
		v, _, err := book.SettingWithRevision(context.Background(), "assistant.relay", &out)
		readRes <- v
		readErr <- err
	}()

	<-readDone
	// While SettingWithRevision holds a stale snapshot (conv-a at rev 1, no conv-new),
	// concurrent Flushes advance conv-a to rev 2 and create brand-new row conv-new at rev 1.
	updatedA := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "v1"}, {OnceID: "m1", Text: "v2"}}}}
	if err := book.Flush(context.Background(), "conv-a", func() (json.RawMessage, bool) {
		raw, err := section(&updatedA, "conv-a")
		return raw, err == nil
	}); err != nil {
		t.Fatalf("Flush conv-a: %v", err)
	}
	createdNew := testDoc{Queue: map[string][]testMsg{"conv-new": {{OnceID: "n1", Text: "brand-new"}}}}
	if err := book.Flush(context.Background(), "conv-new", func() (json.RawMessage, bool) {
		raw, err := section(&createdNew, "conv-new")
		return raw, err == nil
	}); err != nil {
		t.Fatalf("Flush conv-new: %v", err)
	}

	close(resumeRead)
	ver := <-readRes
	if err := <-readErr; err != nil {
		t.Fatalf("SettingWithRevision: %v", err)
	}

	// Install the staged snapshot via a successful commit touching ONLY unrelated conv-b so
	// installSnapshotLocked actually executes, and verify b.rows still preserves conv-a at
	// rev 2 and conv-new at rev 1 alongside the new conv-b at rev 1.
	st.onAfterBatchRead = nil
	docWithB := cloneTestDoc(out)
	docWithB.Queue["conv-b"] = []testMsg{{OnceID: "b1", Text: "added"}}
	if _, saved, err := book.CompareSettingRevision(context.Background(), "assistant.relay", ver, docWithB); err != nil || !saved {
		t.Fatalf("CompareSettingRevision touching only conv-b: saved=%v err=%v", saved, err)
	}

	book.mu.Lock()
	rowsSnap := maps.Clone(book.rows)
	book.mu.Unlock()
	if got := rowsSnap["assistant.relay.conv:conv-a"].rev; got != 2 {
		t.Fatalf("SettingWithRevision regressed conv-a rev to %d, want 2", got)
	}
	if got := rowsSnap["assistant.relay.conv:conv-new"].rev; got != 1 {
		t.Fatalf("SettingWithRevision wiped concurrent new row conv-new: rev=%d, want 1", got)
	}
	if got := rowsSnap["assistant.relay.conv:conv-b"].rev; got != 1 {
		t.Fatalf("committed conv-b row missing from b.rows: rev=%d, want 1", got)
	}
}

// TestFailedWholeSaveRereadDoesNotDropConcurrentAdmit reproduces P1:
// T1 commits conv-a rev 2 via AdmitUnlocked (pausing before reacquiring mu to merge into live).
// Meanwhile T2 runs a whole-state SettingWithRevision reread (seeing rev 2) whose subsequent
// CompareSettingRevision fails. Because SettingWithRevision stages its reread instead of mutating
// b.rows before commit, T1 sees existing.rev < nextRev, merges its durable message into live,
// and a subsequent per-row write on conv-a preserves T1's message in DB.
func TestFailedWholeSaveRereadDoesNotDropConcurrentAdmit(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{
		"conv-a": {{OnceID: "m0", Text: "base"}},
		"conv-b": {{OnceID: "b0", Text: "other"}},
	}}
	book, live := openReadyBook(t, st, initial)
	persisted := cloneTestDoc(live)

	committedA := make(chan struct{})
	releaseA := make(chan struct{})
	var once sync.Once
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			rev, saved, err := st.compare(key, expected, value)
			once.Do(func() {
				close(committedA)
				<-releaseA
			})
			return true, rev, saved, err
		}
		return false, 0, false, nil
	}

	var mu sync.Mutex
	loaded := true
	admitDone := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		admitDone <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "admitted-durable"})
			},
			mergeTestDocDelta, nil, nil)
	}()

	// Wait until T1 has committed conv-a rev 2 to DB, while T1 has not yet reacquired mu to update live/b.rows.
	<-committedA

	// T2 simulates a conflicting whole-state save: SettingWithRevision reads DB (including conv-a rev 2),
	// then T2's second CAS fails (e.g., another row changed or ErrWriterLeaseLost).
	var fresh testDoc
	rereadVer, _, err := book.SettingWithRevision(context.Background(), "assistant.relay", &fresh)
	if err != nil {
		t.Fatalf("SettingWithRevision: %v", err)
	}
	// Make T2's second CAS fail by modifying conv-b directly in DB so CompareSettingsRevisions conflicts.
	st.putDirect("assistant.relay.conv:conv-b", map[string]any{
		"queue": []testMsg{{OnceID: "b0", Text: "other"}, {OnceID: "b_ext", Text: "external"}},
	})
	fresh.Queue["conv-b"] = append(fresh.Queue["conv-b"], testMsg{OnceID: "b1", Text: "t2-attempt"})
	if _, saved, err := book.CompareSettingRevision(context.Background(), "assistant.relay", rereadVer, fresh); err != nil || saved {
		t.Fatalf("expected T2 second CAS to fail: saved=%v err=%v", saved, err)
	}

	// Verify failed T2 did NOT pollute b.rows with conv-a rev 2.
	book.mu.Lock()
	if got := book.rows["assistant.relay.conv:conv-a"].rev; got != 1 {
		book.mu.Unlock()
		t.Fatalf("failed whole-state CAS polluted b.rows[conv-a].rev = %d, want 1", got)
	}
	book.mu.Unlock()

	// Release T1; it must merge m1 into live and return nil.
	close(releaseA)
	if err := <-admitDone; err != nil {
		t.Fatalf("T1 AdmitUnlocked: %v", err)
	}

	mu.Lock()
	if len(live.Queue["conv-a"]) != 2 || live.Queue["conv-a"][1].OnceID != "m1" {
		mu.Unlock()
		t.Fatalf("T1 skipped merging admitted durable message into live: %+v", live.Queue["conv-a"])
	}
	// Follow-up per-row write on conv-a (e.g., userSpoke via Unlocked) must preserve m1 in DB.
	live.Spoke = map[string]time.Time{"conv-a": time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	err = book.Unlocked(context.Background(), &mu, &live, &persisted, &loaded, "conv-a")
	mu.Unlock()
	if err != nil {
		t.Fatalf("follow-up Unlocked: %v", err)
	}

	var dbRow struct {
		Queue []testMsg `json:"queue"`
		Spoke time.Time `json:"spoke"`
	}
	if _, ok, err := st.SettingWithRevision(context.Background(), "assistant.relay.conv:conv-a", &dbRow); err != nil || !ok {
		t.Fatalf("read conv-a from DB: ok=%v err=%v", ok, err)
	}
	if len(dbRow.Queue) != 2 || dbRow.Queue[1].OnceID != "m1" || dbRow.Spoke.IsZero() {
		t.Fatalf("admitted durable message silently dropped on follow-up row write: %+v", dbRow)
	}
}

func TestAdmitUnlockedPostCommitFlushFailureDoesNotMisreportDurableCommit(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}}
	book, live := openReadyBook(t, st, initial)
	persisted := cloneTestDoc(live)

	entered := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			calls++
			if calls == 1 {
				rev, saved, err := st.compare(key, expected, value)
				close(entered)
				<-release
				return true, rev, saved, err
			}
			// Fail the post-commit follow-up flush with a transient error.
			return true, 0, false, io.ErrUnexpectedEOF
		}
		return false, 0, false, nil
	}

	var mu sync.Mutex
	loaded := true
	var postErr error
	done := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "durable"})
			},
			mergeTestDocDelta, nil, func(err error) { postErr = err })
	}()

	<-entered
	// Trigger Invalidate while the primary commit is in flight so AdmitUnlocked performs a follow-up flush.
	book.Invalidate()
	close(release)

	if err := <-done; err != nil {
		t.Fatalf("AdmitUnlocked misreported durable commit as failed on post-commit flush error: %v", err)
	}
	if !errors.Is(postErr, io.ErrUnexpectedEOF) {
		t.Fatalf("expected post-commit error callback with ErrUnexpectedEOF, got %v", postErr)
	}
	if len(live.Queue["conv-a"]) != 2 || live.Queue["conv-a"][1].OnceID != "m1" {
		t.Fatalf("live missing committed message: %+v", live.Queue["conv-a"])
	}
}

func TestUnlockedRespectsLoadedFalseAndRestoresPersistedOnFailure(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}}
	book, live := openReadyBook(t, st, initial)
	persisted := cloneTestDoc(live)

	var mu sync.Mutex
	loaded := false
	mu.Lock()
	live.Queue["conv-a"] = append(live.Queue["conv-a"], testMsg{OnceID: "m1", Text: "should-not-write"})
	err := book.Unlocked(context.Background(), &mu, &live, &persisted, &loaded, "conv-a")
	mu.Unlock()
	if !errors.Is(err, ErrReloaded) {
		t.Fatalf("Unlocked with loaded=false err = %v, want ErrReloaded", err)
	}
	if len(persisted.Queue["conv-a"]) != 1 {
		t.Fatalf("persisted mutated when loaded=false: %+v", persisted.Queue["conv-a"])
	}

	// Now test loaded turning false mid-flight (before Flush writes).
	loaded = true
	entered := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		calls++
		if calls == 1 {
			// Force conflict so Flush loops back to snapshot(), where loaded is now false.
			close(entered)
			<-release
			return true, 0, false, nil
		}
		return false, 0, false, nil
	}
	done := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		done <- book.Unlocked(context.Background(), &mu, &live, &persisted, &loaded, "conv-a")
	}()
	<-entered
	mu.Lock()
	loaded = false
	mu.Unlock()
	close(release)
	if err := <-done; !errors.Is(err, ErrReloaded) {
		t.Fatalf("Unlocked after mid-flight loaded=false err = %v, want ErrReloaded", err)
	}
}

func TestInvalidateFollowedBySameRevRereadDoesNotRewriteUnchangedRows(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{
		"conv-a": {{OnceID: "a0", Text: "unchanged-a"}},
		"conv-b": {{OnceID: "b0", Text: "unchanged-b"}},
		"conv-c": {{OnceID: "c0", Text: "changed-c"}},
	}}
	book, doc := openReadyBook(t, st, initial)

	// Simulate an out-of-band write touching ONLY conv-c, followed by Invalidate().
	st.putDirect("assistant.relay.conv:conv-c", map[string]any{
		"queue": []testMsg{{OnceID: "c0", Text: "changed-c"}, {OnceID: "c1", Text: "oob"}},
	})
	book.Invalidate()

	// Whole-state reread + commit changing only conv-c should refill conv-a and conv-b at their
	// unchanged revisions and write ONLY conv-c, not rewrite all unchanged rows.
	var fresh testDoc
	ver, _, err := book.SettingWithRevision(context.Background(), "assistant.relay", &fresh)
	if err != nil {
		t.Fatalf("SettingWithRevision: %v", err)
	}
	doc = cloneTestDoc(fresh)
	doc.Queue["conv-c"] = append(doc.Queue["conv-c"], testMsg{OnceID: "c2", Text: "next"})

	expected, values, done, ok, err := book.Changes("assistant.relay", ver, doc)
	if err != nil || !ok {
		t.Fatalf("Changes: ok=%v err=%v", ok, err)
	}
	if len(values) != 1 {
		t.Fatalf("expected only conv-c to be written after Invalidate+reread, got keys %v", slices.Collect(maps.Keys(values)))
	}
	if _, hasC := values["assistant.relay.conv:conv-c"]; !hasC {
		t.Fatalf("expected conv-c in write set, got %v", slices.Collect(maps.Keys(values)))
	}
	revs, saved, err := st.CompareSettingsRevisions(context.Background(), expected, values)
	if err != nil || !saved {
		t.Fatalf("CompareSettingsRevisions: saved=%v err=%v", saved, err)
	}
	nextVer := done(revs)

	// Verify b.rows refilled val for conv-a and conv-b at the same revision so subsequent writes skip them too.
	book.mu.Lock()
	valA := book.rows["assistant.relay.conv:conv-a"].val
	valB := book.rows["assistant.relay.conv:conv-b"].val
	book.mu.Unlock()
	if valA == nil || valB == nil {
		t.Fatalf("unchanged rows were not refilled after Invalidate+reread+commit: valA=%v valB=%v", valA, valB)
	}

	// Next write changing only conv-b must still skip conv-a and conv-c.
	doc.Queue["conv-b"] = append(doc.Queue["conv-b"], testMsg{OnceID: "b1", Text: "after"})
	_, values2, _, ok2, err2 := book.Changes("assistant.relay", nextVer, doc)
	if err2 != nil || !ok2 {
		t.Fatalf("second Changes: ok=%v err=%v", ok2, err2)
	}
	if len(values2) != 1 || values2["assistant.relay.conv:conv-b"] == nil {
		t.Fatalf("expected only conv-b in second write set, got %v", slices.Collect(maps.Keys(values2)))
	}
}

// TestAdmitUnlockedOutOfBandOverwriteFailedFollowUpRetryPreservesMessage reproduces P1:
// T1 commits [m0, m1] via AdmitUnlocked; before T1 reacquires mu, an out-of-band writer
// overwrites conv-a with [m0, ans], sets persisted=[m0, ans], and calls Invalidate.
// T1's follow-up flush fails transiently so a background whole-state retry runs.
// Preserving the post-Invalidate persisted baseline [m0, ans] ensures the whole-state retry
// replays m1 as a delta and retains [m0, ans, m1] in DB.
func TestAdmitUnlockedOutOfBandOverwriteFailedFollowUpRetryPreservesMessage(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}}
	book, live := openReadyBook(t, st, initial)
	persisted := cloneTestDoc(live)

	committedA := make(chan struct{})
	releaseA := make(chan struct{})
	var callMu sync.Mutex
	calls := 0
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			callMu.Lock()
			calls++
			c := calls
			callMu.Unlock()
			switch c {
			case 1:
				rev, saved, err := st.compare(key, expected, value)
				close(committedA)
				<-releaseA
				return true, rev, saved, err
			case 2:
				// Simulate transient network failure during the post-Invalidate follow-up flush.
				return true, 0, false, io.ErrUnexpectedEOF
			}
		}
		return false, 0, false, nil
	}

	var mu sync.Mutex
	loaded := true
	var postErr error
	admitDone := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		admitDone <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "admitted"})
			},
			mergeTestDocDelta, nil, func(err error) { postErr = err })
	}()

	<-committedA
	// Simulate concurrent CommitTodoAnswer overwriting conv-a unconditionally to [m0, ans]
	// and updating live/persisted + invalidating the Book.
	mu.Lock()
	ansQueue := []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "ans", Text: "answer"}}
	st.putDirect("assistant.relay.conv:conv-a", map[string]any{"queue": ansQueue})
	live.Queue["conv-a"] = slices.Clone(ansQueue)
	persisted = cloneTestDoc(live)
	book.Invalidate()
	mu.Unlock()

	close(releaseA)
	if err := <-admitDone; err != nil {
		t.Fatalf("AdmitUnlocked: %v", err)
	}
	if !errors.Is(postErr, io.ErrUnexpectedEOF) {
		t.Fatalf("postErr = %v, want io.ErrUnexpectedEOF", postErr)
	}

	mu.Lock()
	if len(live.Queue["conv-a"]) != 3 || live.Queue["conv-a"][0].OnceID != "m0" || live.Queue["conv-a"][1].OnceID != "ans" || live.Queue["conv-a"][2].OnceID != "m1" {
		mu.Unlock()
		t.Fatalf("live missing merged messages: %+v", live.Queue["conv-a"])
	}
	if len(persisted.Queue["conv-a"]) != 2 || persisted.Queue["conv-a"][0].OnceID != "m0" || persisted.Queue["conv-a"][1].OnceID != "ans" {
		mu.Unlock()
		t.Fatalf("persisted baseline was overwritten instead of keeping post-Invalidate [m0, ans]: %+v", persisted.Queue["conv-a"])
	}
	// Simulate the scheduled background whole-state retry (commitRelayLocked + RunSettingCAS).
	base := cloneTestDoc(persisted)
	target := cloneTestDoc(live)
	var fresh testDoc
	rereadVer, _, err := book.SettingWithRevision(context.Background(), "assistant.relay", &fresh)
	if err != nil {
		mu.Unlock()
		t.Fatalf("SettingWithRevision: %v", err)
	}
	merged := mergeTestDocDelta(base, target, fresh)
	if _, saved, err := book.CompareSettingRevision(context.Background(), "assistant.relay", rereadVer, merged); err != nil || !saved {
		mu.Unlock()
		t.Fatalf("whole-state retry CompareSettingRevision: saved=%v err=%v", saved, err)
	}
	live, persisted = cloneTestDoc(merged), cloneTestDoc(merged)
	mu.Unlock()

	var dbRow struct {
		Queue []testMsg `json:"queue"`
	}
	if _, ok, err := st.SettingWithRevision(context.Background(), "assistant.relay.conv:conv-a", &dbRow); err != nil || !ok {
		t.Fatalf("read conv-a from DB: ok=%v err=%v", ok, err)
	}
	if len(dbRow.Queue) != 3 || dbRow.Queue[0].OnceID != "m0" || dbRow.Queue[1].OnceID != "ans" || dbRow.Queue[2].OnceID != "m1" {
		t.Fatalf("whole-state retry lost committed message: got %+v, want [m0 ans m1]", dbRow.Queue)
	}
}

func TestAdmitUnlockedVerifiesRowOnReloadAndNonRetryableFollowUpError(t *testing.T) {
	t.Run("loaded false with committed message still in DB returns nil", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		release := make(chan struct{})
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				rev, saved, err := st.compare(key, expected, value)
				close(committed)
				<-release
				return true, rev, saved, err
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "kept"})
				}, mergeTestDocDelta, nil, nil)
		}()

		<-committed
		mu.Lock()
		loaded = false
		mu.Unlock()
		close(release)

		if err := <-done; err != nil {
			t.Fatalf("err = %v, want nil when DB row still holds committed message", err)
		}
	})

	t.Run("loaded false after out-of-band overwrite returns ErrReloaded", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		release := make(chan struct{})
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				rev, saved, err := st.compare(key, expected, value)
				close(committed)
				<-release
				return true, rev, saved, err
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "wiped"})
				}, mergeTestDocDelta, nil, nil)
		}()

		<-committed
		mu.Lock()
		st.putDirect("assistant.relay.conv:conv-a", map[string]any{
			"queue": []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "ans", Text: "overwrite"}},
		})
		loaded = false
		mu.Unlock()
		close(release)

		if err := <-done; !errors.Is(err, ErrReloaded) {
			t.Fatalf("err = %v, want ErrReloaded when DB row lost committed message", err)
		}
	})

	t.Run("epoch change after out-of-band overwrite returns ErrReloaded", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		release := make(chan struct{})
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				rev, saved, err := st.compare(key, expected, value)
				close(committed)
				<-release
				return true, rev, saved, err
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "wiped"})
				}, mergeTestDocDelta, nil, nil)
		}()

		<-committed
		// Overwrite DB out-of-band and reload Book (advancing epoch and loading rev 3 without m1).
		mu.Lock()
		st.putDirect("assistant.relay.conv:conv-a", map[string]any{
			"queue": []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "ans", Text: "overwrite"}},
		})
		var reloaded testDoc
		if _, _, err := book.Open(context.Background(), st, "assistant.relay", &reloaded); err != nil {
			mu.Unlock()
			t.Fatalf("Open: %v", err)
		}
		live, persisted = cloneTestDoc(reloaded), cloneTestDoc(reloaded)
		mu.Unlock()
		close(release)

		if err := <-done; !errors.Is(err, ErrReloaded) {
			t.Fatalf("err = %v, want ErrReloaded after epoch reload without committed message", err)
		}
	})

	t.Run("follow-up flush ErrNotReady after overwrite returns ErrReloaded", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		releaseCommit := make(chan struct{})
		followUpEntered := make(chan struct{})
		releaseFollowUp := make(chan struct{})
		var callMu sync.Mutex
		calls := 0
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				callMu.Lock()
				calls++
				c := calls
				callMu.Unlock()
				switch c {
				case 1:
					rev, saved, err := st.compare(key, expected, value)
					close(committed)
					<-releaseCommit
					return true, rev, saved, err
				case 2:
					// Force CAS conflict on follow-up flush attempt 1 so flushLocked loops back
					// to snapshot(), where loaded is now false and returns ErrNotReady.
					close(followUpEntered)
					<-releaseFollowUp
					return true, 0, false, nil
				}
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		postCalled := false
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "wiped"})
				}, mergeTestDocDelta, nil, func(error) { postCalled = true })
		}()

		<-committed
		mu.Lock()
		ansQueue := []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "ans", Text: "overwrite"}}
		st.putDirect("assistant.relay.conv:conv-a", map[string]any{"queue": ansQueue})
		live.Queue["conv-a"] = slices.Clone(ansQueue)
		persisted = cloneTestDoc(live)
		book.Invalidate()
		mu.Unlock()
		close(releaseCommit)

		<-followUpEntered
		mu.Lock()
		loaded = false
		mu.Unlock()
		close(releaseFollowUp)

		if err := <-done; !errors.Is(err, ErrReloaded) {
			t.Fatalf("err = %v, want ErrReloaded when follow-up flush hits ErrNotReady and DB lacks m1", err)
		}
		if postCalled {
			t.Fatal("onPostCommitErr should not be called when returning ErrReloaded")
		}
	})

	t.Run("follow-up flush ErrNotReady when DB still holds commit returns nil", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{
			"conv-a": {{OnceID: "m0", Text: "base"}},
			"conv-b": {{OnceID: "b0", Text: "other"}},
		}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		releaseCommit := make(chan struct{})
		followUpEntered := make(chan struct{})
		releaseFollowUp := make(chan struct{})
		var callMu sync.Mutex
		calls := 0
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				callMu.Lock()
				calls++
				c := calls
				callMu.Unlock()
				switch c {
				case 1:
					rev, saved, err := st.compare(key, expected, value)
					close(committed)
					<-releaseCommit
					return true, rev, saved, err
				case 2:
					close(followUpEntered)
					<-releaseFollowUp
					return true, 0, false, nil
				}
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "kept"})
				}, mergeTestDocDelta, nil, nil)
		}()

		<-committed
		// Invalidate caused by an unrelated conversation (conv-b); DB conv-a still holds [m0, m1].
		mu.Lock()
		st.putDirect("assistant.relay.conv:conv-b", map[string]any{
			"queue": []testMsg{{OnceID: "b0", Text: "other"}, {OnceID: "b1", Text: "oob"}},
		})
		book.Invalidate()
		mu.Unlock()
		close(releaseCommit)

		<-followUpEntered
		mu.Lock()
		loaded = false
		mu.Unlock()
		close(releaseFollowUp)

		if err := <-done; err != nil {
			t.Fatalf("err = %v, want nil when follow-up flush hits ErrNotReady but DB still holds committed message", err)
		}
	})

	t.Run("loaded false with row modified by another writer but m1 still present returns nil", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		release := make(chan struct{})
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				rev, saved, err := st.compare(key, expected, value)
				close(committed)
				<-release
				return true, rev, saved, err
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "kept"})
				}, mergeTestDocDelta, nil, nil)
		}()

		<-committed
		// Advance DB conv-a to rev 3 with an extra message alongside m1 so verifyCommittedRow
		// bypasses the equal-rev fast path and exercises the merge verification branch.
		mu.Lock()
		st.putDirect("assistant.relay.conv:conv-a", map[string]any{
			"queue": []testMsg{
				{OnceID: "m0", Text: "base"},
				{OnceID: "m1", Text: "kept"},
				{OnceID: "m_other", Text: "concurrent"},
			},
		})
		loaded = false
		mu.Unlock()
		close(release)

		if err := <-done; err != nil {
			t.Fatalf("err = %v, want nil when modified DB row still holds m1", err)
		}
	})

	t.Run("loaded false when verify reread fails returns ErrReloaded", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		release := make(chan struct{})
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				rev, saved, err := st.compare(key, expected, value)
				close(committed)
				<-release
				return true, rev, saved, err
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "unverified"})
				}, mergeTestDocDelta, nil, nil)
		}()

		<-committed
		mu.Lock()
		st.onRead = func(key string) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				return true, 0, false, io.ErrUnexpectedEOF
			}
			return false, 0, false, nil
		}
		loaded = false
		mu.Unlock()
		close(release)

		if err := <-done; !errors.Is(err, ErrReloaded) {
			t.Fatalf("err = %v, want ErrReloaded when verify reread fails", err)
		}
	})

	t.Run("non-retryable follow-up flush error with loaded true clears loaded and returns ErrReloaded", func(t *testing.T) {
		st := newFakeStore()
		book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
		persisted := cloneTestDoc(live)

		committed := make(chan struct{})
		release := make(chan struct{})
		var callMu sync.Mutex
		calls := 0
		st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
			if key == "assistant.relay.conv:conv-a" {
				callMu.Lock()
				calls++
				c := calls
				callMu.Unlock()
				switch c {
				case 1:
					rev, saved, err := st.compare(key, expected, value)
					close(committed)
					<-release
					return true, rev, saved, err
				case 2:
					// Non-retryable error (context.Canceled is excluded from db.IsTransientWriteError).
					return true, 0, false, context.Canceled
				}
			}
			return false, 0, false, nil
		}

		var mu sync.Mutex
		loaded := true
		postCalled := false
		done := make(chan error, 1)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
				cloneTestDoc,
				func(cand *testDoc) {
					cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "wiped"})
				}, mergeTestDocDelta, nil, func(error) { postCalled = true })
		}()

		<-committed
		mu.Lock()
		ansQueue := []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "ans", Text: "overwrite"}}
		st.putDirect("assistant.relay.conv:conv-a", map[string]any{"queue": ansQueue})
		live.Queue["conv-a"] = slices.Clone(ansQueue)
		persisted = cloneTestDoc(live)
		book.Invalidate()
		mu.Unlock()
		close(release)

		if err := <-done; !errors.Is(err, ErrReloaded) {
			t.Fatalf("err = %v, want ErrReloaded on non-retryable follow-up error after overwrite", err)
		}
		mu.Lock()
		stillLoaded := loaded
		mu.Unlock()
		if stillLoaded {
			t.Fatal("expected loaded to be cleared to false before returning ErrReloaded")
		}
		if postCalled {
			t.Fatal("onPostCommitErr should not be called when returning ErrReloaded")
		}
	})
}

// TestAdmitUnlockedFollowUpFlushRegistersInFlightForConcurrentWholeSave reproduces the P1 race:
// while AdmitUnlocked's post-Invalidate follow-up flush is in flight with mu released, a concurrent
// whole-state save runs under mu, hits a conflict reread seeing [m0, ans], and calls KeepInFlight.
// Because the follow-up flush registered conv-a in b.flying with its post-Invalidate baseline [m0, ans],
// KeepInFlight preserves m1 so both memory and DB keep [m0, ans, m1].
func TestAdmitUnlockedFollowUpFlushRegistersInFlightForConcurrentWholeSave(t *testing.T) {
	st := newFakeStore()
	initial := testDoc{Queue: map[string][]testMsg{
		"conv-a": {{OnceID: "m0", Text: "base"}},
		"conv-b": {{OnceID: "b0", Text: "other"}},
	}}
	book, live := openReadyBook(t, st, initial)
	persisted := cloneTestDoc(live)

	committedA := make(chan struct{})
	releaseCommit := make(chan struct{})
	followUpPaused := make(chan struct{})
	releaseFollowUp := make(chan struct{})
	var callMu sync.Mutex
	calls := 0
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			callMu.Lock()
			calls++
			c := calls
			callMu.Unlock()
			switch c {
			case 1:
				rev, saved, err := st.compare(key, expected, value)
				close(committedA)
				<-releaseCommit
				return true, rev, saved, err
			case 2:
				close(followUpPaused)
				<-releaseFollowUp
				return false, 0, false, nil
			}
		}
		return false, 0, false, nil
	}

	var mu sync.Mutex
	loaded := true
	admitDone := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		admitDone <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "admitted"})
			}, mergeTestDocDelta, nil, nil)
	}()

	<-committedA
	// Out-of-band CommitTodoAnswer overwrites conv-a to [m0, ans], updates live/persisted, and calls Invalidate.
	mu.Lock()
	ansQueue := []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "ans", Text: "answer"}}
	st.putDirect("assistant.relay.conv:conv-a", map[string]any{"queue": ansQueue})
	live.Queue["conv-a"] = slices.Clone(ansQueue)
	persisted = cloneTestDoc(live)
	book.Invalidate()
	mu.Unlock()
	close(releaseCommit)

	// Wait until follow-up flush has advanced persisted to live and paused mid-CAS with mu released.
	<-followUpPaused

	// Simulate a concurrent whole-state save under mu (commitRelayLocked + commitRelayWithLocked):
	// conflict reread reads [m0, ans] from DB and runs KeepInFlight before merging base->target.
	mu.Lock()
	live.Queue["conv-b"] = append(live.Queue["conv-b"], testMsg{OnceID: "b1", Text: "concurrent-save"})
	base := cloneTestDoc(persisted)
	target := cloneTestDoc(live)
	var fresh testDoc
	rereadVer, _, err := book.SettingWithRevision(context.Background(), "assistant.relay", &fresh)
	if err != nil {
		mu.Unlock()
		t.Fatalf("SettingWithRevision: %v", err)
	}
	fresh = KeepInFlight(book, fresh, live, mergeTestDocDelta)
	merged := mergeTestDocDelta(base, target, fresh)
	if _, saved, err := book.CompareSettingRevision(context.Background(), "assistant.relay", rereadVer, merged); err != nil || !saved {
		mu.Unlock()
		t.Fatalf("concurrent whole-state CompareSettingRevision: saved=%v err=%v", saved, err)
	}
	persisted = cloneTestDoc(merged)
	book.SyncInFlight(&persisted)
	live = cloneTestDoc(merged)
	mu.Unlock()

	close(releaseFollowUp)
	if err := <-admitDone; err != nil {
		t.Fatalf("AdmitUnlocked: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(book.flying) != 0 {
		t.Fatalf("expected b.flying to be empty after follow-up flush, got %d entries", len(book.flying))
	}
	if len(live.Queue["conv-a"]) != 3 || live.Queue["conv-a"][0].OnceID != "m0" || live.Queue["conv-a"][1].OnceID != "ans" || live.Queue["conv-a"][2].OnceID != "m1" {
		t.Fatalf("live dropped m1 during concurrent whole-state save: %+v", live.Queue["conv-a"])
	}
	if len(persisted.Queue["conv-a"]) != 3 || persisted.Queue["conv-a"][2].OnceID != "m1" {
		t.Fatalf("persisted dropped m1 during concurrent whole-state save: %+v", persisted.Queue["conv-a"])
	}
	var dbRow struct {
		Queue []testMsg `json:"queue"`
	}
	if _, ok, err := st.SettingWithRevision(context.Background(), "assistant.relay.conv:conv-a", &dbRow); err != nil || !ok {
		t.Fatalf("read conv-a from DB: ok=%v err=%v", ok, err)
	}
	if len(dbRow.Queue) != 3 || dbRow.Queue[0].OnceID != "m0" || dbRow.Queue[1].OnceID != "ans" || dbRow.Queue[2].OnceID != "m1" {
		t.Fatalf("DB dropped m1 during concurrent whole-state save: got %+v, want [m0 ans m1]", dbRow.Queue)
	}
}

// TestAdmitUnlockedLateCommitAfterInvalidatePreservesOnceIDForIdempotentReplay pins that
// when a late commit returns after Invalidate and existing.rev >= nextRev, AdmitUnlocked
// re-merges the message with its exact OnceID intact so receiver-side once_id deduplication
// (Deliveries.OnceQueued) remains idempotent if already delivered, while recovering it if
// an out-of-band write overwrote it.
func TestAdmitUnlockedLateCommitAfterInvalidatePreservesOnceIDForIdempotentReplay(t *testing.T) {
	st := newFakeStore()
	book, live := openReadyBook(t, st, testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "base"}}}})
	persisted := cloneTestDoc(live)

	committed := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			rev, saved, err := st.compare(key, expected, value)
			once.Do(func() {
				close(committed)
				<-release
			})
			return true, rev, saved, err
		}
		return false, 0, false, nil
	}

	var mu sync.Mutex
	loaded := true
	done := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, &loaded, "conv-a", true,
			cloneTestDoc,
			func(cand *testDoc) {
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "relay-once-1", Text: "durable"})
			}, mergeTestDocDelta, nil, nil)
	}()

	<-committed
	// Simulate Invalidate + a whole-state save advancing b.rows[conv-a].rev to >= nextRev (rev 3)
	// without relay-once-1 in live/DB.
	mu.Lock()
	ansQueue := []testMsg{{OnceID: "m0", Text: "base"}, {OnceID: "ans", Text: "answer"}}
	st.putDirect("assistant.relay.conv:conv-a", map[string]any{"queue": ansQueue})
	live.Queue["conv-a"] = slices.Clone(ansQueue)
	persisted = cloneTestDoc(live)
	book.Invalidate()
	var fresh testDoc
	ver, _, err := book.SettingWithRevision(context.Background(), "assistant.relay", &fresh)
	if err != nil {
		mu.Unlock()
		t.Fatalf("SettingWithRevision: %v", err)
	}
	if _, saved, err := book.CompareSettingRevision(context.Background(), "assistant.relay", ver, fresh); err != nil || !saved {
		mu.Unlock()
		t.Fatalf("CompareSettingRevision advancing rev after Invalidate: saved=%v err=%v", saved, err)
	}
	mu.Unlock()
	close(release)

	if err := <-done; err != nil {
		t.Fatalf("AdmitUnlocked: %v", err)
	}

	var dbRow struct {
		Queue []testMsg `json:"queue"`
	}
	if _, ok, err := st.SettingWithRevision(context.Background(), "assistant.relay.conv:conv-a", &dbRow); err != nil || !ok {
		t.Fatalf("read conv-a from DB: ok=%v err=%v", ok, err)
	}
	if len(dbRow.Queue) != 3 || dbRow.Queue[2].OnceID != "relay-once-1" || dbRow.Queue[2].Text != "durable" {
		t.Fatalf("re-merged message lost stable OnceID: %+v", dbRow.Queue)
	}
}
