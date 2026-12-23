package devices

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// WorkoutReport contains workout aggregates only: no route coordinates and no
// raw HealthKit sample series beyond the optional summary heart-rate values.
type WorkoutReport struct {
	ID            string    `json:"id"`
	Title         string    `json:"title,omitempty"`
	Activity      string    `json:"activity,omitempty"`
	Source        string    `json:"source,omitempty"`
	Start         time.Time `json:"start"`
	End           time.Time `json:"end"`
	EnabledAt     time.Time `json:"enabled_at,omitempty"`
	Duration      float64   `json:"duration,omitempty"`
	Distance      *float64  `json:"distance,omitempty"`
	Energy        *float64  `json:"energy,omitempty"`
	ElevationGain *float64  `json:"elevation_gain,omitempty"`
	HeartRateAvg  *float64  `json:"heart_rate_avg,omitempty"`
	HeartRateMax  *float64  `json:"heart_rate_max,omitempty"`
	// Timezone is the record's IANA zone or a fixed ±HH:MM offset. When it is
	// empty, the user's zone is used for training-day attribution.
	Timezone string `json:"timezone,omitempty"`
}

func validWorkoutID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-', r == ':':
		default:
			return false
		}
	}
	return true
}

func nonNegative(value *float64, max float64) error {
	if value == nil {
		return nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || *value > max {
		return ErrInvalidQuery
	}
	return nil
}

func (r *WorkoutReport) normalize(now time.Time) error {
	r.ID = strings.ToLower(strings.TrimSpace(r.ID))
	r.Title = strings.TrimSpace(r.Title)
	r.Activity = strings.TrimSpace(r.Activity)
	r.Source = strings.TrimSpace(r.Source)
	if !validWorkoutID(r.ID) || !utf8.ValidString(r.Title) || !utf8.ValidString(r.Activity) || !utf8.ValidString(r.Source) {
		return ErrInvalidQuery
	}
	if len(r.Title) > 200 || len(r.Activity) > 80 || len(r.Source) > 256 {
		return ErrInvalidQuery
	}
	if r.Start.IsZero() && r.Duration > 0 && !r.End.IsZero() {
		r.Start = r.End.Add(-time.Duration(r.Duration * float64(time.Second)))
	}
	if r.End.IsZero() && r.Duration > 0 && !r.Start.IsZero() {
		r.End = r.Start.Add(time.Duration(r.Duration * float64(time.Second)))
	}
	if r.Start.IsZero() || !r.End.After(r.Start) || r.End.Sub(r.Start) > 7*24*time.Hour || r.End.After(now.Add(24*time.Hour)) {
		return ErrInvalidQuery
	}
	if r.Duration == 0 {
		r.Duration = r.End.Sub(r.Start).Seconds()
	}
	if math.IsNaN(r.Duration) || math.IsInf(r.Duration, 0) || r.Duration <= 0 || r.Duration > r.End.Sub(r.Start).Seconds()+1 {
		return ErrInvalidQuery
	}
	if err := nonNegative(r.Distance, math.MaxFloat64); err != nil {
		return err
	}
	if err := nonNegative(r.Energy, math.MaxFloat64); err != nil {
		return err
	}
	if err := nonNegative(r.ElevationGain, 20000); err != nil {
		return err
	}
	for _, value := range []*float64{r.HeartRateAvg, r.HeartRateMax} {
		if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0) || *value <= 0 || *value > 300) {
			return ErrInvalidQuery
		}
	}
	if r.HeartRateAvg != nil && r.HeartRateMax != nil && *r.HeartRateAvg > *r.HeartRateMax {
		return ErrInvalidQuery
	}
	return nil
}

// ParseWorkoutReport decodes a device report. Unknown older fields are ignored
// for rolling compatibility; the typed fields above are the ones this slice
// uses for orchestration.
func ParseWorkoutReport(body []byte) (WorkoutReport, error) {
	var report WorkoutReport
	if err := decodeJSON(body, &report); err != nil {
		return WorkoutReport{}, ErrInvalidQuery
	}
	return report, nil
}

// TrainingDay is the workout's local calendar day. OffsetSeconds is recorded
// with the attribution so a later DST or zone-rule update cannot silently
// redraw the day in the page.
type TrainingDay struct {
	Date          string `json:"date"`
	Timezone      string `json:"timezone"`
	OffsetSeconds int    `json:"offset_seconds"`
	Basis         string `json:"basis"`
}

const (
	DayFromRecord     = "record"
	DayFromUser       = "user"
	DayFromDefaultUTC = "default_utc"
)

// TrainingDayFor attributes an instant to a calendar day using the record's
// zone when supplied, otherwise the user's zone, and UTC only when both are
// absent. "Local" is rejected because it would make the result depend on the
// server machine rather than the person or the record.
func TrainingDayFor(start time.Time, recordZone, userZone string) (TrainingDay, error) {
	if start.IsZero() {
		return TrainingDay{}, ErrInvalidQuery
	}
	recordZone = strings.TrimSpace(recordZone)
	userZone = strings.TrimSpace(userZone)
	zone, basis, err := resolveTrainingZone(recordZone, userZone)
	if err != nil {
		return TrainingDay{}, err
	}
	local := start.In(zone)
	_, offset := local.Zone()
	return TrainingDay{
		Date:          local.Format("2006-01-02"),
		Timezone:      zone.String(),
		OffsetSeconds: offset,
		Basis:         basis,
	}, nil
}

