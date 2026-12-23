package devices

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
)

// ProtocolVersion is the phone-to-extension contract version carried by every
// read response. It is negotiated with the device bridge; an older phone that
// does not support it is unavailable rather than guessed compatible.
const ProtocolVersion = 1

const (
	// DefaultQueryRange is used when a read names no time window.
	DefaultQueryRange = 30 * 24 * time.Hour
	// MaxQueryRange bounds one device read. Larger histories are read in
	// windows or through the change feed.
	MaxQueryRange = 366 * 24 * time.Hour
	// MaxQueryLimit is the largest page a caller may request.
	MaxQueryLimit = 100
	// UIPageSize is the number of rows drawn on one Health page.
	UIPageSize = 20
)

// Sentinel failures let the trusted integration classify a result without
// matching localized text.
var (
	ErrUnavailable       = errors.New("health devices: unavailable")
	ErrOffline           = errors.New("health devices: phone offline")
	ErrPermission        = errors.New("health devices: system permission not granted")
	ErrNoDevice          = errors.New("health devices: no explicitly selected phone")
	ErrDeviceNotFound    = errors.New("health devices: selected phone is no longer paired")
	ErrDeviceMismatch    = errors.New("health devices: request names a different selected phone")
	ErrUnsupported       = errors.New("health devices: protocol version unsupported")
	ErrInvalidQuery      = errors.New("health devices: invalid query")
	ErrInvalidWrite      = errors.New("health devices: invalid write request")
	ErrWriteDenied       = errors.New("health devices: write access denied")
	ErrDeliveryUnknown   = errors.New("health devices: delivery outcome unknown")
	ErrInvalidTransition = errors.New("health devices: invalid tell state transition")
	ErrNotFound          = errors.New("health devices: record not found")
	ErrConflict          = errors.New("health devices: stored receipt conflicts")
	ErrUnverifiedCaller  = errors.New("health devices: caller context is not verified")
	ErrSpaceMismatch     = errors.New("health devices: caller is outside the bound Health space")
	ErrSessionMismatch   = errors.New("health devices: conversation context does not match the verified caller")
	ErrApproval          = errors.New("health devices: write was not approved for this request")
)

// Availability is the explicit usability state of one phone. It is never
// collapsed into an empty result set.
type Availability string

const (
	AvailabilityUnknown            Availability = "unknown"
	AvailabilityReady              Availability = "ready"
	AvailabilityOffline            Availability = "offline"
	AvailabilityPermissionRequired Availability = "permission_required"
	AvailabilityPermissionDenied   Availability = "permission_denied"
	AvailabilityUnsupported        Availability = "unsupported"
	AvailabilityNoDevice           Availability = "no_device"
	AvailabilityUnpaired           Availability = "unpaired"
)

// Ready reports whether a fresh, authorized read may be attempted.
func (a Availability) Ready() bool { return a == AvailabilityReady }

// Permission is the phone's Health authorization state for this installation.
type Permission string

const (
	PermissionUnknown Permission = "unknown"
	PermissionGranted Permission = "granted"
	PermissionDenied  Permission = "denied"
)

// DataType is one kind of health data the bridge can expose.
type DataType string

const (
	TypeSteps        DataType = "steps"
	TypeHeartRate    DataType = "heart_rate"
	TypeActiveEnergy DataType = "active_energy"
	TypeDistance     DataType = "distance"
	TypeSleep        DataType = "sleep"
	TypeWorkout      DataType = "workout"
)

// Valid reports whether t is part of the typed protocol.
func (t DataType) Valid() bool {
	switch t {
	case TypeSteps, TypeHeartRate, TypeActiveEnergy, TypeDistance, TypeSleep, TypeWorkout:
		return true
	default:
		return false
	}
}

// Unit returns the display unit used for aggregate values when the device
// does not supply a more specific one.
func (t DataType) Unit() string {
	switch t {
	case TypeSteps:
		return "steps"
	case TypeHeartRate:
		return "bpm"
	case TypeActiveEnergy:
		return "kcal"
	case TypeDistance:
		return "m"
	case TypeSleep:
		return "min"
	default:
		return ""
	}
}

// TypeSupport describes one data type and the directions the phone authorizes.
type TypeSupport struct {
	Type  DataType `json:"type"`
	Unit  string   `json:"unit,omitempty"`
	Read  bool     `json:"read"`
	Write bool     `json:"write"`
}

// Device is the bridge's current description of one paired phone. ID is a
// stable routing value: it may be used in protocol requests and action values,
// but it never enters the home StatusProvider text. Name is a user-facing
// label, not a machine identifier.
type Device struct {
	ID               string        `json:"id"`
	Name             string        `json:"name,omitempty"`
	Online           bool          `json:"online"`
	Permission       Permission    `json:"permission"`
	ProtocolVersions []int         `json:"protocol_versions,omitempty"`
	Types            []TypeSupport `json:"types,omitempty"`
	SnapshotAt       time.Time     `json:"snapshot_at"`
}

