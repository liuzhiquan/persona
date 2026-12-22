package strength

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// memoryStore is a test reference implementation of the Store contract. Every
// mutation is serialized under one mutex and settlement stages its writes
// before committing them together, so the concurrency tests exercise the same
// compare-and-set and receipt ordering a database adapter must provide.
type memoryStore struct {
	mu sync.Mutex

	exercises map[ExerciseID]Exercise
	sets      []Set
	workouts  map[WorkoutID]Workout
	plans     map[PlanID]Plan
	drafts    map[DraftID]Draft
	receipts  map[CommandID]Receipt
	seq       int64

	failSettle error
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		exercises: make(map[ExerciseID]Exercise),
		workouts:  make(map[WorkoutID]Workout),
		plans:     make(map[PlanID]Plan),
		drafts:    make(map[DraftID]Draft),
		receipts:  make(map[CommandID]Receipt),
	}
}

func (m *memoryStore) seedExercise(exercise Exercise) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if exercise.CreatedAt.IsZero() {
		exercise.CreatedAt = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	}
	exercise.UpdatedAt = exercise.CreatedAt
	m.exercises[exercise.ID] = cloneExercise(exercise)
}

func (m *memoryStore) seedDraft(draft Draft) Draft {
	m.mu.Lock()
	defer m.mu.Unlock()
	if draft.Revision == 0 {
		draft.Revision = 1
	}
	if draft.Status == "" {
		draft.Status = DraftOpen
	}
	if draft.CreatedAt.IsZero() {
		draft.CreatedAt = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	}
	draft.UpdatedAt = draft.CreatedAt
	m.drafts[draft.ID] = cloneDraft(draft)
	return cloneDraft(draft)
}

func (m *memoryStore) ListExercises(_ context.Context, includeDeleted bool) ([]Exercise, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Exercise, 0, len(m.exercises))
	for _, exercise := range m.exercises {
		if !includeDeleted && exercise.DeletedAt != nil {
			continue
		}
		out = append(out, cloneExercise(exercise))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *memoryStore) Exercise(_ context.Context, id ExerciseID) (*Exercise, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	exercise, ok := m.exercises[id]
	if !ok {
		return nil, nil
	}
	cloned := cloneExercise(exercise)
	return &cloned, nil
}

func (m *memoryStore) CreateExercise(_ context.Context, input ExerciseInput, at time.Time) (Exercise, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.exercises {
		if existing.DeletedAt == nil && strings.EqualFold(existing.Name, input.Name) {
			return Exercise{}, ErrExerciseNameExists
		}
	}
	exercise := Exercise{
		ID: ExerciseID(newOpaqueID("ex")), Name: input.Name, Aliases: input.Aliases,
		PrimaryMuscles: input.PrimaryMuscles, SecondaryMuscles: input.SecondaryMuscles,
		Equipment: input.Equipment, WeightRule: input.WeightRule, Setting: input.Setting,
		CreatedAt: at, UpdatedAt: at,
	}
	m.exercises[exercise.ID] = cloneExercise(exercise)
	return cloneExercise(exercise), nil
}

func (m *memoryStore) UpdateExercise(_ context.Context, id ExerciseID, input ExerciseInput, at time.Time) (Exercise, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	exercise, ok := m.exercises[id]
	if !ok || exercise.DeletedAt != nil {
		return Exercise{}, ErrNotFound
	}
	for otherID, other := range m.exercises {
		if otherID != id && other.DeletedAt == nil && strings.EqualFold(strings.TrimSpace(other.Name), strings.TrimSpace(input.Name)) {
			return Exercise{}, ErrExerciseNameExists
		}
	}
	key := exercise.CatalogKey
	created := exercise.CreatedAt
	exercise = Exercise{
		ID: id, Name: input.Name, Aliases: input.Aliases,
		PrimaryMuscles: input.PrimaryMuscles, SecondaryMuscles: input.SecondaryMuscles,
		Equipment: input.Equipment, WeightRule: input.WeightRule, Setting: input.Setting,
		CatalogKey: key, CreatedAt: created, UpdatedAt: at,
	}
	m.exercises[id] = cloneExercise(exercise)
	return cloneExercise(exercise), nil
}

