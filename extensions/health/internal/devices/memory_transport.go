package devices

import (
	"context"
	"sync"
	"time"
)

// MemoryTransport is a concurrency-safe reference DeviceTransport for tests
// and differential page checks. It applies simple type/time filters and
// offset pagination; it never selects another device on a miss.
type MemoryTransport struct {
	mu sync.Mutex

	devices   []Device
	summaries []Summary
	records   []Record
	changes   []Change
	workouts  []WorkoutReport
	writes    []WriteRequest
}

var _ DeviceTransport = (*MemoryTransport)(nil)

// NewMemoryTransport returns a relay backed by the supplied device descriptions.
func NewMemoryTransport(devices ...Device) *MemoryTransport {
	return &MemoryTransport{devices: cloneDevices(devices)}
}

// SetDevices replaces the paired-phone descriptions.
func (m *MemoryTransport) SetDevices(devices []Device) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.devices = cloneDevices(devices)
}

// AddSummaries appends aggregate fixtures.
func (m *MemoryTransport) AddSummaries(items ...Summary) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.summaries = append(m.summaries, items...)
}

// AddRecords appends typed record fixtures.
func (m *MemoryTransport) AddRecords(items ...Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records = append(m.records, items...)
}

// AddChanges appends change fixtures.
func (m *MemoryTransport) AddChanges(items ...Change) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changes = append(m.changes, items...)
}

// AddWorkouts appends workout-report fixtures.
func (m *MemoryTransport) AddWorkouts(items ...WorkoutReport) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.workouts = append(m.workouts, items...)
}

// WriteRequests returns a copy of the explicit write-back requests observed.
func (m *MemoryTransport) WriteRequests() []WriteRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]WriteRequest(nil), m.writes...)
}

// ListDevices implements DeviceTransport.
func (m *MemoryTransport) ListDevices(ctx context.Context) ([]Device, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneDevices(m.devices), nil
}

// ReadSummaries implements DeviceTransport.
func (m *MemoryTransport) ReadSummaries(ctx context.Context, q Query) (Page[Summary], error) {
	if err := contextErr(ctx); err != nil {
		return Page[Summary]{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	filtered := make([]Summary, 0, len(m.summaries))
	for _, item := range m.summaries {
		if queryAllowsType(q, item.Type) && !item.Start.Before(q.Start) && item.Start.Before(q.End) {
			filtered = append(filtered, item)
		}
	}
	start, end, next, hasMore, err := pageBounds(len(filtered), q.Limit, q.Cursor)
	if err != nil {
		return Page[Summary]{}, err
	}
	items := append([]Summary(nil), filtered[start:end]...)
	return Page[Summary]{
		Version: ProtocolVersion, DeviceID: q.DeviceID, Availability: AvailabilityReady,
		Items: items, NextCursor: next, HasMore: hasMore, Source: "memory", SnapshotAt: time.Now().UTC(),
	}, nil
}

// ReadRecords implements DeviceTransport.
func (m *MemoryTransport) ReadRecords(ctx context.Context, q Query) (Page[Record], error) {
	if err := contextErr(ctx); err != nil {
		return Page[Record]{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	filtered := make([]Record, 0, len(m.records))
	for _, item := range m.records {
		if item.DeviceID != "" && q.DeviceID != "" && item.DeviceID != q.DeviceID {
			continue
		}
		if queryAllowsType(q, item.Type) && !item.Start.Before(q.Start) && item.Start.Before(q.End) {
			filtered = append(filtered, item)
		}
	}
	start, end, next, hasMore, err := pageBounds(len(filtered), q.Limit, q.Cursor)
	if err != nil {
		return Page[Record]{}, err
	}
	items := append([]Record(nil), filtered[start:end]...)
	return Page[Record]{
		Version: ProtocolVersion, DeviceID: q.DeviceID, Availability: AvailabilityReady,
		Items: items, NextCursor: next, HasMore: hasMore, Source: "memory", SnapshotAt: time.Now().UTC(),
	}, nil
}

// ReadChanges implements DeviceTransport.
func (m *MemoryTransport) ReadChanges(ctx context.Context, q Query) (Page[Change], error) {
	if err := contextErr(ctx); err != nil {
		return Page[Change]{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	filtered := make([]Change, 0, len(m.changes))
	for _, item := range m.changes {
		if queryAllowsType(q, item.Record.Type) && !item.ChangedAt.Before(q.Start) && item.ChangedAt.Before(q.End) {
			filtered = append(filtered, item)
		}
	}
	start, end, next, hasMore, err := pageBounds(len(filtered), q.Limit, q.Cursor)
	if err != nil {
		return Page[Change]{}, err
	}
	items := append([]Change(nil), filtered[start:end]...)
	return Page[Change]{
		Version: ProtocolVersion, DeviceID: q.DeviceID, Availability: AvailabilityReady,
		Items: items, NextCursor: next, HasMore: hasMore, Source: "memory", SnapshotAt: time.Now().UTC(),
	}, nil
}

// ReadWorkouts implements DeviceTransport.
func (m *MemoryTransport) ReadWorkouts(ctx context.Context, q Query) (Page[WorkoutReport], error) {
	if err := contextErr(ctx); err != nil {
		return Page[WorkoutReport]{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	filtered := make([]WorkoutReport, 0, len(m.workouts))
	for _, item := range m.workouts {
		if !item.Start.Before(q.Start) && item.Start.Before(q.End) {
			filtered = append(filtered, item)
		}
	}
	start, end, next, hasMore, err := pageBounds(len(filtered), q.Limit, q.Cursor)
	if err != nil {
		return Page[WorkoutReport]{}, err
	}
	items := append([]WorkoutReport(nil), filtered[start:end]...)
	return Page[WorkoutReport]{
		Version: ProtocolVersion, DeviceID: q.DeviceID, Availability: AvailabilityReady,
		Items: items, NextCursor: next, HasMore: hasMore, Source: "memory", SnapshotAt: time.Now().UTC(),
	}, nil
}

// WriteSamples records an explicitly authorized write-back request.
func (m *MemoryTransport) WriteSamples(ctx context.Context, req WriteRequest) (WriteReceipt, error) {
	if err := contextErr(ctx); err != nil {
		return WriteReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes = append(m.writes, req)
	return WriteReceipt{RequestID: req.RequestID, Accepted: true, Applied: len(req.Samples), SnapshotAt: time.Now().UTC()}, nil
}

func queryAllowsType(q Query, kind DataType) bool {
	if len(q.Types) == 0 {
		return true
	}
	for _, candidate := range q.Types {
		if candidate == kind {
			return true
		}
	}
	return false
}

func cloneDevices(devices []Device) []Device {
	out := make([]Device, len(devices))
	for i, device := range devices {
		out[i] = device
		out[i].ProtocolVersions = append([]int(nil), device.ProtocolVersions...)
		out[i].Types = append([]TypeSupport(nil), device.Types...)
	}
	return out
}
