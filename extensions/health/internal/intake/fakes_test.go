package intake

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

type fakeStore struct {
	mu sync.Mutex

	clock *testClock
	seq   int64

	entries    map[EntryID]Entry
	settings   Settings
	items      ItemState
	reminder   ReminderState
	receipt    ImportReceipt
	hasReceipt bool

	itemWrites int
}

func newFakeStore(clock *testClock) *fakeStore {
	return &fakeStore{
		clock:    clock,
		entries:  make(map[EntryID]Entry),
		settings: DefaultSettings(),
	}
}

func cloneReminder(state ReminderState) ReminderState {
	out := state
	if state.Pending != nil {
		pending := *state.Pending
		out.Pending = &pending
	}
	return out
}

func cloneItems(state ItemState) ItemState {
	state.Items = cloneIDs(state.Items)
	state.Unknown = cloneIDs(state.Unknown)
	return state
}

func (s *fakeStore) AddEntry(_ context.Context, command AddEntry) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.entries[command.ID]; ok {
		if command.Operation != "" && (existing.Kind != command.Kind || existing.Amount != command.Amount ||
			!existing.At.Equal(command.At) || existing.Note != command.Note) {
			return existing, false, ErrOperationConflict
		}
		return existing, false, nil
	}
	s.seq++
	entry := Entry{
		ID:        command.ID,
		Kind:      command.Kind,
		Amount:    command.Amount,
		At:        command.At,
		Note:      command.Note,
		Zone:      command.Zone,
		Seq:       s.seq,
		CreatedAt: s.clock.Now(),
	}
	s.entries[entry.ID] = entry
	return entry, true, nil
}

func (s *fakeStore) UndoEntry(_ context.Context, id EntryID) (*Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[id]
	if !ok {
		return nil, false, nil
	}
	if entry.DeletedAt == nil {
		now := s.clock.Now()
		entry.DeletedAt = &now
		s.seq++
		entry.Seq = s.seq
		s.entries[id] = entry
		return &entry, true, nil
	}
	return &entry, false, nil
}

func (s *fakeStore) EntriesBetween(_ context.Context, from, until time.Time) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Entry{}
	for _, entry := range s.entries {
		if entry.DeletedAt == nil && !entry.At.Before(from) && entry.At.Before(until) {
			out = append(out, entry)
		}
	}
	return out, nil
}

func (s *fakeStore) LoadSettings(_ context.Context) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings, nil
}

func (s *fakeStore) SaveSettings(_ context.Context, settings Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = settings
	return nil
}

func (s *fakeStore) LoadItems(_ context.Context) (ItemState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneItems(s.items), nil
}

func (s *fakeStore) SaveItems(_ context.Context, expected int64, next ItemState) (ItemState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items.Revision != expected {
		return ItemState{}, ErrRevisionConflict
	}
	s.itemWrites++
	next.Revision = expected + 1
	next.Saved = true
	s.items = cloneItems(next)
	return cloneItems(next), nil
}

func sameReminder(a, b ReminderState) bool {
	if !a.Last.Equal(b.Last) || !a.Snooze.Equal(b.Snooze) || a.Reason != b.Reason {
		return false
	}
	if a.Pending == nil || b.Pending == nil {
		return a.Pending == nil && b.Pending == nil
	}
	return a.Pending.OccurrenceID == b.Pending.OccurrenceID &&
		a.Pending.Title == b.Pending.Title && a.Pending.Body == b.Pending.Body &&
		a.Pending.RetryAt.Equal(b.Pending.RetryAt)
}

func (s *fakeStore) LoadReminder(_ context.Context) (ReminderState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneReminder(s.reminder), nil
}

func (s *fakeStore) CompareAndSetReminder(_ context.Context, expected, next ReminderState) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !sameReminder(s.reminder, expected) {
		return false, nil
	}
	s.reminder = cloneReminder(next)
	return true, nil
}

func (s *fakeStore) ImportEntries(_ context.Context, rows []Entry) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	added := 0
	for _, row := range rows {
		if _, exists := s.entries[row.ID]; exists {
			continue
		}
		s.seq++
		row.Seq = s.seq
		if row.CreatedAt.IsZero() {
			row.CreatedAt = s.clock.Now()
		}
		s.entries[row.ID] = row
		added++
	}
	return added, nil
}

func (s *fakeStore) LoadImportReceipt(_ context.Context) (ImportReceipt, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.receipt, s.hasReceipt, nil
}

func (s *fakeStore) FinishWaterImport(_ context.Context, settings Settings, reminder ReminderState, receipt ImportReceipt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = settings
	s.reminder = cloneReminder(reminder)
	s.receipt = receipt
	s.hasReceipt = true
	return nil
}

func (s *fakeStore) entryCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *fakeStore) entry(id EntryID) Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entries[id]
}

type fakeNotifier struct {
	mu sync.Mutex

	calls   []ReminderNotification
	result  DeliveryResult
	err     error
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (n *fakeNotifier) SendWaterReminder(ctx context.Context, notification ReminderNotification) (DeliveryResult, error) {
	n.mu.Lock()
	n.calls = append(n.calls, notification)
	started := n.started
	release := n.release
	n.mu.Unlock()
	if started != nil {
		n.once.Do(func() { close(started) })
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return DeliveryResult{}, ctx.Err()
		}
	}
	return n.result, n.err
}

func (n *fakeNotifier) notifications() []ReminderNotification {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]ReminderNotification(nil), n.calls...)
}

type fakeLegacy struct {
	mu sync.Mutex

	snapshot  LegacyWaterSnapshot
	stopHook  func(*LegacyWaterSnapshot)
	readCount int
	stopCount int
}

func (l *fakeLegacy) ReadWater(_ context.Context) (LegacyWaterSnapshot, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readCount++
	return l.snapshot, nil
}

func (l *fakeLegacy) StopWater(_ context.Context, key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopCount++
	if l.snapshot.StorageKey != key {
		return errors.New("wrong source")
	}
	if l.stopHook != nil {
		l.stopHook(&l.snapshot)
	}
	l.snapshot.Enabled = false
	return nil
}

func (l *fakeLegacy) counts() (reads, stops int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readCount, l.stopCount
}

type testEnv struct {
	intake   *Intake
	store    *fakeStore
	clock    *testClock
	notifier *fakeNotifier
	legacy   *fakeLegacy
	location *time.Location
}

func newTestEnv(t testing.TB, now time.Time, location *time.Location) *testEnv {
	t.Helper()
	clock := &testClock{now: now}
	store := newFakeStore(clock)
	notifier := &fakeNotifier{result: DeliveryResult{OK: true, DevicesKnown: true, Devices: 1}}
	intake, err := New(Options{
		Store: store, Notifier: notifier, Clock: clock, Location: location, Locale: "en",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return &testEnv{intake: intake, store: store, clock: clock, notifier: notifier, location: location}
}
