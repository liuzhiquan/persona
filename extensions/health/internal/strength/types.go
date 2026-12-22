package strength

import "time"

// ExerciseID identifies a user exercise. Deleted exercises keep their row and
// identifier so historical sets and reports remain readable.
type ExerciseID string

// CatalogKey is the stable logical identity of a public catalog movement. It is
// never a filesystem path.
type CatalogKey string

// SetID identifies one persisted working or warm-up set.
type SetID string

// WorkoutID groups the sets committed by one workout settlement.
type WorkoutID string

// PlanID identifies a saved training plan.
type PlanID string

// DraftID identifies an editable workout or plan draft.
type DraftID string

// CardID identifies an existing assistant card. It is opaque to this package.
type CardID string

// CommandID is the client-generated idempotency key carried by a card action or
// a page confirmation. Retries reuse it; a different command always gets a new
// identity.
type CommandID string

// Exercise is one user movement. CatalogKey is a separate, compare-and-set
// reference: renaming or editing the exercise never clears or overwrites it.
type Exercise struct {
	ID               ExerciseID
	Name             string
	Aliases          []string
	PrimaryMuscles   []string
	SecondaryMuscles []string
	Equipment        string
	WeightRule       string
	Setting          string
	CatalogKey       CatalogKey
	CreatedAt        time.Time
	UpdatedAt        time.Time
	DeletedAt        *time.Time
}

// ExerciseInput is the user-editable part of an exercise. It deliberately has
// no catalog key: links change only through LinkCatalog.
type ExerciseInput struct {
	Name             string
	Aliases          []string
	PrimaryMuscles   []string
	SecondaryMuscles []string
	Equipment        string
	WeightRule       string
	Setting          string
}

// Set is one persisted strength set. Empty WorkoutID or DraftID means the set
// was recorded outside that grouping.
type Set struct {
	ID         SetID
	ExerciseID ExerciseID
	WeightKg   float64
	Reps       int
	Warmup     bool
	At         time.Time
	WorkoutID  WorkoutID
	DraftID    DraftID
	Seq        int64
	CreatedAt  time.Time
	DeletedAt  *time.Time
}

// SetFilter bounds a set query. Zero From/Until leave that side unbounded and a
// zero Limit lets the store return the complete range for report aggregation.
type SetFilter struct {
	ExerciseID ExerciseID
	WorkoutID  WorkoutID
	DraftID    DraftID
	From       time.Time
	Until      time.Time
	// ActiveOnly drops tombstoned sets before Limit is applied. It prevents
	// deleted rows from consuming a recent-history page's quota.
	ActiveOnly bool
	Limit      int
}

// Workout is one training session header. Its sets are loaded separately.
type Workout struct {
	ID        WorkoutID
	Start     time.Time
	End       time.Time
	Note      string
	CreatedAt time.Time
}

// PlanEntry is one prescribed movement in a plan.
type PlanEntry struct {
	ExerciseID ExerciseID
	Sets       int
	Reps       int
}

// Plan is a saved training day. Revision supports optimistic page updates.
type Plan struct {
	ID        PlanID
	Day       time.Time
	Entries   []PlanEntry
	Revision  int64
	UpdatedAt time.Time
}

// Summary contains counts only. It is safe for the Health home status: no
// exercise names, notes, identifiers, paths or device data belong here.
type Summary struct {
	Sets     int
	Workouts int
}

// DraftKind distinguishes a workout draft from a planned-day draft.
type DraftKind string

const (
	// DraftWorkout records sets performed now or at explicit times.
	DraftWorkout DraftKind = "workout"
	// DraftPlan records a future plan for PlanDay.
	DraftPlan DraftKind = "plan"
)

// Valid reports whether k is a supported draft kind.
func (k DraftKind) Valid() bool { return k == DraftWorkout || k == DraftPlan }

// DraftStatus is the terminal or open state of a draft.
type DraftStatus string

const (
	// DraftOpen can still be edited and settled.
	DraftOpen DraftStatus = "open"
	// DraftSaved was committed as a workout or plan.
	DraftSaved DraftStatus = "saved"
	// DraftDiscarded was abandoned without writing sets.
	DraftDiscarded DraftStatus = "discarded"
)

// Settled reports whether the draft is terminal.
func (s DraftStatus) Settled() bool { return s == DraftSaved || s == DraftDiscarded }

// DraftSet is one validated working row in a draft. At is optional for workout
// drafts and ignored for plan drafts, which use the draft's PlanDay.
type DraftSet struct {
	ExerciseID ExerciseID
	WeightKg   float64
	Reps       int
	Warmup     bool
	At         *time.Time
}

// DraftBody is the complete editable payload. Workout drafts use Sets; plan
// drafts use PlanEntries. Keeping both strongly typed means no arbitrary JSON
// or map crosses the store boundary.
type DraftBody struct {
	Sets        []DraftSet
	PlanEntries []PlanEntry
	Note        string
}

