package archive

import (
	"errors"
	"fmt"
	"time"
)

// SampleUUID is a HealthKit object UUID and the archive's idempotency key.
type SampleUUID string

// SampleType names a HealthKit sample type. Any well-formed name is accepted:
// there is deliberately no allow-list, so a newer client can archive a type
// this build does not know yet.
type SampleType string

// Kind is the HealthKit class of a sample, also forward-compatible.
type Kind string

// Op says what one change-row represents.
type Op string

const (
	// OpUpsert is the sample's current live state.
	OpUpsert Op = "upsert"
	// OpDelete is a tombstone.
	OpDelete Op = "delete"
)

// Valid reports whether o is a known operation.
func (o Op) Valid() bool { return o == OpUpsert || o == OpDelete }

// DeleteReason says why a sample is tombstoned.
type DeleteReason string

const (
	// DeletedByHealthKit means the phone observed the deletion. Such a
	// tombstone is permanent: a later upload of the same UUID cannot revive it.
	DeletedByHealthKit DeleteReason = "healthkit"
	// DeletedByReconcile means a complete re-read did not find the sample. It
	// may be revived if the sample appears again.
	DeletedByReconcile DeleteReason = "reconcile"
)

// Valid reports whether r is a known reason.
func (r DeleteReason) Valid() bool {
	return r == DeletedByHealthKit || r == DeletedByReconcile
}

// TZSource says where a sample's time zone came from.
type TZSource string

const (
	// TZFromSample is the sample's own time zone.
	TZFromSample TZSource = "sample"
	// TZFromStream is the uploading stream's time zone.
	TZFromStream TZSource = "stream"
)

// Valid reports whether s is a known source; empty means no zone.
func (s TZSource) Valid() bool {
	return s == "" || s == TZFromSample || s == TZFromStream
}

// StreamID identifies one app install on one phone. A reinstall is a new stream.
type StreamID string

// BatchID is the client's id for one upload. Retries reuse it.
type BatchID string

// BundleID is a source's bundle identifier.
type BundleID string

// ProductType is the source revision's product type.
type ProductType string

// Anchor is the phone's opaque query anchor after a batch.
type Anchor string

// Trigger says what woke the upload.
type Trigger string

const (
	TriggerBackgroundDelivery Trigger = "background_delivery"
	TriggerAppRefresh         Trigger = "app_refresh"
	TriggerProcessing         Trigger = "processing"
	TriggerPush               Trigger = "push"
	TriggerForeground         Trigger = "foreground"
	TriggerUnlock             Trigger = "unlock"
)

// Valid reports whether t is a known trigger.
func (t Trigger) Valid() bool {
	switch t {
	case TriggerBackgroundDelivery, TriggerAppRefresh, TriggerProcessing,
		TriggerPush, TriggerForeground, TriggerUnlock:
		return true
	default:
		return false
	}
}

// Phase is how far a stream's read of one type has progressed.
type Phase string

const (
	// PhaseBackfill is the full historical read.
	PhaseBackfill Phase = "backfill"
	// PhaseIncremental follows the completed full read.
	PhaseIncremental Phase = "incremental"
)

// Valid reports whether p is a known phase.
func (p Phase) Valid() bool { return p == PhaseBackfill || p == PhaseIncremental }

// Reconcile is what a completed backfill round did to unseen live rows.
type Reconcile string

const (
	ReconcileNone  Reconcile = "none"
	ReconcileSwept Reconcile = "swept"
	ReconcileHeld  Reconcile = "held"
)

// Seq is a change number. Writers allocate it in commit order; clients must
// never substitute a client timestamp.
type Seq int64

// Source is an HKSourceRevision.
type Source struct {
	BundleID BundleID `json:"bundle_id"`
	Name     string   `json:"name"`
	Version  string   `json:"version"`
}

// Device is an HKDevice together with the source revision's product type.
type Device struct {
	Name        string      `json:"name"`
	Model       string      `json:"model"`
	Hardware    string      `json:"hardware"`
	ProductType ProductType `json:"product_type"`
}

// Association names another sample referred to by this one.
type Association struct {
	UUID SampleUUID `json:"uuid"`
	Of   SampleType `json:"type"`
}

// Stream is the phone install that uploaded a batch.
type Stream struct {
	Install     StreamID `json:"install_id"`
	TimeZone    string   `json:"time_zone"`
	DeviceModel string   `json:"device_model"`
	OSVersion   string   `json:"os_version"`
	AppVersion  string   `json:"app_version"`
}