func (m *memoryStore) DeleteExercise(_ context.Context, id ExerciseID, at time.Time) (Exercise, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	exercise, ok := m.exercises[id]
	if !ok {
		return Exercise{}, ErrNotFound
	}
	if exercise.DeletedAt == nil {
		deleted := at
		exercise.DeletedAt = &deleted
		exercise.UpdatedAt = at
		m.exercises[id] = cloneExercise(exercise)
	}
	return cloneExercise(exercise), nil
}

func (m *memoryStore) LinkExerciseCatalog(_ context.Context, id ExerciseID, expected, next CatalogKey, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	exercise, ok := m.exercises[id]
	if !ok || exercise.DeletedAt != nil {
		return false, ErrNotFound
	}
	if exercise.CatalogKey != expected {
		return false, nil
	}
	exercise.CatalogKey = next
	exercise.UpdatedAt = at
	m.exercises[id] = cloneExercise(exercise)
	return true, nil
}

func (m *memoryStore) ListSets(_ context.Context, filter SetFilter) ([]Set, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Set, 0, len(m.sets))
	for _, set := range m.sets {
		if filter.ActiveOnly && set.DeletedAt != nil {
			continue
		}
		if filter.ExerciseID != "" && set.ExerciseID != filter.ExerciseID {
			continue
		}
		if filter.WorkoutID != "" && set.WorkoutID != filter.WorkoutID {
			continue
		}
		if filter.DraftID != "" && set.DraftID != filter.DraftID {
			continue
		}
		if !filter.From.IsZero() && set.At.Before(filter.From) {
			continue
		}
		if !filter.Until.IsZero() && !set.At.Before(filter.Until) {
			continue
		}
		cloned := set
		out = append(out, cloned)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At.Equal(out[j].At) {
			return out[i].Seq < out[j].Seq
		}
		return out[i].At.Before(out[j].At)
	})
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[len(out)-filter.Limit:]
	}
	return out, nil
}

func (m *memoryStore) WorkoutsBetween(_ context.Context, from, until time.Time, limit int) ([]Workout, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Workout{}
	for _, workout := range m.workouts {
		if !workout.Start.Before(from) && workout.Start.Before(until) {
			out = append(out, workout)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.After(out[j].Start) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memoryStore) Workout(_ context.Context, id WorkoutID) (*Workout, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	workout, ok := m.workouts[id]
	if !ok {
		return nil, nil
	}
	return &workout, nil
}

func (m *memoryStore) ListPlans(_ context.Context) ([]Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Plan, 0, len(m.plans))
	for _, plan := range m.plans {
		cloned := plan
		cloned.Entries = append([]PlanEntry(nil), plan.Entries...)
		out = append(out, cloned)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.After(out[j].Day) })
	return out, nil
}

func (m *memoryStore) Summary(_ context.Context, since time.Time) (Summary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	workouts := map[WorkoutID]bool{}
	summary := Summary{}
	for _, set := range m.sets {
		if set.DeletedAt != nil || set.At.Before(since) {
			continue
		}
		summary.Sets++
		if set.WorkoutID != "" {
			workouts[set.WorkoutID] = true
		}
	}
	summary.Workouts = len(workouts)
	return summary, nil
}

func (m *memoryStore) Draft(_ context.Context, id DraftID) (*Draft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	draft, ok := m.drafts[id]
	if !ok {
		return nil, nil
	}
	cloned := cloneDraft(draft)
	return &cloned, nil
}

func (m *memoryStore) DraftByCard(_ context.Context, cardID CardID) (*Draft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, draft := range m.drafts {
		if draft.Card.ID == cardID {
			cloned := cloneDraft(draft)
			return &cloned, nil
		}
	}
	return nil, nil
}

