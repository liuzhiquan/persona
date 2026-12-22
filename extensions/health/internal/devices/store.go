package devices

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MemoryStore is the concurrency-safe reference TellStore and WorkoutStore.
// It is intended for tests, differential checks and the first standalone
// wiring; the integration may replace it with durable storage.
type MemoryStore struct {
	mu sync.Mutex

	tells     map[string]Tell
	tellOrder []string
	byClient  map[string]string

	workouts     map[string]WorkoutReceipt
	workoutOrder []string
}

var (
	_ TellStore    = (*MemoryStore)(nil)
	_ WorkoutStore = (*MemoryStore)(nil)
)

// NewMemoryStore returns an empty reference store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		tells:    make(map[string]Tell),
		byClient: make(map[string]string),
		workouts: make(map[string]WorkoutReceipt),
	}
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// CreateTell persists a new received entry or returns the existing entry for
// the same installation and client ID.
func (s *MemoryStore) CreateTell(ctx context.Context, tell Tell) (Tell, bool, error) {
	if err := contextErr(ctx); err != nil {
		return Tell{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := tellIdempotencyKey(tell.InstallationID, tell.ClientID)
	if id, ok := s.byClient[key]; ok {
		return s.tells[id], false, nil
	}
	if _, exists := s.tells[tell.ID]; exists {
		return Tell{}, false, ErrConflict
	}
	tell.State = TellReceived
	s.tells[tell.ID] = tell
	s.tellOrder = append(s.tellOrder, tell.ID)
	s.byClient[key] = tell.ID
	return tell, true, nil
}

// GetTell returns one entry.
func (s *MemoryStore) GetTell(ctx context.Context, id string) (Tell, bool, error) {
	if err := contextErr(ctx); err != nil {
		return Tell{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tell, ok := s.tells[id]
	return tell, ok, nil
}

// ListTells pages entries oldest first.
func (s *MemoryStore) ListTells(ctx context.Context, q TellQuery) (TellPage, error) {
	if err := contextErr(ctx); err != nil {
		return TellPage{}, err
	}
	limit := clampPageSize(q.Limit)
	s.mu.Lock()
	defer s.mu.Unlock()
	start, end, next, hasMore, err := pageBounds(len(s.tellOrder), limit, q.Cursor)
	if err != nil {
		return TellPage{}, err
	}
	items := make([]Tell, 0, end-start)
	for _, id := range s.tellOrder[start:end] {
		items = append(items, s.tells[id])
	}
	return TellPage{Items: items, NextCursor: next, HasMore: hasMore}, nil
}

// TellCounts returns the three lifecycle counts.
func (s *MemoryStore) TellCounts(ctx context.Context) (TellCounts, error) {
	if err := contextErr(ctx); err != nil {
		return TellCounts{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var counts TellCounts
	for _, tell := range s.tells {
		switch tell.State {
		case TellReceived:
			counts.Received++
		case TellDelivered:
			counts.Delivered++
		case TellExecuted:
			counts.Executed++
		}
	}
	return counts, nil
}

// MarkTellDelivered advances received to delivered. Late or repeated delivery
// callbacks never move an executed entry backwards.
func (s *MemoryStore) MarkTellDelivered(ctx context.Context, id, deliveryID string, at time.Time) (Tell, error) {
	if err := contextErr(ctx); err != nil {
		return Tell{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tell, ok := s.tells[id]
	if !ok {
		return Tell{}, ErrNotFound
	}
	switch tell.State {
	case TellExecuted, TellDelivered:
		return tell, nil
	case TellReceived:
		tell.State = TellDelivered
		tell.DeliveredAt = at
		tell.DeliveryID = deliveryID
		tell.LastFailure = ""
		s.tells[id] = tell
		return tell, nil
	default:
		return Tell{}, ErrInvalidTransition
	}
}

// MarkTellExecuted advances delivered to executed and rejects skipping
// delivery. Repeated execution callbacks are idempotent.
func (s *MemoryStore) MarkTellExecuted(ctx context.Context, id, executionID string, at time.Time) (Tell, error) {
	if err := contextErr(ctx); err != nil {
		return Tell{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tell, ok := s.tells[id]
	if !ok {
		return Tell{}, ErrNotFound
	}
	switch tell.State {
	case TellExecuted:
		return tell, nil
	case TellDelivered:
		tell.State = TellExecuted
		tell.ExecutedAt = at
		tell.ExecutionID = executionID
		s.tells[id] = tell
		return tell, nil
	case TellReceived:
		return Tell{}, ErrInvalidTransition
	default:
		return Tell{}, ErrInvalidTransition
	}
}

// RecordTellAttempt records a recoverable delivery failure without changing
// the received state. Later success clears the failure code.
func (s *MemoryStore) RecordTellAttempt(ctx context.Context, id, failure string, at time.Time) (Tell, error) {
	if err := contextErr(ctx); err != nil {
		return Tell{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tell, ok := s.tells[id]
	if !ok {
		return Tell{}, ErrNotFound
	}
	if tell.State == TellReceived {
		tell.Attempts++
		tell.LastFailure = failure
		s.tells[id] = tell
	}
	return tell, nil
}

// GetWorkoutReceipt returns one deterministic receipt.
func (s *MemoryStore) GetWorkoutReceipt(ctx context.Context, key string) (WorkoutReceipt, bool, error) {
	if err := contextErr(ctx); err != nil {
		return WorkoutReceipt{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	receipt, ok := s.workouts[key]
	return receipt, ok, nil
}

// SaveWorkoutReceipt is atomic and idempotent on Key. The first accepted
// receipt wins, matching the original workout-ID deduplication rule.
func (s *MemoryStore) SaveWorkoutReceipt(ctx context.Context, receipt WorkoutReceipt) (WorkoutReceipt, bool, error) {
	if err := contextErr(ctx); err != nil {
		return WorkoutReceipt{}, false, err
	}
	if receipt.Key == "" {
		return WorkoutReceipt{}, false, ErrInvalidQuery
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.workouts[receipt.Key]; ok {
		return existing, false, nil
	}
	s.workouts[receipt.Key] = receipt
	s.workoutOrder = append(s.workoutOrder, receipt.Key)
	return receipt, true, nil
}

// ListWorkoutReceipts pages newest first.
func (s *MemoryStore) ListWorkoutReceipts(ctx context.Context, q WorkoutReceiptQuery) (WorkoutReceiptPage, error) {
	if err := contextErr(ctx); err != nil {
		return WorkoutReceiptPage{}, err
	}
	limit := clampPageSize(q.Limit)
	s.mu.Lock()
	defer s.mu.Unlock()
	total := len(s.workoutOrder)
	start, end, next, hasMore, err := pageBounds(total, limit, q.Cursor)
	if err != nil {
		return WorkoutReceiptPage{}, err
	}
	items := make([]WorkoutReceipt, 0, end-start)
	// Newest first: map forward offsets onto the reversed order.
	for i := start; i < end; i++ {
		key := s.workoutOrder[total-1-i]
		items = append(items, s.workouts[key])
	}
	return WorkoutReceiptPage{Items: items, NextCursor: next, HasMore: hasMore, Total: total}, nil
}

func pageBounds(total, limit int, cursor string) (start, end int, next string, hasMore bool, err error) {
	start = 0
	if cursor != "" {
		start, err = decodeCursor(cursor)
		if err != nil || start < 0 || start > total {
			return 0, 0, "", false, ErrInvalidQuery
		}
	}
	end = start + limit
	if end > total {
		end = total
	}
	hasMore = end < total
	if hasMore {
		next = encodeCursor(end)
	}
	return start, end, next, hasMore, nil
}

func encodeCursor(offset int) string {
	raw := strconv.Itoa(offset)
	return "v1:" + base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (int, error) {
	body, ok := strings.CutPrefix(cursor, "v1:")
	if !ok {
		return 0, errors.New("unknown cursor")
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return 0, err
	}
	offset, err := strconv.Atoi(string(raw))
	if err != nil || offset < 0 {
		return 0, errors.New("invalid cursor")
	}
	return offset, nil
}

func newID(prefix string) string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return prefix + "_" + hex.EncodeToString(raw[:])
	}
	// crypto/rand is available on every supported platform; keep a unique
	// fallback rather than returning an empty identifier if it is not.
	return prefix + "_" + strconv.FormatInt(time.Now().UnixNano(), 36)
}
