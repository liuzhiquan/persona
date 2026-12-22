package archive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Store is the archive's persistence port. Implementations must commit each
// Batch atomically: sample state and sequence changes, stream progress/anchor
// and the batch receipt become visible together. CommitBatch assigns Seq in
// commit order and keeps the receipt for ReceiptDays. Query reads are
// snapshots: HighWater belongs to the same snapshot as the returned rows.
type Store interface {
	CommitBatch(ctx context.Context, batch Batch, now time.Time) (Result, error)
	BatchReceipt(ctx context.Context, id BatchID) (BatchStatus, bool, error)
	Changes(ctx context.Context, after Seq, limit int, types []SampleType) (ChangePage, error)
	Samples(ctx context.Context, query SampleQuery) (SamplePage, error)
	ArchiveStatus(ctx context.Context) (Status, error)
}

// SettingsStore owns the owner's explicit archive switch. Revision supports
// optimistic concurrency for the settings page.
type SettingsStore interface {
	ArchiveSettings(ctx context.Context) (Settings, error)
	CompareAndSetArchiveSettings(ctx context.Context, expectedRevision int64, enabled bool) (Settings, error)
}

type storedSample struct {
	sample Sample
	digest [32]byte
}

type progressKey struct {
	stream StreamID
	of     SampleType
}

// MemoryStore is the reference Store and SettingsStore. Its single lock makes
// sequence order equal commit order and gives every query one consistent
// snapshot. It is intended for tests and the first integration slice; a durable
// host adapter provides the same contract.
type MemoryStore struct {
	mu sync.RWMutex

	seq      Seq
	samples  map[SampleUUID]*storedSample
	batches  map[BatchID]BatchStatus
	streams  map[StreamID]StreamStatus
	progress map[progressKey]TypeProgress
	settings Settings
}

var _ Store = (*MemoryStore)(nil)
var _ SettingsStore = (*MemoryStore)(nil)

