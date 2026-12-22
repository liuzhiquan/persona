package strength

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// Options are the integration-owned seams. Store is required for real data;
// the other ports are optional and degrade safely: no catalog enrichment, no
// diagrams and no post-commit card projection.
type Options struct {
	Store    Store
	Catalog  Catalog
	Media    Media
	Cards    CardProjector
	Clock    healthapi.Clock
	Location *time.Location
	Locale   string
}

// Strength implements the Health strength area. It is safe for concurrent use
// once constructed; optimistic draft transitions and receipt idempotency are
// enforced by Store transactions rather than process-local locks.
type Strength struct {
	store    Store
	catalog  Catalog
	media    Media
	cards    CardProjector
	clock    healthapi.Clock
	location *time.Location
	locale   string
}

var (
	_ healthapi.StatusProvider = (*Strength)(nil)
	_ healthapi.WritePage      = (*Strength)(nil)
)

// New constructs the strength slice without starting goroutines or touching
// host storage.
func New(options Options) (*Strength, error) {
	clock := options.Clock
	if clock == nil {
		clock = healthapi.SystemClock{}
	}
	location := options.Location
	if location == nil {
		location = time.Local
	}
	locale := normalizeLang(options.Locale)
	if locale == "" {
		locale = "zh-Hans"
	}
	return &Strength{
		store: options.Store, catalog: options.Catalog, media: options.Media, cards: options.Cards,
		clock: clock, location: location, locale: locale,
	}, nil
}

// NewFeature constructs the registrable Health feature.
func NewFeature(options Options) (healthapi.Feature, error) {
	strength, err := New(options)
	if err != nil {
		return healthapi.Feature{}, err
	}
	return strength.Feature(), nil
}

// Feature returns the strength area registration.
func (s *Strength) Feature() healthapi.Feature {
	return healthapi.Feature{Area: healthapi.AreaStrength, Page: s, Status: s}
}

// HealthStatus returns only seven-day counts. It never includes exercise
// names, notes, card/conversation identifiers, machine identifiers or paths.
func (s *Strength) HealthStatus(ctx context.Context, req healthapi.StatusRequest) (healthapi.Status, error) {
	if s.store == nil {
		return healthapi.Status{}, ErrUnavailable
	}
	now := req.Now
	if now.IsZero() {
		now = s.clock.Now()
	}
	summary, err := s.store.Summary(ctx, now.AddDate(0, 0, -7))
	if err != nil {
		return healthapi.Status{}, err
	}
	lang := normalizeLang(req.Locale)
	if lang == "" {
		lang = s.locale
	}
	return healthapi.Status{
		Ready:  true,
		Value:  countText(lang, "status.set_one", "status.set_many", summary.Sets),
		Detail: countText(lang, "status.workout_one", "status.workout_many", summary.Workouts),
	}, nil
}

// Exercises returns active exercises unless includeDeleted is true. Deleted
// rows remain available for historical report names and link preservation.
func (s *Strength) Exercises(ctx context.Context, includeDeleted bool) ([]Exercise, error) {
	if s.store == nil {
		return nil, ErrUnavailable
	}
	return s.store.ListExercises(ctx, includeDeleted)
}

// CreateExercise validates and creates a user exercise.
func (s *Strength) CreateExercise(ctx context.Context, input ExerciseInput) (Exercise, error) {
	if s.store == nil {
		return Exercise{}, ErrUnavailable
	}
	normalized, err := normalizeExerciseInput(input)
	if err != nil {
		return Exercise{}, err
	}
	return s.store.CreateExercise(ctx, normalized, s.clock.Now())
}

// UpdateExercise edits user fields. The store must preserve CatalogKey.
func (s *Strength) UpdateExercise(ctx context.Context, id ExerciseID, input ExerciseInput) (Exercise, error) {
	if s.store == nil {
		return Exercise{}, ErrUnavailable
	}
	if !validRecordID(string(id), 128) {
		return Exercise{}, ErrInvalidExercise
	}
	normalized, err := normalizeExerciseInput(input)
	if err != nil {
		return Exercise{}, err
	}
	exercises, err := s.store.ListExercises(ctx, false)
	if err != nil {
		return Exercise{}, err
	}
	for _, other := range exercises {
		if other.ID != id && strings.EqualFold(strings.TrimSpace(other.Name), normalized.Name) {
			return Exercise{}, ErrExerciseNameExists
		}
	}
	return s.store.UpdateExercise(ctx, id, normalized, s.clock.Now())
}

// DeleteExercise soft-deletes an exercise. Its catalog link and history stay
// stored, and historical sets remain readable.
func (s *Strength) DeleteExercise(ctx context.Context, id ExerciseID) (Exercise, error) {
	if s.store == nil {
		return Exercise{}, ErrUnavailable
	}
	if !validRecordID(string(id), 128) {
		return Exercise{}, ErrInvalidExercise
	}
	return s.store.DeleteExercise(ctx, id, s.clock.Now())
}