// ResolveTrainingDay is an explicit alias for TrainingDayFor.
func ResolveTrainingDay(start time.Time, recordZone, userZone string) (TrainingDay, error) {
	return TrainingDayFor(start, recordZone, userZone)
}

func resolveTrainingZone(recordZone, userZone string) (*time.Location, string, error) {
	if recordZone != "" {
		location, err := loadTrainingZone(recordZone)
		if err != nil {
			return nil, "", fmt.Errorf("%w: record timezone", ErrInvalidQuery)
		}
		return location, DayFromRecord, nil
	}
	if userZone != "" {
		location, err := loadTrainingZone(userZone)
		if err != nil {
			return nil, "", fmt.Errorf("%w: user timezone", ErrInvalidQuery)
		}
		return location, DayFromUser, nil
	}
	return time.UTC, DayFromDefaultUTC, nil
}

func loadTrainingZone(value string) (*time.Location, error) {
	if strings.EqualFold(value, "local") {
		return nil, errors.New("ambiguous local zone")
	}
	if location, err := time.LoadLocation(value); err == nil {
		return location, nil
	}
	// Phones sometimes send a fixed offset instead of an IANA name.
	trimmed := value
	if strings.HasPrefix(trimmed, "UTC") {
		trimmed = strings.TrimPrefix(trimmed, "UTC")
	}
	if trimmed == "Z" || trimmed == "" {
		return time.UTC, nil
	}
	if len(trimmed) != 6 || (trimmed[0] != '+' && trimmed[0] != '-') || trimmed[3] != ':' {
		return nil, errors.New("unknown timezone")
	}
	hours, err := strconv.Atoi(trimmed[1:3])
	if err != nil || hours > 23 {
		return nil, errors.New("invalid offset")
	}
	minutes, err := strconv.Atoi(trimmed[4:6])
	if err != nil || minutes > 59 {
		return nil, errors.New("invalid offset")
	}
	seconds := hours*3600 + minutes*60
	if trimmed[0] == '-' {
		seconds = -seconds
	}
	return time.FixedZone(trimmed, seconds), nil
}

// TrainingDay attributes this report using its own zone, falling back to the
// supplied user zone.
func (r WorkoutReport) TrainingDay(userZone string) (TrainingDay, error) {
	return TrainingDayFor(r.Start, r.Timezone, userZone)
}

// WorkoutReceipt is the durable idempotency record for one workout ID. Key and
// TaskID are deterministic, so a lost response or a crash between task creation
// and receipt persistence cannot rebuild the task under another identity.
type WorkoutReceipt struct {
	Key         string      `json:"key"`
	WorkoutID   string      `json:"workout_id"`
	TaskID      string      `json:"task_id"`
	TrainingDay TrainingDay `json:"training_day"`
	AcceptedAt  time.Time   `json:"accepted_at"`
}

// WorkoutTask is the host-orchestration request. It has no scheduler table,
// session or approval bypass fields. The trusted host applies its normal
// task/approval policy and deduplicates ID.
type WorkoutTask struct {
	ID             string
	IdempotencyKey string
	WorkoutID      string
	Title          string
	Activity       string
	TrainingDay    TrainingDay
	Report         WorkoutReport
}

// WorkoutTaskConfirmation is the host's answer to EnsureWorkoutTask.
type WorkoutTaskConfirmation struct {
	TaskID    string
	ReceiptID string
	Created   bool
}

// WorkoutTaskPort is implemented by the trusted integration. EnsureWorkoutTask
// must be idempotent on task ID and may return ErrDeliveryUnknown when the
// outcome of a previous delivery is not known.
type WorkoutTaskPort interface {
	EnsureWorkoutTask(ctx context.Context, task WorkoutTask) (WorkoutTaskConfirmation, error)
}