// NewMemoryStore returns an empty archive whose switch is off. It never enables
// itself.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		samples:  make(map[SampleUUID]*storedSample),
		batches:  make(map[BatchID]BatchStatus),
		streams:  make(map[StreamID]StreamStatus),
		progress: make(map[progressKey]TypeProgress),
	}
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// CommitBatch validates and atomically applies one batch. Invalid input is
// rejected before any state changes, so a failed batch consumes no sequence
// number and leaves no receipt.
func (m *MemoryStore) CommitBatch(ctx context.Context, batch Batch, now time.Time) (Result, error) {
	if err := contextErr(ctx); err != nil {
		return Result{}, err
	}
	now = now.UTC()
	if err := ValidateBatch(batch, now); err != nil {
		return Result{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := contextErr(ctx); err != nil {
		return Result{}, err
	}

	m.pruneReceiptsLocked(now)
	if prior, ok := m.batches[batch.Batch]; ok {
		result := prior.Result
		result.Duplicate = true
		return result, nil
	}

	result := Result{Batch: batch.Batch, Reconcile: ReconcileNone}
	m.ensureStreamLocked(batch.Stream, now)

	for i := range batch.Samples {
		m.applyUploadLocked(batch, &batch.Samples[i], now, &result)
	}
	for _, id := range batch.Deleted {
		m.applyDeletionLocked(batch, id, now, &result)
	}

	phase, complete := batch.Phase, Time{}
	if batch.Complete && batch.Phase == PhaseBackfill {
		result.Reconcile, result.Swept = m.reconcileLocked(batch.Of, batch.Stream.Install, batch.Generation, now)
		phase, complete = PhaseIncremental, At(now)
	}
	m.upsertProgressLocked(batch, phase, complete, result.Reconcile, now)

	result.SeqMax = m.seq
	storedResult := result
	storedResult.Duplicate = false
	m.batches[batch.Batch] = BatchStatus{
		Result:     storedResult,
		Stream:     batch.Stream.Install,
		Of:         batch.Of,
		Trigger:    batch.Trigger,
		ReceivedAt: At(now),
	}
	return result, nil
}

func (m *MemoryStore) pruneReceiptsLocked(now time.Time) {
	cutoff := now.AddDate(0, 0, -ReceiptDays)
	for id, receipt := range m.batches {
		if receipt.ReceivedAt.Time().Before(cutoff) {
			delete(m.batches, id)
		}
	}
}

func (m *MemoryStore) ensureStreamLocked(stream Stream, now time.Time) {
	status, ok := m.streams[stream.Install]
	if !ok {
		status = StreamStatus{
			Stream:    stream.Install,
			CreatedAt: At(now),
			Types:     []TypeProgress{},
		}
	}
	status.DeviceModel = stream.DeviceModel
	status.OSVersion = stream.OSVersion
	status.AppVersion = stream.AppVersion
	status.TimeZone = stream.TimeZone
	status.LastBatchAt = At(now)
	m.streams[stream.Install] = status
}

func (m *MemoryStore) nextSeqLocked() Seq {
	m.seq++
	return m.seq
}

func (m *MemoryStore) applyUploadLocked(batch Batch, upload *UploadSample, now time.Time, result *Result) {
	content := resolveContent(batch, upload)
	digest := content.digest()
	prior, exists := m.samples[upload.UUID]
	switch {
	case !exists:
		sample := content.sample()
		sample.UUID = upload.UUID
		sample.Seq = m.nextSeqLocked()
		sample.Revision = 1
		sample.Stream = batch.Stream.Install
		sample.Generation = batch.Generation
		sample.ReceivedAt = At(now)
		sample.Op = OpUpsert
		m.samples[upload.UUID] = &storedSample{sample: sample, digest: digest}
		result.Inserted++
	case prior.sample.Op == OpDelete && prior.sample.Reason == DeletedByHealthKit:
		// HealthKit never reuses a deleted UUID. Keep the tombstone and its last
		// state exactly as they were.
		result.Unchanged++
	case prior.sample.Op != OpDelete && prior.digest == digest:
		// The content is unchanged; only the observing round moves.
		prior.sample.Stream = batch.Stream.Install
		prior.sample.Generation = batch.Generation
		result.Unchanged++
	default:
		revived := prior.sample.Op == OpDelete
		sample := content.sample()
		sample.UUID = upload.UUID
		sample.Seq = m.nextSeqLocked()
		sample.Revision = prior.sample.Revision + 1
		sample.Stream = batch.Stream.Install
		sample.Generation = batch.Generation
		sample.ReceivedAt = At(now)
		sample.Op = OpUpsert
		m.samples[upload.UUID] = &storedSample{sample: sample, digest: digest}
		if revived {
			result.Revived++
		} else {
			result.Revised++
		}
	}
}

func (m *MemoryStore) applyDeletionLocked(batch Batch, id SampleUUID, now time.Time, result *Result) {
	prior, exists := m.samples[id]
	if !exists {
		m.samples[id] = &storedSample{sample: Sample{
			Seq:        m.nextSeqLocked(),
			Op:         OpDelete,
			UUID:       id,
			Revision:   1,
			Of:         batch.Of,
			Class:      batch.Class,
			Stream:     batch.Stream.Install,
			Generation: batch.Generation,
			ReceivedAt: At(now),
			DeletedAt:  At(now),
			Reason:     DeletedByHealthKit,
		}}
		result.Deleted++
		return
	}
	if prior.sample.Op == OpDelete && prior.sample.Reason == DeletedByHealthKit {
		// Repeating an observed HealthKit deletion is idempotent. A reconcile
		// tombstone still upgrades to the permanent reason and gets a new
		// change sequence, so a later upload cannot revive this UUID.
		return
	}
	prior.sample.Seq = m.nextSeqLocked()
	prior.sample.ReceivedAt = At(now)
	prior.sample.DeletedAt = At(now)
	prior.sample.Reason = DeletedByHealthKit
	prior.sample.Op = OpDelete
	result.Deleted++
}

func (m *MemoryStore) reconcileLocked(of SampleType, stream StreamID, generation int, now time.Time) (Reconcile, int) {
	var round, live int64
	for _, row := range m.samples {
		if row.sample.Of != of || row.sample.Op == OpDelete {
			continue
		}
		live++
		if row.sample.Stream == stream && row.sample.Generation == generation {
			round++
		}
	}
	if !SweepAllowed(round, live) {
		return ReconcileHeld, 0
	}

	ids := make([]SampleUUID, 0)
	for id, row := range m.samples {
		if row.sample.Of == of && row.sample.Op != OpDelete &&
			!(row.sample.Stream == stream && row.sample.Generation == generation) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		row := m.samples[id]
		row.sample.Seq = m.nextSeqLocked()
		row.sample.ReceivedAt = At(now)
		row.sample.DeletedAt = At(now)
		row.sample.Reason = DeletedByReconcile
		row.sample.Op = OpDelete
	}
	return ReconcileSwept, len(ids)
}

func (m *MemoryStore) upsertProgressLocked(batch Batch, phase Phase, complete Time, reconcile Reconcile, now time.Time) {
	key := progressKey{stream: batch.Stream.Install, of: batch.Of}
	prior, exists := m.progress[key]
	oldGeneration := 0
	if exists {
		oldGeneration = prior.Generation
	}
	changedGeneration := !exists || oldGeneration != batch.Generation

	progress := prior
	progress.Of = batch.Of
	progress.Class = batch.Class
	progress.Phase = phase
	progress.Generation = batch.Generation
	if batch.Anchor != "" {
		progress.Anchor = batch.Anchor
	}
	if changedGeneration {
		progress.Samples = int64(len(batch.Samples))
		progress.CompleteAt = Time{}
		progress.Reconcile = ReconcileNone
	} else {
		progress.Samples += int64(len(batch.Samples))
	}
	if !complete.IsZero() {
		progress.CompleteAt = complete
	}
	if reconcile != ReconcileNone {
		progress.Reconcile = reconcile
	}
	progress.LastBatchAt = At(now)
	m.progress[key] = progress
}

// BatchReceipt returns a retained batch answer. Expiry relative to the caller's
// clock is applied by Service.Batch; commits also prune expired receipts.
func (m *MemoryStore) BatchReceipt(ctx context.Context, id BatchID) (BatchStatus, bool, error) {
	if err := contextErr(ctx); err != nil {
		return BatchStatus{}, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	receipt, ok := m.batches[id]
	return cloneBatchStatus(receipt), ok, nil
}

// Changes returns current row states whose sequence is after cursor and at or
// below the snapshot high water, in sequence order.
func (m *MemoryStore) Changes(ctx context.Context, after Seq, limit int, types []SampleType) (ChangePage, error) {
	if err := contextErr(ctx); err != nil {
		return ChangePage{}, err
	}
	if after < 0 {
		return ChangePage{}, fmt.Errorf("%w: after", ErrInvalidQuery)
	}
	limit, err := normalizeLimit(limit)
	if err != nil {
		return ChangePage{}, err
	}
	if err := validateTypeFilter(types); err != nil {
		return ChangePage{}, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	high := m.seq
	selected := make([]Sample, 0)
	for _, row := range m.samples {
		if row.sample.Seq <= after || row.sample.Seq > high {
			continue
		}
		if len(types) > 0 && !containsType(types, row.sample.Of) {
			continue
		}
		selected = append(selected, cloneSample(row.sample))
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Seq < selected[j].Seq })

	next := maxSeq(after, high)
	hasMore := len(selected) > limit
	if hasMore {
		selected = selected[:limit]
		next = selected[limit-1].Seq
	}
	return ChangePage{
		Changes:   selected,
		Next:      strconv.FormatInt(int64(next), 10),
		HasMore:   hasMore,
		HighWater: strconv.FormatInt(int64(high), 10),
	}, nil
}

func containsType(types []SampleType, of SampleType) bool {
	for _, candidate := range types {
		if candidate == of {
			return true
		}
	}
	return false
}

func maxSeq(a, b Seq) Seq {
	if a > b {
		return a
	}
	return b
}

// Samples returns one type's time-ordered rows using the keyset cursor.
func (m *MemoryStore) Samples(ctx context.Context, query SampleQuery) (SamplePage, error) {
	if err := contextErr(ctx); err != nil {
		return SamplePage{}, err
	}
	if !query.Of.Valid() {
		return SamplePage{}, fmt.Errorf("%w: type", ErrInvalidQuery)
	}
	limit, err := normalizeLimit(query.Limit)
	if err != nil {
		return SamplePage{}, err
	}
	if !query.From.IsZero() && !query.Until.IsZero() && !query.From.Before(query.Until) {
		return SamplePage{}, fmt.Errorf("%w: window", ErrInvalidQuery)
	}
	var afterAt time.Time
	var afterID SampleUUID
	if query.Cursor != "" {
		var ok bool
		afterAt, afterID, ok = ParseCursor(query.Cursor)
		if !ok {
			return SamplePage{}, ErrInvalidCursor
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	high := m.seq
	selected := make([]Sample, 0)
	for _, row := range m.samples {
		sample := row.sample
		if sample.Of != query.Of || sample.Start.IsZero() {
			continue
		}
		if !query.IncludeDeleted && sample.Op == OpDelete {
			continue
		}
		start := sample.Start.Time()
		if !query.From.IsZero() && start.Before(query.From) {
			continue
		}
		if !query.Until.IsZero() && !start.Before(query.Until) {
			continue
		}
		if query.Cursor != "" {
			if start.Before(afterAt) || start.Equal(afterAt) && string(sample.UUID) <= string(afterID) {
				continue
			}
		}
		selected = append(selected, cloneSample(sample))
	}
	sort.Slice(selected, func(i, j int) bool {
		left, right := selected[i].Start.Time(), selected[j].Start.Time()
		if !left.Equal(right) {
			return left.Before(right)
		}
		return selected[i].UUID < selected[j].UUID
	})

	page := SamplePage{Samples: selected, HighWater: strconv.FormatInt(int64(high), 10)}
	if len(selected) > limit {
		page.Samples = selected[:limit]
		page.HasMore = true
		last := page.Samples[limit-1]
		page.NextCursor = CursorAt(last.Start.Time(), last.UUID)
	}
	return page, nil
}

// ArchiveStatus returns aggregate totals and stream progress in a consistent
// snapshot. The Enabled and Revision fields are left to Service.Status, which
// combines them with the settings port.
func (m *MemoryStore) ArchiveStatus(ctx context.Context) (Status, error) {
	if err := contextErr(ctx); err != nil {
		return Status{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := Status{
		HighWater: strconv.FormatInt(int64(m.seq), 10),
		Types:     []TypeTotal{},
		Streams:   []StreamStatus{},
	}
	totals := make(map[SampleType]*TypeTotal)
	for _, row := range m.samples {
		sample := row.sample
		total, ok := totals[sample.Of]
		if !ok {
			total = &TypeTotal{Of: sample.Of}
			totals[sample.Of] = total
		}
		if string(sample.Class) > string(total.Class) {
			total.Class = sample.Class
		}
		if sample.Op == OpDelete {
			total.Deleted++
			out.Deleted++
			continue
		}
		total.Live++
		out.Live++
		if !sample.Start.IsZero() && (total.FirstStart.IsZero() || sample.Start.Time().Before(total.FirstStart.Time())) {
			total.FirstStart = sample.Start
		}
		if !sample.End.IsZero() && (total.LastEnd.IsZero() || sample.End.Time().After(total.LastEnd.Time())) {
			total.LastEnd = sample.End
		}
	}
	for _, total := range totals {
		out.Types = append(out.Types, *total)
	}
	sort.Slice(out.Types, func(i, j int) bool { return out.Types[i].Of < out.Types[j].Of })

	streams := make([]StreamStatus, 0, len(m.streams))
	for _, stream := range m.streams {
		stream.Types = []TypeProgress{}
		streams = append(streams, stream)
	}
	sort.Slice(streams, func(i, j int) bool {
		left, right := streams[i].CreatedAt.Time(), streams[j].CreatedAt.Time()
		if !left.Equal(right) {
			return left.Before(right)
		}
		return streams[i].Stream < streams[j].Stream
	})
	for i := range streams {
		for key, progress := range m.progress {
			if key.stream == streams[i].Stream {
				streams[i].Types = append(streams[i].Types, progress)
			}
		}
		sort.Slice(streams[i].Types, func(a, b int) bool {
			return streams[i].Types[a].Of < streams[i].Types[b].Of
		})
	}
	out.Streams = streams
	return out, nil
}

// ArchiveSettings returns the current switch. New stores start disabled.
func (m *MemoryStore) ArchiveSettings(ctx context.Context) (Settings, error) {
	if err := contextErr(ctx); err != nil {
		return Settings{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.settings, nil
}

// CompareAndSetArchiveSettings changes the switch only when expectedRevision
// matches. Turning it on is always an explicit owner action.
func (m *MemoryStore) CompareAndSetArchiveSettings(ctx context.Context, expectedRevision int64, enabled bool) (Settings, error) {
	if err := contextErr(ctx); err != nil {
		return Settings{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.Revision != expectedRevision {
		return m.settings, &RevisionConflict{Current: m.settings}
	}
	if m.settings.Enabled != enabled {
		m.settings.Enabled = enabled
		m.settings.Revision++
	}
	return m.settings, nil
}

type resolvedContent struct {
	Of           SampleType    `json:"t"`
	Class        Kind          `json:"k"`
	Start        Time          `json:"s"`
	End          Time          `json:"e"`
	TZ           string        `json:"z"`
	TZSource     TZSource      `json:"zs"`
	Value        *float64      `json:"v"`
	ValueLabel   string        `json:"vl"`
	Unit         string        `json:"u"`
	Source       Source        `json:"src"`
	Device       Device        `json:"dev"`
	Metadata     Metadata      `json:"m"`
	Extra        Extra         `json:"x"`
	Associations []Association `json:"a"`
}

func resolveContent(batch Batch, upload *UploadSample) resolvedContent {
	content := resolvedContent{
		Of: batch.Of, Class: batch.Class, Start: upload.Start, End: upload.End,
		TZ: upload.TZ, Value: upload.Value, ValueLabel: upload.ValueLabel, Unit: upload.Unit,
		Metadata: canonicalObject(upload.Metadata), Extra: canonicalObject(upload.Extra),
		Associations: upload.Associations,
	}
	switch {
	case upload.TZ != "":
		content.TZSource = TZFromSample
	case batch.Stream.TimeZone != "":
		content.TZ = batch.Stream.TimeZone
		content.TZSource = TZFromStream
	}
	if upload.Source != nil {
		content.Source = batch.Sources[*upload.Source]
	}
	if upload.Device != nil {
		content.Device = batch.Devices[*upload.Device]
	}
	return content
}

func (c resolvedContent) digest() [32]byte {
	raw, err := json.Marshal(c)
	if err != nil {
		// ValidateBatch has already checked every raw JSON object and finite
		// value, so this is unreachable for a committed batch.
		return [32]byte{}
	}
	return sha256.Sum256(raw)
}

func (c resolvedContent) sample() Sample {
	return Sample{
		Of: c.Of, Class: c.Class, Start: c.Start, End: c.End,
		TZ: c.TZ, TZSource: c.TZSource, Value: cloneFloat(c.Value),
		ValueLabel: c.ValueLabel, Unit: c.Unit,
		SourceBundle: c.Source.BundleID, SourceName: c.Source.Name, SourceVer: c.Source.Version,
		Device:       c.Device,
		Metadata:     append(Metadata(nil), c.Metadata...),
		Extra:        append(Extra(nil), c.Extra...),
		Associations: append([]Association(nil), c.Associations...),
	}
}

func cloneFloat(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneSample(sample Sample) Sample {
	sample.Value = cloneFloat(sample.Value)
	sample.Metadata = append(Metadata(nil), sample.Metadata...)
	sample.Extra = append(Extra(nil), sample.Extra...)
	sample.Associations = append([]Association(nil), sample.Associations...)
	return sample
}

func cloneBatchStatus(status BatchStatus) BatchStatus {
	return status
}