// UploadSample is one sample in a batch. Source and Device index the batch's
// reference lists; nil means HealthKit supplied none.
type UploadSample struct {
	UUID         SampleUUID    `json:"uuid"`
	Start        Time          `json:"start"`
	End          Time          `json:"end"`
	TZ           string        `json:"tz,omitempty"`
	Value        *float64      `json:"value"`
	ValueLabel   string        `json:"value_label,omitempty"`
	Unit         string        `json:"unit"`
	Source       *int          `json:"source,omitempty"`
	Device       *int          `json:"device,omitempty"`
	Metadata     Metadata      `json:"metadata"`
	Extra        Extra         `json:"extra,omitempty"`
	Associations []Association `json:"associations,omitempty"`
}

// BatchVersion is the upload format this package reads.
const BatchVersion = 1

// Batch is one upload: samples and deletions of one type from one stream.
type Batch struct {
	V          int            `json:"v"`
	Batch      BatchID        `json:"batch_id"`
	Stream     Stream         `json:"stream"`
	Trigger    Trigger        `json:"trigger"`
	Of         SampleType     `json:"type"`
	Class      Kind           `json:"kind"`
	Generation int            `json:"generation"`
	Phase      Phase          `json:"phase"`
	Complete   bool           `json:"complete"`
	Anchor     Anchor         `json:"anchor,omitempty"`
	Sources    []Source       `json:"sources,omitempty"`
	Devices    []Device       `json:"devices,omitempty"`
	Samples    []UploadSample `json:"samples"`
	Deleted    []SampleUUID   `json:"deleted,omitempty"`
}

// Result is the answer to a batch. A retry returns the original counts with
// Duplicate set; SeqMax is the archive high water after the commit.
type Result struct {
	Batch     BatchID   `json:"batch_id"`
	Duplicate bool      `json:"duplicate"`
	Inserted  int       `json:"inserted"`
	Unchanged int       `json:"unchanged"`
	Revised   int       `json:"revised"`
	Revived   int       `json:"revived"`
	Deleted   int       `json:"deleted"`
	Reconcile Reconcile `json:"reconcile"`
	Swept     int       `json:"swept"`
	SeqMax    Seq       `json:"seq_max"`
}

// BatchStatus is a retained batch answer and where it came from.
type BatchStatus struct {
	Result
	Stream     StreamID   `json:"stream"`
	Of         SampleType `json:"type"`
	Trigger    Trigger    `json:"trigger"`
	ReceivedAt Time       `json:"received_at"`
}

// Sample is a sample's latest state or its tombstone, as readers consume it.
type Sample struct {
	Seq          Seq           `json:"seq"`
	Op           Op            `json:"op"`
	UUID         SampleUUID    `json:"uuid"`
	Revision     int           `json:"revision"`
	Of           SampleType    `json:"type"`
	Class        Kind          `json:"kind,omitempty"`
	Start        Time          `json:"start,omitzero"`
	End          Time          `json:"end,omitzero"`
	TZ           string        `json:"tz,omitempty"`
	TZSource     TZSource      `json:"tz_source,omitempty"`
	Value        *float64      `json:"value"`
	ValueLabel   string        `json:"value_label,omitempty"`
	Unit         string        `json:"unit"`
	SourceBundle BundleID      `json:"source_bundle_id"`
	SourceName   string        `json:"source_name"`
	SourceVer    string        `json:"source_version"`
	Device       Device        `json:"device"`
	Metadata     Metadata      `json:"metadata"`
	Extra        Extra         `json:"extra,omitempty"`
	Associations []Association `json:"associations,omitempty"`
	Stream       StreamID      `json:"stream,omitempty"`
	Generation   int           `json:"generation"`
	ReceivedAt   Time          `json:"received_at,omitzero"`
	DeletedAt    Time          `json:"deleted_at,omitzero"`
	Reason       DeleteReason  `json:"reason,omitempty"`
}

// SampleQuery asks for one type's samples by start time and UUID keyset.
type SampleQuery struct {
	Of             SampleType
	From           time.Time
	Until          time.Time
	Cursor         string
	Limit          int
	IncludeDeleted bool
}

