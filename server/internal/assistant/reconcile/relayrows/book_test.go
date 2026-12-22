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
	mu                sync.Mutex
	entries           map[string]fakeEntry
	onCompare         func(key string, expected int64, value any) (handled bool, rev int64, saved bool, err error)
	onAfterBatchRead  func()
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
	uncertainCalled := false
	done := make(chan error, 1)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		done <- AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, "conv-a",
			func() bool { return loaded },
			func() { uncertainCalled = true; loaded = false },
			func(cur testDoc) (testDoc, testDoc) {
				base, cand := cloneTestDoc(cur), cloneTestDoc(cur)
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "uncommitted"})
				return base, cand
			},
			mergeTestDocDelta)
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
	if uncertainCalled || !loaded {
		t.Fatalf("ErrWriterLeaseLost should not mark state uncertain: uncertainCalled=%v loaded=%v", uncertainCalled, loaded)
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
		err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, "conv-a",
			func() bool { return loaded }, func() { loaded = false },
			func(cur testDoc) (testDoc, testDoc) {
				base, cand := cloneTestDoc(cur), cloneTestDoc(cur)
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "rolled-back"})
				return base, cand
			}, mergeTestDocDelta)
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
		err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, "conv-a",
			func() bool { return loaded }, func() { loaded = false },
			func(cur testDoc) (testDoc, testDoc) {
				base, cand := cloneTestDoc(cur), cloneTestDoc(cur)
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "committed-on-db"})
				return base, cand
			}, mergeTestDocDelta)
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
		err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, "conv-a",
			func() bool { return loaded }, func() { loaded = false },
			func(cur testDoc) (testDoc, testDoc) {
				base, cand := cloneTestDoc(cur), cloneTestDoc(cur)
				cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "conflict"})
				return base, cand
			}, mergeTestDocDelta)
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
	mu.Lock()
	err := AdmitUnlocked(context.Background(), book, &mu, &live, &persisted, "conv-a",
		func() bool { return true }, func() {},
		func(cur testDoc) (testDoc, testDoc) {
			base, cand := cloneTestDoc(cur), cloneTestDoc(cur)
			cand.Queue["conv-a"] = append(cand.Queue["conv-a"], testMsg{OnceID: "m1", Text: "local"})
			return base, cand
		}, mergeTestDocDelta)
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
	// Simulate userSpoke("conv-a"): updates Spoke and clears Hops, does NOT touch Queue or Spawned.
	mu.Lock()
	live.Spoke["conv-a"] = t2
	delete(live.Hops, "conv-a")
	done := make(chan error, 1)
	go func() {
		done <- book.Unlocked(context.Background(), &mu, &live, &persisted, "conv-a")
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
	st.onCompare = func(key string, expected int64, value any) (bool, int64, bool, error) {
		if key == "assistant.relay.conv:conv-a" {
			rev, saved, err := st.compare(key, expected, value)
			once.Do(func() {
				close(entered)
				<-release
			})
			return true, rev, saved, err
		}
		return false, 0, false, nil
	}

	done := make(chan error, 1)
	want := testDoc{Queue: map[string][]testMsg{"conv-a": {{OnceID: "m0", Text: "kept"}, {OnceID: "m1", Text: "flushed"}}}}
	go func() {
		done <- book.Flush(context.Background(), "conv-a", func() (json.RawMessage, bool) {
			raw, err := section(&want, "conv-a")
			return raw, err == nil
		})
	}()

	<-entered
	// Simulate CommitTodoAnswer writing conv-a out-of-band and invalidating the Book.
	st.putDirect("assistant.relay.conv:conv-a", map[string]any{
		"queue": []testMsg{{OnceID: "m0", Text: "kept"}, {OnceID: "m1", Text: "flushed"}, {OnceID: "ans", Text: "answer"}},
	})
	book.Invalidate()
	// Also verify keep() rejects same-rev backfill when existing.val == nil.
	book.mu.Lock()
	prevRev := book.rows["assistant.relay.conv:conv-a"].rev
	book.keep("assistant.relay.conv:conv-a", row{rev: prevRev, val: []byte(`{"queue":[{"once_id":"m0","text":"kept"}]}`)})
	if book.rows["assistant.relay.conv:conv-a"].val != nil {
		book.mu.Unlock()
		t.Fatal("keep() overwrote invalidated nil val at the same revision")
	}
	book.mu.Unlock()

	// Release Flush; its first iteration must not backfill stale val across invalidateGen,
	// and its subsequent iteration must converge without reviving/hiding the invalidated row.
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Flush: %v", err)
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
	readRes := make(chan error, 1)
	go func() {
		_, _, err := book.SettingWithRevision(context.Background(), "assistant.relay", &out)
		readRes <- err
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
	if err := <-readRes; err != nil {
		t.Fatalf("SettingWithRevision: %v", err)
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
}