// LinkCatalog changes only the catalog reference. expected is the key the
// editor last saw; false means a concurrent link change won and the caller
// should re-read before retrying.
func (s *Strength) LinkCatalog(ctx context.Context, id ExerciseID, expected, next CatalogKey) (bool, error) {
	if s.store == nil {
		return false, ErrUnavailable
	}
	if !validRecordID(string(id), 128) || !validCatalogKey(expected) || !validCatalogKey(next) {
		return false, ErrInvalidExercise
	}
	return s.store.LinkExerciseCatalog(ctx, id, expected, next, s.clock.Now())
}

// CatalogEntry returns enrichment for a key. A missing catalog is not an error
// that affects the user's exercise or its stored link.
func (s *Strength) CatalogEntry(ctx context.Context, key CatalogKey) (CatalogEntry, bool) {
	if s.catalog == nil || !validCatalogKey(key) || key == "" {
		return CatalogEntry{}, false
	}
	entry, ok, err := s.catalog.LookupCatalog(ctx, key)
	if err != nil || !ok {
		return CatalogEntry{}, false
	}
	return entry, true
}

// CreateDraft starts an empty open draft. Plan drafts require a plan day; when
// omitted the current local day is used.
func (s *Strength) CreateDraft(ctx context.Context, kind DraftKind, planDay *time.Time) (Draft, error) {
	if s.store == nil {
		return Draft{}, ErrUnavailable
	}
	if !kind.Valid() {
		return Draft{}, ErrInvalidDraft
	}
	now := s.clock.Now()
	day := planDay
	if kind == DraftPlan && day == nil {
		local := now.In(s.location)
		y, m, d := local.Date()
		midnight := time.Date(y, m, d, 0, 0, 0, 0, s.location)
		day = &midnight
	}
	draft := Draft{
		ID: DraftID(newOpaqueID("draft")), Kind: kind, Status: DraftOpen, Revision: 1,
		PlanDay: day, CreatedAt: now, UpdatedAt: now,
	}
	return s.store.CreateDraft(ctx, draft)
}

// SaveDraft validates and persists a body when expected matches the current
// revision. A stale or terminal draft is reported with *DraftConflictError.
func (s *Strength) SaveDraft(ctx context.Context, id DraftID, expected int64, body DraftBody) (Draft, error) {
	if s.store == nil {
		return Draft{}, ErrUnavailable
	}
	if !validRecordID(string(id), 128) || expected <= 0 {
		return Draft{}, ErrInvalidDraft
	}
	draft, err := s.store.Draft(ctx, id)
	if err != nil {
		return Draft{}, err
	}
	if draft == nil {
		return Draft{}, ErrDraftNotFound
	}
	exercises, err := s.exerciseMap(ctx)
	if err != nil {
		return Draft{}, err
	}
	if err := validateDraftBody(draft.Kind, body, exercises, s.clock.Now()); err != nil {
		return Draft{}, err
	}
	return s.store.SaveDraft(ctx, id, expected, body, s.clock.Now())
}

// RemoveDraftSet deletes one draft row without requiring the remaining old
// rows to reference active exercises. The store still checks the open status
// and revision atomically.
func (s *Strength) RemoveDraftSet(ctx context.Context, id DraftID, expected int64, index int) (Draft, error) {
	if s.store == nil {
		return Draft{}, ErrUnavailable
	}
	if !validRecordID(string(id), 128) || expected <= 0 || index < 0 {
		return Draft{}, ErrInvalidDraft
	}
	return s.store.RemoveDraftSet(ctx, id, expected, index, s.clock.Now())
}

// Settle commits a draft terminally and then makes a best-effort attempt to
// project the settled card. Projection failure is reported on the result but
// never returned as a failed settlement: the transaction is already durable,
// and a retry with the same command id returns the same receipt without
// inserting sets again. No method here creates a conversation or a new card.
func (s *Strength) Settle(ctx context.Context, command SettlementCommand) (SettlementResult, error) {
	if s.store == nil {
		return SettlementResult{}, ErrUnavailable
	}
	if !validRecordID(string(command.DraftID), 128) || !validCommandID(command.CommandID) ||
		!command.Action.Valid() || command.ExpectedRevision <= 0 || command.ExpectedCardVersion < 0 ||
		(command.ExpectedCardVersion > 0 && !validRecordID(string(command.CardID), 128)) {
		return SettlementResult{}, ErrInvalidCommand
	}
	if command.At.IsZero() {
		command.At = s.clock.Now()
	}
	existingReceipt, err := s.store.Receipt(ctx, command.CommandID)
	if err != nil {
		return SettlementResult{}, err
	}
	draft, err := s.store.Draft(ctx, command.DraftID)
	if err != nil {
		return SettlementResult{}, err
	}
	if draft != nil {
		if command.ConversationID != "" && draft.Card.ConversationID != command.ConversationID {
			// Do not reveal whether a card exists in another conversation.
			return SettlementResult{Outcome: SettlementNotFound}, nil
		}
		if draft.Status == DraftOpen && command.Action == SettleSave && existingReceipt == nil {
			exercises, err := s.exerciseMap(ctx)
			if err != nil {
				return SettlementResult{}, err
			}
			if err := validateSettlementBody(draft.Kind, draft.Body, exercises, s.clock.Now()); err != nil {
				return SettlementResult{}, err
			}
		}
	}
	result, err := s.store.SettleDraft(ctx, command)
	if err != nil {
		return SettlementResult{}, err
	}
	if result.Draft == nil && draft != nil {
		result.Draft = draft
	}
	if result.Receipt == nil && result.Draft != nil && result.Draft.Status.Settled() && result.Draft.SettlementCommand != "" {
		receipt, readErr := s.store.Receipt(ctx, result.Draft.SettlementCommand)
		if readErr != nil {
			return SettlementResult{}, readErr
		}
		result.Receipt = cloneReceipt(receipt)
	}
	if result.Receipt != nil && (result.Outcome == SettlementApplied || result.Outcome == SettlementReplayed) {
		result.ProjectionErr = s.projectSettled(ctx, result, command.Lang)
	}
	return result, nil
}

