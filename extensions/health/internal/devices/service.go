package devices

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// Store combines the tell and workout receipt ports. MemoryStore implements
// both; Options also accepts separate stores for integrations that keep them
// in different tables.
type Store interface {
	TellStore
	WorkoutStore
}

// Options are the trusted integration seams. Store is required for inbox and
// receipt persistence; Transport is required for phone reads and write-back;
// Delivery and Tasks connect to the host's normal conversation and task
// pipelines. Nil seams fail closed rather than pretending success.
type Options struct {
	Store        Store
	TellStore    TellStore
	WorkoutStore WorkoutStore
	Transport    DeviceTransport
	Delivery     TellDelivery
	Tasks        WorkoutTaskPort
	Clock        healthapi.Clock
	Locale       string

	// InstallationID and SpaceID pin verified callers. When InstallationID is
	// empty any verified installation accepted by the host adapter is allowed;
	// SpaceID defaults to the canonical Health space.
	InstallationID string
	SpaceID        string

	// DeviceID is the durable explicit phone binding. When empty, a page
	// selection is kept in this process until restart; reads without one fail
	// with AvailabilityNoDevice instead of choosing another phone.
	DeviceID string

	// UserTimezone is used only when a workout report has no record zone.
	UserTimezone string
}

// Devices implements the Health devices area.
type Devices struct {
	transport DeviceTransport
	tells     *HealthTell
	workouts  *Workouts
	clock     healthapi.Clock
	locale    string
	spaceID   string

	mu             sync.RWMutex
	selectedDevice string
}

var (
	_ healthapi.StatusProvider = (*Devices)(nil)
	_ healthapi.WritePage      = (*Devices)(nil)
)

// New constructs the devices feature without starting goroutines, contacting
// a phone or changing any permission.
func New(options Options) (*Devices, error) {
	clock := options.Clock
	if clock == nil {
		clock = healthapi.SystemClock{}
	}
	spaceID := strings.TrimSpace(options.SpaceID)
	if spaceID == "" {
		spaceID = HealthSpaceID
	}
	tellStore := options.TellStore
	if tellStore == nil {
		tellStore = options.Store
	}
	workoutStore := options.WorkoutStore
	if workoutStore == nil {
		workoutStore = options.Store
	}
	workouts, err := NewWorkouts(workoutStore, options.Tasks, clock, options.UserTimezone)
	if err != nil {
		return nil, err
	}
	tells := NewHealthTell(tellStore, options.Delivery, clock)
	tells.bind(spaceID, options.InstallationID)
	return &Devices{
		transport:      options.Transport,
		tells:          tells,
		workouts:       workouts,
		clock:          clock,
		locale:         normalizeLocale(options.Locale),
		spaceID:        spaceID,
		selectedDevice: strings.TrimSpace(options.DeviceID),
	}, nil
}

// NewFeature is the healthapi.Registry registration helper.
func NewFeature(options Options) (healthapi.Feature, error) {
	service, err := New(options)
	if err != nil {
		return healthapi.Feature{}, err
	}
	return service.Feature(), nil
}

// Feature returns the registrable devices area.
func (d *Devices) Feature() healthapi.Feature {
	return healthapi.Feature{Area: healthapi.AreaDevices, Page: d, Status: d}
}

// TellInbox exposes receive/deliver/execute orchestration.
func (d *Devices) TellInbox() *HealthTell { return d.tells }

// WorkoutReceipts exposes workout submission and reconciliation.
func (d *Devices) WorkoutReceipts() *Workouts { return d.workouts }

func (d *Devices) now() time.Time { return d.clock.Now().UTC() }

func (d *Devices) checkCaller(caller VerifiedCaller) error {
	return caller.check(d.spaceID, d.tells.installationID)
}

// SelectedDevice returns the explicit routing binding, never an implicit
// fallback chosen from the paired list.
func (d *Devices) SelectedDevice() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.selectedDevice
}

// SelectDevice explicitly changes the phone binding after the owner's page
// action. Access is checked here as well as in Action, so a direct caller
// cannot bypass CapabilityDeviceWrite. The device may be offline; selecting it
// only changes which availability state is shown and never starts a read.
func (d *Devices) SelectDevice(ctx context.Context, access healthapi.Access, deviceID string) (Device, error) {
	if access == nil || !access.Allows(healthapi.CapabilityDeviceWrite) {
		return Device{}, ErrWriteDenied
	}
	if !validRoutingValue(deviceID, 128) || d.transport == nil {
		return Device{}, ErrInvalidQuery
	}
	devices, err := d.transport.ListDevices(ctx)
	if err != nil {
		return Device{}, err
	}
	for _, device := range devices {
		if device.ID == deviceID {
			d.mu.Lock()
			d.selectedDevice = deviceID
			d.mu.Unlock()
			return device, nil
		}
	}
	return Device{}, ErrDeviceNotFound
}

