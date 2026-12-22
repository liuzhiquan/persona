package strength

import (
	"context"
	"errors"
	"time"
)

// Store is the atomic persistence boundary. The private database adapter
// arrives with the storage integration; until then a nil Store renders an
// unavailable, read-only feature and rejects every mutation.
//
// Implementations must preserve soft-deleted exercises and their catalog keys,
// sets (including tombstones), workouts, plans, drafts, card references,
// revisions and receipts. In particular SettleDraft is one transaction: it
// checks the draft revision, status, card identity/version and conversation,
// inserts the workout and sets (or the plan), marks the draft terminal and
// writes the receipt together. It never writes an assistant conversation or
// session table.
type Store interface {
	// Exercises. ListExercises includes tombstones when includeDeleted is true.
	ListExercises(ctx context.Context, includeDeleted bool) ([]Exercise, error)
	Exercise(ctx context.Context, id ExerciseID) (*Exercise, error)
	// CreateExercise rejects a duplicate active normalized name with
	// ErrExerciseNameExists.
	CreateExercise(ctx context.Context, input ExerciseInput, at time.Time) (Exercise, error)
	// UpdateExercise changes user-editable fields but never CatalogKey. It
	// returns ErrExerciseNameExists when the normalized active name belongs to
	// a different non-deleted exercise.
	UpdateExercise(ctx context.Context, id ExerciseID, input ExerciseInput, at time.Time) (Exercise, error)
	// DeleteExercise is a soft delete. It preserves the row, aliases and link.
	DeleteExercise(ctx context.Context, id ExerciseID, at time.Time) (Exercise, error)
	// LinkExerciseCatalog changes only the catalog reference on an active
	// exercise when its current key equals expected. It returns false on a
	// compare-and-set mismatch. An empty key means unlinked.
	LinkExerciseCatalog(ctx context.Context, id ExerciseID, expected, next CatalogKey, at time.Time) (bool, error)

	// Training records.
	ListSets(ctx context.Context, filter SetFilter) ([]Set, error)
	// WorkoutsBetween returns workouts with from <= start < until, newest first.
	// limit <= 0 means no store-side limit.
	WorkoutsBetween(ctx context.Context, from, until time.Time, limit int) ([]Workout, error)
	Workout(ctx context.Context, id WorkoutID) (*Workout, error)
	ListPlans(ctx context.Context) ([]Plan, error)
	// Summary counts active sets and distinct workouts since the supplied
	// instant. It returns no labels or record details.
	Summary(ctx context.Context, since time.Time) (Summary, error)

	// Drafts and receipts.
	Draft(ctx context.Context, id DraftID) (*Draft, error)
	DraftByCard(ctx context.Context, cardID CardID) (*Draft, error)
	OpenDrafts(ctx context.Context) ([]Draft, error)
	CreateDraft(ctx context.Context, draft Draft) (Draft, error)
	// SaveDraft replaces the body only when the draft is open and its revision
	// equals expected. A successful save increments Revision. A mismatch or a
	// terminal draft returns *DraftConflictError carrying the latest row.
	SaveDraft(ctx context.Context, id DraftID, expected int64, body DraftBody, at time.Time) (Draft, error)
	// RemoveDraftSet removes one row from an open workout draft by index under
	// the same revision compare-and-set. Unlike SaveDraft it deliberately does
	// not require the remaining legacy rows to reference active exercises, so a
	// draft containing several rows of a just-deleted exercise can be cleaned up
	// one row at a time. New rows are still validated by SaveDraft, and final
	// settlement validates the entire body.
	RemoveDraftSet(ctx context.Context, id DraftID, expected int64, index int, at time.Time) (Draft, error)
	// SettleDraft performs the atomic terminal transition described above.
	// Version and status refusals are returned as SettlementResult outcomes,
	// not as transport errors. The result always re-reads the receipt and draft
	// when a settlement already exists.
	SettleDraft(ctx context.Context, command SettlementCommand) (SettlementResult, error)
	// Receipt returns a previously committed command receipt.
	Receipt(ctx context.Context, command CommandID) (*Receipt, error)
}

// Errors safe to inspect with errors.Is. Detailed store/driver errors stay
// internal to the adapter and are not shown in the UI.
var (
	ErrUnavailable        = errors.New("health strength: storage unavailable")
	ErrInvalidExercise    = errors.New("health strength: invalid exercise")
	ErrExerciseNameExists = errors.New("health strength: exercise name already exists")
	ErrInvalidSet         = errors.New("health strength: invalid set")
	ErrInvalidPlan        = errors.New("health strength: invalid plan")
	ErrInvalidDraft       = errors.New("health strength: invalid draft")
	ErrDraftNotFound      = errors.New("health strength: draft not found")
	ErrDraftStale         = errors.New("health strength: draft revision changed")
	ErrDraftSettled       = errors.New("health strength: draft already settled")
	ErrNotFound           = errors.New("health strength: not found")
	ErrInvalidCommand     = errors.New("health strength: invalid command")
	ErrPermission         = errors.New("health strength: write access required")
	ErrInvalidState       = errors.New("health strength: invalid page state")
	ErrMediaUnavailable   = errors.New("health strength: catalog media unavailable")
	ErrMediaDenied        = errors.New("health strength: catalog media not authorized")
)

// DraftConflictError reports the current row after an optimistic concurrency
// refusal. Current lets the page re-read and render the authoritative version
// instead of overwriting it.
type DraftConflictError struct {
	Current Draft
	Settled bool
}

func (e *DraftConflictError) Error() string {
	if e == nil {
		return ErrDraftStale.Error()
	}
	if e.Settled {
		return ErrDraftSettled.Error()
	}
	return ErrDraftStale.Error()
}

// Unwrap maps the conflict to the stable sentinel.
func (e *DraftConflictError) Unwrap() error {
	if e != nil && e.Settled {
		return ErrDraftSettled
	}
	return ErrDraftStale
}