// CardReference binds a draft to the card that projected it. Revision is the
// draft revision shown by that projection; legacy card buttons are rejected
// when it no longer matches the draft, preventing an old card from settling a
// newer edit. ConversationID and MachineID are used only to validate the card
// origin and are never rendered or included in status.
type CardReference struct {
	ID             CardID
	ConversationID string
	MachineID      string
	Version        int64
	Revision       int64
}

// Draft is an editable unit of work. Revision starts at one and increments on
// every body change and settlement.
type Draft struct {
	ID                DraftID
	Kind              DraftKind
	Status            DraftStatus
	Revision          int64
	Body              DraftBody
	PlanDay           *time.Time
	Card              CardReference
	WorkoutID         WorkoutID
	CreatedAt         time.Time
	UpdatedAt         time.Time
	SettledAt         *time.Time
	SettlementCommand CommandID
}

// SettlementAction is the terminal choice carried by a confirmation or legacy
// card button.
type SettlementAction string

const (
	// SettleSave commits the draft's sets (or plan) and its receipt.
	SettleSave SettlementAction = "save"
	// SettleDiscard closes the draft without writing training records.
	SettleDiscard SettlementAction = "discard"
)

// Valid reports whether a is a supported settlement action.
func (a SettlementAction) Valid() bool { return a == SettleSave || a == SettleDiscard }

// Receipt is the authoritative result of one settlement. The store writes it
// in the same transaction as the workout/sets or plan and the terminal draft
// update. Replaying the same CommandID returns this record.
type Receipt struct {
	CommandID     CommandID
	DraftID       DraftID
	Action        SettlementAction
	CardID        CardID
	CardVersion   int64
	DraftRevision int64
	WorkoutID     WorkoutID
	PlanID        PlanID
	SetIDs        []SetID
	At            time.Time
}

// SettlementCommand is one idempotent terminal transition. ExpectedRevision
// and ExpectedCardVersion were read together before the call; the store must
// re-check both, along with the card identity and conversation when supplied,
// inside its transaction. A zero ExpectedCardVersion means the draft has no
// card yet.
type SettlementCommand struct {
	DraftID             DraftID
	CardID              CardID
	ConversationID      string
	CommandID           CommandID
	Action              SettlementAction
	ExpectedRevision    int64
	ExpectedCardVersion int64
	At                  time.Time
	// Lang selects the best-effort projected card language. It is not part of
	// the command fingerprint or the receipt.
	Lang string
}

// SettlementOutcome distinguishes a commit from an idempotent replay or a safe
// refusal. These are business outcomes, not transport errors.
type SettlementOutcome string

const (
	// SettlementApplied committed this command.
	SettlementApplied SettlementOutcome = "applied"
	// SettlementReplayed found the same command and returns its receipt.
	SettlementReplayed SettlementOutcome = "replayed"
	// SettlementCommandConflict reused a command id for another action or card
	// version; the existing receipt is returned and nothing new is written.
	SettlementCommandConflict SettlementOutcome = "command_conflict"
	// SettlementAlreadySettled found a terminal draft with another command; its
	// receipt is returned.
	SettlementAlreadySettled SettlementOutcome = "already_settled"
	// SettlementVersionMismatch refused the command because the draft or card
	// changed. Current carries the latest draft when available.
	SettlementVersionMismatch SettlementOutcome = "version_mismatch"
	// SettlementNotFound found no matching draft/card/conversation binding.
	SettlementNotFound SettlementOutcome = "not_found"
)

// SettlementResult is returned for both commits and safe refusals. Receipt is
// non-nil for every outcome that re-reads a completed settlement.
type SettlementResult struct {
	Outcome SettlementOutcome
	Receipt *Receipt
	Draft   *Draft
	Sets    []Set
	// ProjectionErr records a failure to update the existing card after a
	// durable commit. It never rolls back or invalidates the settlement.
	ProjectionErr error
}

// Settled reports whether an authoritative receipt was read or created.
func (r SettlementResult) Settled() bool { return r.Receipt != nil }

// ReportQuery selects one workout or a bounded recent period.
type ReportQuery struct {
	WorkoutID WorkoutID
	Days      int
}

// ExerciseReport is the localized-data-neutral aggregate for one movement.
// Exercise names are user/catalog data and are rendered as-is by the page.
type ExerciseReport struct {
	ExerciseID       ExerciseID
	Name             string
	Sets             int
	Reps             int
	VolumeKg         float64
	BestWeightKg     float64
	EstimatedOneRMKg float64
}

// Report is one deterministic training report for a workout or period.
type Report struct {
	WorkoutID WorkoutID
	From      time.Time
	Until     time.Time
	Workouts  int
	Sets      int
	Reps      int
	VolumeKg  float64
	Exercises []ExerciseReport
}
