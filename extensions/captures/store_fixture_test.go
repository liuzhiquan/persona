package main

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

type scopeKey struct {
	owner        string
	installation string
}

// fixtureStore implements the atomic RecordStore contract in process memory. It is test-only: production must not
// acknowledge a write until the manager's durable record store has committed it.
type fixtureStore struct {
	mu         sync.Mutex
	records    map[scopeKey]map[CaptureID]Capture
	operations map[scopeKey]map[OperationID]CaptureID

	insertErr         error
	afterCommitInsert error
	listErr           error
}

func newFixtureStore() *fixtureStore {
	return &fixtureStore{
		records:    make(map[scopeKey]map[CaptureID]Capture),
		operations: make(map[scopeKey]map[OperationID]CaptureID),
	}
}

func keyOf(scope Scope) scopeKey {
	return scopeKey{owner: scope.Owner, installation: scope.Installation}
}

func cloneCapture(capture Capture) Capture {
	out := capture
	out.Classification.Categories = append([]Category(nil), capture.Classification.Categories...)
	if capture.FiledTo != nil {
		filed := *capture.FiledTo
		out.FiledTo = &filed
	}
	return out
}

func (f *fixtureStore) Insert(_ context.Context, scope Scope, capture Capture) (Capture, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.insertErr != nil {
		return Capture{}, false, f.insertErr
	}
	key := keyOf(scope)
	if ids := f.operations[key]; ids != nil {
		if id, exists := ids[capture.ClientOperationID]; exists {
			return cloneCapture(f.records[key][id]), false, nil
		}
	}
	if f.records[key] == nil {
		f.records[key] = make(map[CaptureID]Capture)
		f.operations[key] = make(map[OperationID]CaptureID)
	}
	f.records[key][capture.ID] = cloneCapture(capture)
	f.operations[key][capture.ClientOperationID] = capture.ID
	if f.afterCommitInsert != nil {
		err := f.afterCommitInsert
		f.afterCommitInsert = nil
		return Capture{}, false, err
	}
	return cloneCapture(capture), true, nil
}

func (f *fixtureStore) List(_ context.Context, scope Scope, filter Filter) ([]Capture, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	var rows []Capture
	for _, capture := range f.records[keyOf(scope)] {
		if len(filter.Statuses) > 0 && !containsStatus(filter.Statuses, capture.Status) {
			continue
		}
		if !filter.UpdatedSince.IsZero() && capture.UpdatedAt.Before(filter.UpdatedSince) {
			continue
		}
		rows = append(rows, cloneCapture(capture))
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].ID > rows[j].ID
		}
		return rows[i].CreatedAt.After(rows[j].CreatedAt)
	})
	if filter.Limit > 0 && len(rows) > filter.Limit {
		rows = rows[:filter.Limit]
	}
	return rows, nil
}

func containsStatus(statuses []Status, status Status) bool {
	for _, candidate := range statuses {
		if candidate == status {
			return true
		}
	}
	return false
}

func (f *fixtureStore) Pending(_ context.Context, scope Scope, limit int) ([]Capture, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []Capture
	for _, capture := range f.records[keyOf(scope)] {
		if capture.Status == StatusNew && capture.Attempts < maxSortAttempts {
			rows = append(rows, cloneCapture(capture))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].CreatedAt.Before(rows[j].CreatedAt)
	})
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}

func (f *fixtureStore) SaveClassification(_ context.Context, scope Scope, id CaptureID, result Classification, at time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, exists := f.records[keyOf(scope)][id]
	if !exists {
		return false, ErrCaptureNotFound
	}
	if row.Status != StatusNew && row.Status != StatusSorted {
		return false, nil
	}
	row.Classification = cloneClassification(result)
	row.Status = StatusSorted
	row.UpdatedAt = at
	f.records[keyOf(scope)][id] = row
	return true, nil
}

func cloneClassification(result Classification) Classification {
	result.Categories = append([]Category(nil), result.Categories...)
	return result
}

func (f *fixtureStore) FailClassification(_ context.Context, scope Scope, id CaptureID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, exists := f.records[keyOf(scope)][id]
	if !exists {
		return ErrCaptureNotFound
	}
	row.Attempts++
	if row.Attempts >= maxSortAttempts {
		row.Status = StatusFailed
	}
	row.UpdatedAt = at
	f.records[keyOf(scope)][id] = row
	return nil
}

func (f *fixtureStore) count(scope Scope) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.records[keyOf(scope)])
}

func (f *fixtureStore) get(scope Scope, id CaptureID) (Capture, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.records[keyOf(scope)][id]
	return cloneCapture(row), ok
}

func (f *fixtureStore) put(scope Scope, capture Capture) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := keyOf(scope)
	if f.records[key] == nil {
		f.records[key] = make(map[CaptureID]Capture)
		f.operations[key] = make(map[OperationID]CaptureID)
	}
	f.records[key][capture.ID] = cloneCapture(capture)
	if capture.ClientOperationID != "" {
		f.operations[key][capture.ClientOperationID] = capture.ID
	}
}

var errFixtureUnavailable = errors.New("fixture store unavailable")