// WorkoutReceiptQuery pages retained receipts.
type WorkoutReceiptQuery struct {
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// WorkoutReceiptPage is one bounded receipt page. Total is the retained count,
// not a device-health sample count.
type WorkoutReceiptPage struct {
	Items      []WorkoutReceipt `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more"`
	Total      int              `json:"total"`
}

// WorkoutStore is the receipt persistence port. Save is atomic on Key: when a
// receipt already exists it returns that receipt and created=false.
type WorkoutStore interface {
	GetWorkoutReceipt(ctx context.Context, key string) (WorkoutReceipt, bool, error)
	SaveWorkoutReceipt(ctx context.Context, receipt WorkoutReceipt) (WorkoutReceipt, bool, error)
	ListWorkoutReceipts(ctx context.Context, q WorkoutReceiptQuery) (WorkoutReceiptPage, error)
}

// WorkoutResult is returned for both first submissions and duplicates.
type WorkoutResult struct {
	Receipt     WorkoutReceipt `json:"receipt"`
	Duplicate   bool           `json:"duplicate"`
	TaskCreated bool           `json:"task_created"`
}

// Workouts orchestrates report validation, training-day attribution,
// idempotent task delivery and receipts.
type Workouts struct {
	store    WorkoutStore
	tasks    WorkoutTaskPort
	clock    healthapi.Clock
	userZone string

	// submitMu serializes submissions inside one extension process. The task
	// port's deterministic ID remains the cross-process dedupe guard.
	submitMu sync.Mutex
}

// NewWorkouts constructs the workout orchestrator. userZone is an IANA zone or
// fixed offset used only when the report carries no record zone.
func NewWorkouts(store WorkoutStore, tasks WorkoutTaskPort, clock healthapi.Clock, userZone string) (*Workouts, error) {
	if clock == nil {
		clock = healthapi.SystemClock{}
	}
	userZone = strings.TrimSpace(userZone)
	if userZone != "" {
		if _, err := loadTrainingZone(userZone); err != nil {
			return nil, fmt.Errorf("%w: user timezone", ErrInvalidQuery)
		}
	}
	return &Workouts{store: store, tasks: tasks, clock: clock, userZone: userZone}, nil
}

func (w *Workouts) now() time.Time { return w.clock.Now().UTC() }

// IdempotencyKey returns the deterministic receipt key for a workout ID.
func IdempotencyKey(workoutID string) string {
	return "workout:" + strings.ToLower(strings.TrimSpace(workoutID))
}

// TaskID returns the deterministic host-task identity for a workout ID.
func TaskID(workoutID string) string {
	return "workout-" + strings.ToLower(strings.TrimSpace(workoutID))
}

// Submit accepts one report. It first checks the original receipt, then calls
// the idempotent task port. If that answer is lost it reads the receipt again
// and never blindly creates another task in the same uncertain call.
func (w *Workouts) Submit(ctx context.Context, report WorkoutReport) (WorkoutResult, error) {
	now := w.now()
	if err := report.normalize(now); err != nil {
		return WorkoutResult{}, err
	}
	day, err := TrainingDayFor(report.Start, report.Timezone, w.userZone)
	if err != nil {
		return WorkoutResult{}, err
	}
	if w.store == nil {
		return WorkoutResult{}, ErrUnavailable
	}
	key := IdempotencyKey(report.ID)

	w.submitMu.Lock()
	defer w.submitMu.Unlock()

	if existing, ok, err := w.store.GetWorkoutReceipt(ctx, key); err != nil {
		return WorkoutResult{}, err
	} else if ok {
		return WorkoutResult{Receipt: existing, Duplicate: true}, nil
	}
	if w.tasks == nil {
		return WorkoutResult{}, ErrUnavailable
	}

	task := WorkoutTask{
		ID:             TaskID(report.ID),
		IdempotencyKey: key,
		WorkoutID:      report.ID,
		Title:          report.Title,
		Activity:       report.Activity,
		TrainingDay:    day,
		Report:         report,
	}
	confirmation, err := w.tasks.EnsureWorkoutTask(ctx, task)
	if err != nil {
		if errors.Is(err, ErrDeliveryUnknown) {
			if existing, ok, lookupErr := w.store.GetWorkoutReceipt(ctx, key); lookupErr != nil {
				return WorkoutResult{}, lookupErr
			} else if ok {
				return WorkoutResult{Receipt: existing, Duplicate: true}, nil
			}
			return WorkoutResult{}, ErrDeliveryUnknown
		}
		return WorkoutResult{}, err
	}
	taskID := confirmation.TaskID
	if taskID == "" {
		taskID = task.ID
	}
	receipt := WorkoutReceipt{
		Key:         key,
		WorkoutID:   report.ID,
		TaskID:      taskID,
		TrainingDay: day,
		AcceptedAt:  now,
	}
	stored, created, err := w.store.SaveWorkoutReceipt(ctx, receipt)
	if err != nil {
		return WorkoutResult{}, err
	}
	return WorkoutResult{Receipt: stored, Duplicate: !created, TaskCreated: confirmation.Created && created}, nil
}

// Reconcile looks up the original receipt before any explicit retry. It never
// creates a task.
func (w *Workouts) Reconcile(ctx context.Context, workoutID string) (WorkoutReceipt, bool, error) {
	workoutID = strings.ToLower(strings.TrimSpace(workoutID))
	if !validWorkoutID(workoutID) {
		return WorkoutReceipt{}, false, ErrInvalidQuery
	}
	if w.store == nil {
		return WorkoutReceipt{}, false, ErrUnavailable
	}
	return w.store.GetWorkoutReceipt(ctx, IdempotencyKey(workoutID))
}

// List returns a bounded receipt page.
func (w *Workouts) List(ctx context.Context, q WorkoutReceiptQuery) (WorkoutReceiptPage, error) {
	if w.store == nil {
		return WorkoutReceiptPage{}, ErrUnavailable
	}
	q.Limit = clampPageSize(q.Limit)
	if q.Cursor != "" && len(q.Cursor) > 1024 {
		return WorkoutReceiptPage{}, ErrInvalidQuery
	}
	return w.store.ListWorkoutReceipts(ctx, q)
}