func (m *memoryStore) OpenDrafts(_ context.Context) ([]Draft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Draft{}
	for _, draft := range m.drafts {
		if draft.Status == DraftOpen {
			out = append(out, cloneDraft(draft))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (m *memoryStore) CreateDraft(_ context.Context, draft Draft) (Draft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if draft.ID == "" {
		draft.ID = DraftID(newOpaqueID("draft"))
	}
	if draft.Revision == 0 {
		draft.Revision = 1
	}
	if draft.Status == "" {
		draft.Status = DraftOpen
	}
	m.drafts[draft.ID] = cloneDraft(draft)
	return cloneDraft(draft), nil
}

func (m *memoryStore) SaveDraft(_ context.Context, id DraftID, expected int64, body DraftBody, at time.Time) (Draft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	draft, ok := m.drafts[id]
	if !ok {
		return Draft{}, ErrDraftNotFound
	}
	if draft.Status != DraftOpen {
		return cloneDraft(draft), &DraftConflictError{Current: cloneDraft(draft), Settled: true}
	}
	if draft.Revision != expected {
		return cloneDraft(draft), &DraftConflictError{Current: cloneDraft(draft)}
	}
	draft.Body = cloneDraft(Draft{Body: body}).Body
	draft.Revision++
	draft.UpdatedAt = at
	m.drafts[id] = cloneDraft(draft)
	return cloneDraft(draft), nil
}

func (m *memoryStore) RemoveDraftSet(_ context.Context, id DraftID, expected int64, index int, at time.Time) (Draft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	draft, ok := m.drafts[id]
	if !ok {
		return Draft{}, ErrDraftNotFound
	}
	if draft.Status != DraftOpen {
		return cloneDraft(draft), &DraftConflictError{Current: cloneDraft(draft), Settled: true}
	}
	if draft.Revision != expected {
		return cloneDraft(draft), &DraftConflictError{Current: cloneDraft(draft)}
	}
	if draft.Kind != DraftWorkout || index < 0 || index >= len(draft.Body.Sets) {
		return Draft{}, ErrInvalidDraft
	}
	sets := append([]DraftSet(nil), draft.Body.Sets...)
	draft.Body.Sets = append(sets[:index], sets[index+1:]...)
	draft.Revision++
	draft.UpdatedAt = at
	m.drafts[id] = cloneDraft(draft)
	return cloneDraft(draft), nil
}

func (m *memoryStore) SettleDraft(_ context.Context, command SettlementCommand) (SettlementResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if receipt, ok := m.receipts[command.CommandID]; ok {
		if receipt.DraftID == command.DraftID && receipt.Action == command.Action && receipt.CardVersion == command.ExpectedCardVersion {
			draft := m.drafts[receipt.DraftID]
			return SettlementResult{
				Outcome: SettlementReplayed, Receipt: cloneReceipt(&receipt),
				Draft: draftPtr(draft), Sets: m.setsForDraftLocked(receipt.DraftID),
			}, nil
		}
		draft := m.drafts[receipt.DraftID]
		return SettlementResult{
			Outcome: SettlementCommandConflict, Receipt: cloneReceipt(&receipt), Draft: draftPtr(draft),
		}, nil
	}

	draft, ok := m.drafts[command.DraftID]
	if !ok {
		return SettlementResult{Outcome: SettlementNotFound}, nil
	}
	if command.ConversationID != "" && draft.Card.ConversationID != command.ConversationID {
		return SettlementResult{Outcome: SettlementNotFound}, nil
	}
	if draft.Status.Settled() {
		receipt := m.receipts[draft.SettlementCommand]
		return SettlementResult{
			Outcome: SettlementAlreadySettled, Receipt: cloneReceipt(&receipt), Draft: draftPtr(draft),
		}, nil
	}
	if draft.Revision != command.ExpectedRevision || draft.Card.Version != command.ExpectedCardVersion || draft.Card.ID != command.CardID {
		return SettlementResult{Outcome: SettlementVersionMismatch, Draft: draftPtr(draft)}, nil
	}

	now := command.At
	if now.IsZero() {
		now = time.Now().UTC()
	}
	receipt := Receipt{
		CommandID: command.CommandID, DraftID: draft.ID, Action: command.Action,
		CardID: draft.Card.ID, CardVersion: draft.Card.Version, DraftRevision: draft.Revision, At: now,
	}
	createdSets := []Set{}
	workouts := map[WorkoutID]Workout{}
	plans := map[PlanID]Plan{}

	if command.Action == SettleSave {
		exercises := make(map[ExerciseID]Exercise, len(m.exercises))
		for id, exercise := range m.exercises {
			exercises[id] = exercise
		}
		if err := validateSettlementBody(draft.Kind, draft.Body, exercises, now); err != nil {
			return SettlementResult{}, err
		}
		switch draft.Kind {
		case DraftWorkout:
			workoutID := draft.WorkoutID
			if workoutID == "" {
				workoutID = WorkoutID("workout-" + string(draft.ID))
			}
			start := now
			for _, row := range draft.Body.Sets {
				at := now
				if row.At != nil {
					at = *row.At
				}
				if at.Before(start) {
					start = at
				}
				m.seq++
				set := Set{
					ID:         SetID(fmt.Sprintf("set-%s-%d", draft.ID, len(createdSets))),
					ExerciseID: row.ExerciseID, WeightKg: row.WeightKg, Reps: row.Reps,
					Warmup: row.Warmup, At: at, WorkoutID: workoutID, DraftID: draft.ID,
					Seq: m.seq, CreatedAt: now,
				}
				createdSets = append(createdSets, set)
				receipt.SetIDs = append(receipt.SetIDs, set.ID)
			}
			workouts[workoutID] = Workout{ID: workoutID, Start: start, End: now, Note: draft.Body.Note, CreatedAt: now}
			receipt.WorkoutID = workoutID
		case DraftPlan:
			planID := PlanID("plan-" + string(draft.ID))
			day := now
			if draft.PlanDay != nil {
				day = *draft.PlanDay
			}
			plan := Plan{ID: planID, Day: day, Entries: append([]PlanEntry(nil), draft.Body.PlanEntries...), Revision: 1, UpdatedAt: now}
			plans[planID] = plan
			receipt.PlanID = planID
		}
		draft.Status = DraftSaved
	} else {
		draft.Status = DraftDiscarded
	}

	if m.failSettle != nil {
		return SettlementResult{}, m.failSettle
	}

	for id, workout := range workouts {
		m.workouts[id] = workout
	}
	for id, plan := range plans {
		m.plans[id] = plan
	}
	m.sets = append(m.sets, createdSets...)
	draft.Revision++
	draft.UpdatedAt = now
	draft.SettledAt = &now
	draft.SettlementCommand = command.CommandID
	m.drafts[draft.ID] = cloneDraft(draft)
	m.receipts[command.CommandID] = receipt

	return SettlementResult{
		Outcome: SettlementApplied, Receipt: cloneReceipt(&receipt),
		Draft: draftPtr(draft), Sets: append([]Set(nil), createdSets...),
	}, nil
}

func (m *memoryStore) Receipt(_ context.Context, commandID CommandID) (*Receipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	receipt, ok := m.receipts[commandID]
	if !ok {
		return nil, nil
	}
	return cloneReceipt(&receipt), nil
}

func (m *memoryStore) setFailSettle(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failSettle = err
}

func (m *memoryStore) setCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sets)
}

func (m *memoryStore) draftCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.drafts)
}