// DeviceOverview is the explicit availability state plus the paired devices.
// It contains routing IDs for action values; HomeStatus and the localized
// status text never render them.
type DeviceOverview struct {
	SelectedID   string
	Availability Availability
	Permission   Permission
	Online       bool
	Devices      []Device
	SnapshotAt   time.Time
}

// Overview lists paired phones and classifies the selected one. With no
// selection it reports AvailabilityNoDevice and does not choose the first.
func (d *Devices) Overview(ctx context.Context) (DeviceOverview, error) {
	overview := DeviceOverview{SelectedID: d.SelectedDevice(), SnapshotAt: d.now()}
	if d.transport == nil {
		overview.Availability = AvailabilityUnknown
		return overview, nil
	}
	devices, err := d.transport.ListDevices(ctx)
	if err != nil {
		return DeviceOverview{}, err
	}
	overview.Devices = devices
	if overview.SelectedID == "" {
		overview.Availability = AvailabilityNoDevice
		return overview, nil
	}
	for _, device := range devices {
		if device.ID != overview.SelectedID {
			continue
		}
		overview.Availability = device.Availability()
		overview.Permission = device.Permission
		overview.Online = device.Online
		if !device.SnapshotAt.IsZero() {
			overview.SnapshotAt = device.SnapshotAt
		}
		return overview, nil
	}
	overview.Availability = AvailabilityUnpaired
	return overview, nil
}

func (d *Devices) prepareRead(ctx context.Context, q Query) (Query, Device, error) {
	normalized, err := normalizeQuery(q, d.now())
	if err != nil {
		return Query{}, Device{}, err
	}
	if d.transport == nil {
		return Query{}, Device{}, &UnavailableError{Availability: AvailabilityUnknown}
	}
	devices, err := d.transport.ListDevices(ctx)
	if err != nil {
		return Query{}, Device{}, err
	}
	selected := d.SelectedDevice()
	target := normalized.DeviceID
	switch {
	case target == "" && selected != "":
		target = selected
	case target == "":
		return Query{}, Device{}, &UnavailableError{Availability: AvailabilityNoDevice}
	case selected != "" && target != selected:
		return Query{}, Device{}, ErrDeviceMismatch
	}
	for _, device := range devices {
		if device.ID != target {
			continue
		}
		if state := device.Availability(); !state.Ready() {
			return Query{}, Device{}, &UnavailableError{DeviceID: target, Availability: state}
		}
		normalized.DeviceID = target
		return normalized, device, nil
	}
	return Query{}, Device{}, &UnavailableError{DeviceID: target, Availability: AvailabilityUnpaired}
}

func checkPageSize[T any](page Page[T], limit int) error {
	if len(page.Items) > limit {
		return ErrUnavailable
	}
	return nil
}

func finishPage[T any](page Page[T], q Query, now time.Time) Page[T] {
	page.Version = ProtocolVersion
	page.DeviceID = q.DeviceID
	page.Availability = AvailabilityReady
	page.Start, page.End = q.Start, q.End
	if page.SnapshotAt.IsZero() {
		page.SnapshotAt = now
	}
	if page.Items == nil {
		page.Items = []T{}
	}
	return page
}

// Summaries reads bounded aggregate summaries from the selected phone.
func (d *Devices) Summaries(ctx context.Context, q Query) (Page[Summary], error) {
	prepared, _, err := d.prepareRead(ctx, q)
	if err != nil {
		return Page[Summary]{}, err
	}
	page, err := d.transport.ReadSummaries(ctx, prepared)
	if err != nil {
		return Page[Summary]{}, relayReadError(prepared.DeviceID, err)
	}
	if err := checkPageSize(page, prepared.Limit); err != nil {
		return Page[Summary]{}, err
	}
	return finishPage(page, prepared, d.now()), nil
}

// Records reads one bounded page of typed records.
func (d *Devices) Records(ctx context.Context, q Query) (Page[Record], error) {
	prepared, _, err := d.prepareRead(ctx, q)
	if err != nil {
		return Page[Record]{}, err
	}
	page, err := d.transport.ReadRecords(ctx, prepared)
	if err != nil {
		return Page[Record]{}, relayReadError(prepared.DeviceID, err)
	}
	if err := checkPageSize(page, prepared.Limit); err != nil {
		return Page[Record]{}, err
	}
	return finishPage(page, prepared, d.now()), nil
}