// SupportsProtocol reports whether the phone and extension share v1.
func (d Device) SupportsProtocol() bool {
	for _, version := range d.ProtocolVersions {
		if version == ProtocolVersion {
			return true
		}
	}
	return false
}

// Availability derives the explicit device state. Online and Permission stay
// visible independently so an offline phone with revoked access is not
// misreported as merely offline.
func (d Device) Availability() Availability {
	if d.Permission == PermissionDenied {
		return AvailabilityPermissionDenied
	}
	if !d.Online {
		return AvailabilityOffline
	}
	if d.Permission != PermissionGranted {
		return AvailabilityPermissionRequired
	}
	if !d.SupportsProtocol() {
		return AvailabilityUnsupported
	}
	return AvailabilityReady
}

// UnavailableError names the exact state and device that could not be read.
// Its message intentionally omits the device ID; callers may inspect DeviceID
// for routing, while user-facing copy uses the localized Availability.
type UnavailableError struct {
	DeviceID     string
	Availability Availability
}

func (e *UnavailableError) Error() string {
	return "health devices: " + string(e.Availability)
}

// Unwrap maps the state to a stable sentinel.
func (e *UnavailableError) Unwrap() error {
	switch e.Availability {
	case AvailabilityOffline:
		return ErrOffline
	case AvailabilityPermissionDenied, AvailabilityPermissionRequired:
		return ErrPermission
	case AvailabilityUnsupported:
		return ErrUnsupported
	case AvailabilityNoDevice:
		return ErrNoDevice
	case AvailabilityUnpaired:
		return ErrDeviceNotFound
	default:
		return ErrUnavailable
	}
}

// Query is one bounded read. DeviceID is the explicitly selected phone; when
// empty the service's current selection is used. Types empty means every type
// the phone offers for this installation. Start and End are half-open
// [Start, End). Cursor comes from a previous Page.
type Query struct {
	DeviceID string     `json:"device_id,omitempty"`
	Types    []DataType `json:"types,omitempty"`
	Start    time.Time  `json:"start"`
	End      time.Time  `json:"end"`
	Limit    int        `json:"limit,omitempty"`
	Cursor   string     `json:"cursor,omitempty"`
}

// SummaryQuery names an aggregate read.
type SummaryQuery = Query

// RecordQuery names a raw-record read.
type RecordQuery = Query

// ChangeQuery names an incremental-change read.
type ChangeQuery = Query

// WorkoutQuery names a workout-report read.
type WorkoutQuery = Query