// Report builds a deterministic localized-data aggregate for one workout or a
// recent 30/90/365-day period. It never calls a model or copies a prompt.
func (s *Strength) Report(ctx context.Context, query ReportQuery) (Report, error) {
	if s.store == nil {
		return Report{}, ErrUnavailable
	}
	exercises, err := s.store.ListExercises(ctx, true)
	if err != nil {
		return Report{}, err
	}
	if query.WorkoutID != "" {
		if !validRecordID(string(query.WorkoutID), 128) {
			return Report{}, ErrNotFound
		}
		workout, err := s.store.Workout(ctx, query.WorkoutID)
		if err != nil {
			return Report{}, err
		}
		if workout == nil {
			return Report{}, ErrNotFound
		}
		sets, err := s.store.ListSets(ctx, SetFilter{WorkoutID: workout.ID})
		if err != nil {
			return Report{}, err
		}
		return BuildReport(workout.ID, workout.Start, workout.End, []Workout{*workout}, sets, exercises), nil
	}
	days := query.Days
	if days != 30 && days != 90 && days != 365 {
		days = 30
	}
	until := s.clock.Now()
	from := until.AddDate(0, 0, -days)
	workouts, err := s.store.WorkoutsBetween(ctx, from, until, 0)
	if err != nil {
		return Report{}, err
	}
	sets, err := s.store.ListSets(ctx, SetFilter{From: from, Until: until})
	if err != nil {
		return Report{}, err
	}
	return BuildReport("", from, until, workouts, sets, exercises), nil
}

// Workout returns one header and its sets for the detail page.
func (s *Strength) Workout(ctx context.Context, id WorkoutID) (*Workout, []Set, error) {
	if s.store == nil {
		return nil, nil, ErrUnavailable
	}
	if !validRecordID(string(id), 128) {
		return nil, nil, ErrNotFound
	}
	workout, err := s.store.Workout(ctx, id)
	if err != nil || workout == nil {
		return workout, nil, err
	}
	sets, err := s.store.ListSets(ctx, SetFilter{WorkoutID: id})
	return workout, sets, err
}

// Plans returns saved plans for the plans page.
func (s *Strength) Plans(ctx context.Context) ([]Plan, error) {
	if s.store == nil {
		return nil, ErrUnavailable
	}
	return s.store.ListPlans(ctx)
}

// OpenDrafts returns editable drafts for the overview.
func (s *Strength) OpenDrafts(ctx context.Context) ([]Draft, error) {
	if s.store == nil {
		return nil, ErrUnavailable
	}
	return s.store.OpenDrafts(ctx)
}

func (s *Strength) exerciseMap(ctx context.Context) (map[ExerciseID]Exercise, error) {
	exercises, err := s.store.ListExercises(ctx, true)
	if err != nil {
		return nil, err
	}
	out := make(map[ExerciseID]Exercise, len(exercises))
	for _, exercise := range exercises {
		out[exercise.ID] = exercise
	}
	return out, nil
}

func (s *Strength) language(lang string) string {
	if normalized := normalizeLang(lang); normalized != "" {
		return normalized
	}
	return s.locale
}

func normalizeLang(value string) string {
	switch strings.TrimSpace(value) {
	case "en":
		return "en"
	case "ja":
		return "ja"
	case "zh-Hans", "zh", "zh-CN":
		return "zh-Hans"
	default:
		return ""
	}
}

// checkedView is the single exit for every page and card view. A programming
// error in keys, field names, destructive confirmations or the wire schema
// fails closed instead of sending a view an app cannot draw.
func checkedView(view *wire.View) (*wire.View, error) {
	if view == nil {
		return nil, errors.New("health strength: nil view")
	}
	view.NoCache = true
	if err := wire.CheckView(view); err != nil {
		return nil, err
	}
	return view, nil
}