// Changes reads one bounded incremental-change page.
func (d *Devices) Changes(ctx context.Context, q Query) (Page[Change], error) {
	prepared, _, err := d.prepareRead(ctx, q)
	if err != nil {
		return Page[Change]{}, err
	}
	page, err := d.transport.ReadChanges(ctx, prepared)
	if err != nil {
		return Page[Change]{}, relayReadError(prepared.DeviceID, err)
	}
	if err := checkPageSize(page, prepared.Limit); err != nil {
		return Page[Change]{}, err
	}
	return finishPage(page, prepared, d.now()), nil
}

// DeviceWorkouts reads workout reports from the phone. Workout task receipts
// are available through WorkoutReceipts.
func (d *Devices) DeviceWorkouts(ctx context.Context, q Query) (Page[WorkoutReport], error) {
	prepared, _, err := d.prepareRead(ctx, q)
	if err != nil {
		return Page[WorkoutReport]{}, err
	}
	page, err := d.transport.ReadWorkouts(ctx, prepared)
	if err != nil {
		return Page[WorkoutReport]{}, relayReadError(prepared.DeviceID, err)
	}
	if err := checkPageSize(page, prepared.Limit); err != nil {
		return Page[WorkoutReport]{}, err
	}
	return finishPage(page, prepared, d.now()), nil
}

// WriteSamples performs one explicitly consented, extension-originated
// write-back. Both CapabilityDeviceWrite and a non-empty system consent are
// required; no request can claim another source.
func (d *Devices) WriteSamples(ctx context.Context, access healthapi.Access, req WriteRequest) (WriteReceipt, error) {
	if access == nil || !access.Allows(healthapi.CapabilityDeviceWrite) {
		return WriteReceipt{}, ErrWriteDenied
	}
	if err := validateWriteRequest(req, d.now()); err != nil {
		return WriteReceipt{}, err
	}
	prepared, device, err := d.prepareRead(ctx, Query{DeviceID: req.DeviceID, Limit: 1})
	if err != nil {
		return WriteReceipt{}, err
	}
	if !deviceAllowsWrite(device, req.Samples) {
		return WriteReceipt{}, ErrWriteDenied
	}
	req.DeviceID = prepared.DeviceID
	req.Origin = WriteOrigin
	return d.transport.WriteSamples(ctx, req)
}

func deviceAllowsWrite(device Device, samples []WriteSample) bool {
	if len(device.Types) == 0 {
		// Older bridges may omit the per-type list; the system consent and the
		// relay's exact route remain authoritative.
		return true
	}
	for _, sample := range samples {
		allowed := false
		for _, support := range device.Types {
			if support.Type == sample.Type && support.Write {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}

func relayReadError(deviceID string, err error) error {
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) {
		return err
	}
	switch {
	case errors.Is(err, ErrOffline):
		return &UnavailableError{DeviceID: deviceID, Availability: AvailabilityOffline}
	case errors.Is(err, ErrPermission):
		return &UnavailableError{DeviceID: deviceID, Availability: AvailabilityPermissionDenied}
	case errors.Is(err, ErrUnsupported):
		return &UnavailableError{DeviceID: deviceID, Availability: AvailabilityUnsupported}
	default:
		return err
	}
}

// HealthStatus returns only a device availability state, aggregate lifecycle
// counts and a workout receipt count. It never includes raw samples, tell
// text, notes, device IDs/names, paths or credentials.
func (d *Devices) HealthStatus(ctx context.Context, req healthapi.StatusRequest) (healthapi.Status, error) {
	counts, err := d.tells.Counts(ctx)
	if err != nil {
		return healthapi.Status{}, err
	}
	receipts, err := d.workouts.List(ctx, WorkoutReceiptQuery{Limit: 1})
	if err != nil {
		return healthapi.Status{}, err
	}
	lang := d.language(req.Locale)
	overview, err := d.Overview(ctx)
	if err != nil {
		return healthapi.Status{Ready: false, Detail: tr(lang, "status.unavailable")}, nil
	}
	if !overview.Availability.Ready() {
		return healthapi.Status{
			Ready:  false,
			Detail: tr(lang, "availability."+string(overview.Availability)),
		}, nil
	}
	return healthapi.Status{
		Ready: true,
		Value: tr(lang, "status.ready"),
		Detail: tr(lang, "status.detail",
			"received", counts.Received,
			"delivered", counts.Delivered,
			"executed", counts.Executed,
			"workouts", receipts.Total,
		),
	}, nil
}