func validRoutingValue(value string, max int) bool {
	if value == "" || len(value) > max {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// normalizeQuery validates bounds and fills the default window and page size.
// It never clamps an excessive limit silently: a caller asking for more than
// the protocol maximum made an invalid request.
func normalizeQuery(q Query, now time.Time) (Query, error) {
	if q.DeviceID != "" && !validRoutingValue(q.DeviceID, 128) {
		return q, ErrInvalidQuery
	}
	if q.Cursor != "" && len(q.Cursor) > 1024 {
		return q, ErrInvalidQuery
	}
	if q.Limit == 0 {
		q.Limit = UIPageSize
	}
	if q.Limit < 0 || q.Limit > MaxQueryLimit {
		return q, ErrInvalidQuery
	}
	if len(q.Types) > 32 {
		return q, ErrInvalidQuery
	}
	seen := make(map[DataType]bool, len(q.Types))
	for _, kind := range q.Types {
		if !kind.Valid() || seen[kind] {
			return q, ErrInvalidQuery
		}
		seen[kind] = true
	}
	if q.Start.IsZero() && q.End.IsZero() {
		q.End = now
		q.Start = now.Add(-DefaultQueryRange)
	} else if q.Start.IsZero() {
		q.Start = q.End.Add(-DefaultQueryRange)
	} else if q.End.IsZero() {
		q.End = now
	}
	if !q.End.After(q.Start) || q.End.Sub(q.Start) > MaxQueryRange {
		return q, ErrInvalidQuery
	}
	return q, nil
}

// Summary is an aggregate value for one type and window.
type Summary struct {
	Type       DataType  `json:"type"`
	Unit       string    `json:"unit"`
	Value      float64   `json:"value"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	Source     string    `json:"source,omitempty"`
	SnapshotAt time.Time `json:"snapshot_at"`
}

// Record is one typed health record. Notes and arbitrary metadata are not part
// of this contract.
type Record struct {
	ID         string    `json:"id"`
	DeviceID   string    `json:"device_id,omitempty"`
	Type       DataType  `json:"type"`
	Unit       string    `json:"unit,omitempty"`
	Value      float64   `json:"value"`
	Label      string    `json:"label,omitempty"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	Source     string    `json:"source,omitempty"`
	SnapshotAt time.Time `json:"snapshot_at"`
}

// ChangeOp is an upsert or deletion tombstone.
type ChangeOp string

const (
	ChangeUpsert ChangeOp = "upsert"
	ChangeDelete ChangeOp = "delete"
)

// Change is one incremental record change.
type Change struct {
	Cursor    string    `json:"cursor"`
	Op        ChangeOp  `json:"op"`
	Record    Record    `json:"record"`
	ChangedAt time.Time `json:"changed_at"`
}

// Page is a bounded device response. Availability is Ready for every returned
// page; a failed read returns an UnavailableError instead of a Page with zero
// items. Source and SnapshotAt describe the phone's answer.
type Page[T any] struct {
	Version      int          `json:"version"`
	DeviceID     string       `json:"device_id"`
	Availability Availability `json:"availability"`
	Items        []T          `json:"items"`
	Start        time.Time    `json:"start"`
	End          time.Time    `json:"end"`
	NextCursor   string       `json:"next_cursor,omitempty"`
	HasMore      bool         `json:"has_more"`
	Source       string       `json:"source,omitempty"`
	SnapshotAt   time.Time    `json:"snapshot_at"`
}

// WriteSample is one sample this extension created and is explicitly allowed
// to write back. Source is deliberately absent: the service fixes it to this
// extension's origin, so a payload cannot claim another app's records.
type WriteSample struct {
	ClientRecordID string    `json:"client_record_id"`
	Type           DataType  `json:"type"`
	Unit           string    `json:"unit,omitempty"`
	Value          float64   `json:"value"`
	Start          time.Time `json:"start"`
	End            time.Time `json:"end"`
}

// WriteRequest is an explicit, user-consented write-back. ConsentID refers to
// the system/owner grant obtained in the phone foreground; it is not a token
// and is never rendered or stored in home status.
type WriteRequest struct {
	DeviceID  string        `json:"device_id"`
	RequestID string        `json:"request_id"`
	ConsentID string        `json:"consent_id"`
	Samples   []WriteSample `json:"samples"`
	// Origin is fixed by the service and never accepted from a caller.
	Origin string `json:"-"`
}

// WriteOrigin identifies samples created by this extension. The phone bridge
// may use it to restrict write-back to records this application created.
const WriteOrigin = "persona.health"

// WriteReceipt is the phone's idempotent answer to a write request.
type WriteReceipt struct {
	RequestID  string    `json:"request_id"`
	Accepted   bool      `json:"accepted"`
	Applied    int       `json:"applied"`
	SnapshotAt time.Time `json:"snapshot_at"`
}

// DeviceTransport is the narrow relay contract. Implementations bind the
// authenticated installation and exact device route; this package never asks
// the hub for an arbitrary phone command. Every method must honor Query.Limit
// and return at most that many items.
type DeviceTransport interface {
	ListDevices(ctx context.Context) ([]Device, error)
	ReadSummaries(ctx context.Context, q Query) (Page[Summary], error)
	ReadRecords(ctx context.Context, q Query) (Page[Record], error)
	ReadChanges(ctx context.Context, q Query) (Page[Change], error)
	ReadWorkouts(ctx context.Context, q Query) (Page[WorkoutReport], error)
	WriteSamples(ctx context.Context, req WriteRequest) (WriteReceipt, error)
}

// Relay is an alternate name for DeviceTransport used by integration code.
type Relay = DeviceTransport

func validateWriteRequest(req WriteRequest, now time.Time) error {
	if !validRoutingValue(req.DeviceID, 128) || !validRoutingValue(req.RequestID, 128) {
		return ErrInvalidWrite
	}
	if strings.TrimSpace(req.ConsentID) == "" || len(req.ConsentID) > 256 {
		return ErrWriteDenied
	}
	if len(req.Samples) == 0 || len(req.Samples) > 100 {
		return ErrInvalidWrite
	}
	for _, sample := range req.Samples {
		if !validRoutingValue(sample.ClientRecordID, 128) || !sample.Type.Valid() {
			return ErrInvalidWrite
		}
		if !sample.Start.After(time.Time{}) || !sample.End.After(sample.Start) {
			return ErrInvalidWrite
		}
		if sample.End.After(now.Add(24 * time.Hour)) {
			return ErrInvalidWrite
		}
	}
	return nil
}

// clampPageSize keeps reference adapters and callers within the protocol.
func clampPageSize(limit int) int {
	if limit <= 0 {
		return UIPageSize
	}
	if limit > MaxQueryLimit {
		return MaxQueryLimit
	}
	return limit
}
