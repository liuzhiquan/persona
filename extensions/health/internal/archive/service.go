package archive

import (
	"context"
	"time"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// Options are the integration-owned seams. Store is required for data; a nil
// store makes the page render a safe unavailable state and rejects writes.
// Settings may be supplied separately; when Store also implements
// SettingsStore it is used automatically. Without either, the archive reads as
// permanently off and cannot be enabled through this package.
type Options struct {
	Store    Store
	Settings SettingsStore
	Clock    healthapi.Clock
	Locale   string
}

// Archive implements the archive area: batch submission and queries, home
// status, a full page and the private write gate.
type Archive struct {
	store    Store
	settings SettingsStore
	clock    healthapi.Clock
	locale   string
}

var (
	_ healthapi.StatusProvider = (*Archive)(nil)
	_ healthapi.WritePage      = (*Archive)(nil)
)

// New constructs an archive feature. It starts no goroutine, performs no host
// call and never enables archiving.
func New(options Options) (*Archive, error) {
	clock := options.Clock
	if clock == nil {
		clock = healthapi.SystemClock{}
	}
	settings := options.Settings
	if settings == nil {
		settings, _ = options.Store.(SettingsStore)
	}
	return &Archive{
		store:    options.Store,
		settings: settings,
		clock:    clock,
		locale:   normalizeLocale(options.Locale),
	}, nil
}

// NewFeature is the registration helper for healthapi.Registry.
func NewFeature(options Options) (healthapi.Feature, error) {
	archive, err := New(options)
	if err != nil {
		return healthapi.Feature{}, err
	}
	return archive.Feature(), nil
}

// Feature returns the registrable archive area.
func (a *Archive) Feature() healthapi.Feature {
	return healthapi.Feature{Area: healthapi.AreaArchive, Page: a, Status: a}
}

func (a *Archive) now() time.Time { return a.clock.Now().UTC() }

// SubmitBatch validates a batch, checks the owner's explicit switch and commits
// it. A missing settings port fails closed rather than enabling the archive.
func (a *Archive) SubmitBatch(ctx context.Context, batch Batch) (Result, error) {
	now := a.now()
	if err := ValidateBatch(batch, now); err != nil {
		return Result{}, err
	}
	return a.submitValidated(ctx, batch, now)
}

// SubmitPayload decodes and validates an upload body before submitting it.
func (a *Archive) SubmitPayload(ctx context.Context, body []byte, contentEncoding string) (Result, error) {
	now := a.now()
	batch, err := ParseBatch(body, contentEncoding, now)
	if err != nil {
		return Result{}, err
	}
	return a.submitValidated(ctx, batch, now)
}

func (a *Archive) submitValidated(ctx context.Context, batch Batch, now time.Time) (Result, error) {
	if a.store == nil {
		return Result{}, ErrUnavailable
	}
	if a.settings == nil {
		return Result{}, ErrDisabled
	}
	settings, err := a.settings.ArchiveSettings(ctx)
	if err != nil {
		return Result{}, err
	}
	if !settings.Enabled {
		return Result{}, ErrDisabled
	}
	return a.store.CommitBatch(ctx, batch, now)
}

// Batch returns a retained receipt. Unknown and expired receipts are both
// false, matching the 30-day retry window.
func (a *Archive) Batch(ctx context.Context, id BatchID) (BatchStatus, bool, error) {
	if !ValidBatchID(string(id)) {
		return BatchStatus{}, false, ErrInvalidQuery
	}
	if a.store == nil {
		return BatchStatus{}, false, ErrUnavailable
	}
	status, ok, err := a.store.BatchReceipt(ctx, id)
	if err != nil || !ok {
		return status, ok, err
	}
	cutoff := a.now().AddDate(0, 0, -ReceiptDays)
	if status.ReceivedAt.Time().Before(cutoff) {
		return BatchStatus{}, false, nil
	}
	return status, true, nil
}

// Changes returns a page of the incremental change feed.
func (a *Archive) Changes(ctx context.Context, after Seq, limit int, types []SampleType) (ChangePage, error) {
	if a.store == nil {
		return ChangePage{}, ErrUnavailable
	}
	return a.store.Changes(ctx, after, limit, types)
}

// Samples returns a page of one type's stored samples.
func (a *Archive) Samples(ctx context.Context, query SampleQuery) (SamplePage, error) {
	if a.store == nil {
		return SamplePage{}, ErrUnavailable
	}
	return a.store.Samples(ctx, query)
}

// Status combines aggregate archive totals with the owner's switch. It never
// includes raw samples, stream IDs, device identifiers, paths or credentials.
func (a *Archive) Status(ctx context.Context) (Status, error) {
	if a.store == nil {
		return Status{}, ErrUnavailable
	}
	status, err := a.store.ArchiveStatus(ctx)
	if err != nil {
		return Status{}, err
	}
	if a.settings != nil {
		settings, err := a.settings.ArchiveSettings(ctx)
		if err != nil {
			return Status{}, err
		}
		status.Enabled, status.Revision = settings.Enabled, settings.Revision
	}
	return status, nil
}

// SetEnabled changes the owner's switch at the revision the caller read. Only
// an explicit owner action should call this; nothing in the package invokes it
// during construction, rendering or upload.
func (a *Archive) SetEnabled(ctx context.Context, expectedRevision int64, enabled bool) (Settings, error) {
	if a.settings == nil {
		return Settings{}, ErrUnavailable
	}
	if expectedRevision < 0 {
		return Settings{}, ErrInvalidQuery
	}
	return a.settings.CompareAndSetArchiveSettings(ctx, expectedRevision, enabled)
}