func (m *memoryStore) setsForDraftLocked(id DraftID) []Set {
	out := []Set{}
	for _, set := range m.sets {
		if set.DraftID == id {
			out = append(out, set)
		}
	}
	return out
}

func draftPtr(draft Draft) *Draft {
	cloned := cloneDraft(draft)
	return &cloned
}

// testClock is a fixed, concurrency-safe healthapi.Clock.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock(at time.Time) *testClock { return &testClock{now: at} }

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

// fakeCatalog is a bounded in-memory catalog. An empty entries map with
// unavailable=true models an offline public pack.
type fakeCatalog struct {
	mu          sync.Mutex
	entries     map[CatalogKey]CatalogEntry
	unavailable bool
	lookups     int
}

func (c *fakeCatalog) LookupCatalog(_ context.Context, key CatalogKey) (CatalogEntry, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lookups++
	if c.unavailable {
		return CatalogEntry{}, false, ErrUnavailable
	}
	entry, ok := c.entries[key]
	return entry, ok, nil
}

func (c *fakeCatalog) SearchCatalog(_ context.Context, _ string, limit int) ([]CatalogEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unavailable {
		return nil, ErrUnavailable
	}
	out := make([]CatalogEntry, 0, len(c.entries))
	for _, entry := range c.entries {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// recordingProjector records calls and can fail every projection without
// affecting the store. It has no conversation-creation method by design.
type recordingProjector struct {
	mu    sync.Mutex
	calls []CardProjection
	err   error
}

func (p *recordingProjector) ProjectCard(_ context.Context, projection CardProjection) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if projection.View != nil {
		if err := wire.CheckView(projection.View); err != nil {
			return err
		}
	}
	p.calls = append(p.calls, projection)
	return p.err
}

func (p *recordingProjector) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}