// ChangePage is a page of the change feed. Next and HighWater are decimal
// strings, matching the archive wire contract.
type ChangePage struct {
	Changes   []Sample `json:"changes"`
	Next      string   `json:"next"`
	HasMore   bool     `json:"has_more"`
	HighWater string   `json:"high_water"`
}

// SamplePage is a page of one type's samples by start time.
type SamplePage struct {
	Samples    []Sample `json:"samples"`
	NextCursor string   `json:"next_cursor"`
	HasMore    bool     `json:"has_more"`
	HighWater  string   `json:"high_water"`
}

// TypeTotal is one type's live/tombstone totals.
type TypeTotal struct {
	Of         SampleType `json:"type"`
	Class      Kind       `json:"kind"`
	Live       int64      `json:"live"`
	Deleted    int64      `json:"deleted"`
	FirstStart Time       `json:"first_start,omitzero"`
	LastEnd    Time       `json:"last_end,omitzero"`
}

// TypeProgress is one stream's read progress for one type.
type TypeProgress struct {
	Of          SampleType `json:"type"`
	Class       Kind       `json:"kind"`
	Phase       Phase      `json:"phase"`
	Generation  int        `json:"generation"`
	Anchor      Anchor     `json:"anchor,omitempty"`
	Samples     int64      `json:"samples"`
	CompleteAt  Time       `json:"complete_at,omitzero"`
	Reconcile   Reconcile  `json:"reconcile"`
	LastBatchAt Time       `json:"last_batch_at,omitzero"`
}

// StreamStatus is one phone install and its per-type progress.
type StreamStatus struct {
	Stream      StreamID       `json:"stream"`
	DeviceModel string         `json:"device_model"`
	OSVersion   string         `json:"os_version"`
	AppVersion  string         `json:"app_version"`
	TimeZone    string         `json:"time_zone"`
	CreatedAt   Time           `json:"created_at"`
	LastBatchAt Time           `json:"last_batch_at,omitzero"`
	Types       []TypeProgress `json:"types"`
}

// Status is the archive at a glance. It contains aggregate counts and
// read-progress metadata, never raw samples.
type Status struct {
	Enabled   bool           `json:"enabled"`
	Revision  int64          `json:"revision"`
	HighWater string         `json:"high_water"`
	Live      int64          `json:"live"`
	Deleted   int64          `json:"deleted"`
	Types     []TypeTotal    `json:"types"`
	Streams   []StreamStatus `json:"streams"`
}

// Settings is the owner's explicit archive switch. It starts disabled.
type Settings struct {
	Enabled  bool  `json:"enabled"`
	Revision int64 `json:"revision"`
}

var (
	// ErrInvalidBatch reports a malformed or out-of-contract upload.
	ErrInvalidBatch = errors.New("health archive: invalid batch")
	// ErrPayloadTooLarge reports a compressed or decompressed batch over limit.
	ErrPayloadTooLarge = fmt.Errorf("%w: payload too large", ErrInvalidBatch)
	// ErrUnsupportedEncoding reports a Content-Encoding other than identity/gzip.
	ErrUnsupportedEncoding = fmt.Errorf("%w: unsupported content encoding", ErrInvalidBatch)
	// ErrDisabled reports that the owner has not enabled archiving.
	ErrDisabled = errors.New("health archive: disabled")
	// ErrInvalidQuery reports an out-of-range sample or change query.
	ErrInvalidQuery = errors.New("health archive: invalid query")
	// ErrInvalidCursor reports a cursor this archive did not issue.
	ErrInvalidCursor = errors.New("health archive: invalid cursor")
	// ErrUnavailable reports a missing store or settings port.
	ErrUnavailable = errors.New("health archive: unavailable")
	// ErrRevisionConflict reports a compare-and-set settings mismatch.
	ErrRevisionConflict = errors.New("health archive: settings revision conflict")
)

// RevisionConflict carries the current settings so a caller can render them.
type RevisionConflict struct {
	Current Settings
}

// Error implements error.
func (e *RevisionConflict) Error() string { return ErrRevisionConflict.Error() }

// Unwrap lets errors.Is match ErrRevisionConflict.
func (e *RevisionConflict) Unwrap() error { return ErrRevisionConflict }

// SweepAllowed is the half-set guard: a completed round may sweep unseen rows
// only when it saw some live rows and at least half of the live total.
func SweepAllowed(round, live int64) bool {
	return round > 0 && round*2 >= live
}
