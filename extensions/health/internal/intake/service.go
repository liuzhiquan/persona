package intake

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// Options are the integration-owned seams. Store is required for real data; a
// nil store makes the feature render a safe unavailable state and rejects all
// mutations rather than inventing local state. Notifier and LegacyWater are
// optional so status and read-only pages can be wired before those hosts.
type Options struct {
	Store        Store
	Notifier     ReminderNotifier
	LegacyWater  LegacyWater
	Clock        healthapi.Clock
	Location     *time.Location
	Locale       string
	DefaultItems []ItemID
}

// Intake is one Health intake feature. It implements healthapi.Page,
// healthapi.WritePage and healthapi.StatusProvider.
type Intake struct {
	store        Store
	notifier     ReminderNotifier
	legacy       LegacyWater
	clock        healthapi.Clock
	location     *time.Location
	locale       string
	defaultItems []ItemID

	commandMu sync.Mutex
	sendMu    sync.Mutex
	wake      chan struct{}
	runOnce   sync.Once
}

var (
	_ healthapi.StatusProvider = (*Intake)(nil)
	_ healthapi.WritePage      = (*Intake)(nil)
)

// New constructs an intake slice. It does not start a goroutine, read legacy
// storage or register host capabilities.
func New(options Options) (*Intake, error) {
	clock := options.Clock
	if clock == nil {
		clock = healthapi.SystemClock{}
	}
	location := options.Location
	if location == nil {
		location = time.Local
	}
	defaults := options.DefaultItems
	if defaults == nil {
		defaults = DefaultItemIDs()
	} else if err := validateRequestedItems(defaults); err != nil {
		return nil, err
	}
	locale := normalizeLocale(options.Locale)
	if locale == "" {
		locale = "zh-Hans"
	}
	return &Intake{
		store:        options.Store,
		notifier:     options.Notifier,
		legacy:       options.LegacyWater,
		clock:        clock,
		location:     locationOrUTC(location),
		locale:       locale,
		defaultItems: cloneIDs(defaults),
		wake:         make(chan struct{}, 1),
	}, nil
}

// NewFeature is the registration helper for healthapi.Registry.
func NewFeature(options Options) (healthapi.Feature, error) {
	feature, err := New(options)
	if err != nil {
		return healthapi.Feature{}, err
	}
	return feature.Feature(), nil
}

// Feature returns the registrable intake area.
func (in *Intake) Feature() healthapi.Feature {
	return healthapi.Feature{Area: healthapi.AreaIntake, Page: in, Status: in}
}

// HealthStatus returns only today's totals and goals. It never includes entry
// IDs, notes, timestamps, source paths or device identifiers.
func (in *Intake) HealthStatus(ctx context.Context, req healthapi.StatusRequest) (healthapi.Status, error) {
	if in.store == nil {
		return healthapi.Status{}, ErrUnavailable
	}
	now := req.Now
	if now.IsZero() {
		now = in.clock.Now()
	}
	dashboard, err := in.dashboard(ctx, now, in.location, 1)
	if err != nil {
		return healthapi.Status{}, err
	}
	lang := normalizeLocale(req.Locale)
	if lang == "" {
		lang = in.locale
	}
	return healthapi.Status{
		Ready:  true,
		Value:  tr(lang, "status.water", "today", dashboard.Water.Today.String(), "goal", dashboard.Water.Goal),
		Detail: tr(lang, "status.protein", "today", dashboard.Protein.Today.String(), "goal", dashboard.Protein.Goal),
	}, nil
}

// Settings returns the validated settings, falling back to defaults for an
// absent or corrupt record without writing the repair on a read.
func (in *Intake) Settings(ctx context.Context) (Settings, error) {
	return in.loadSettings(ctx)
}

func (in *Intake) loadSettings(ctx context.Context) (Settings, error) {
	if in.store == nil {
		return Settings{}, ErrUnavailable
	}
	settings, err := in.store.LoadSettings(ctx)
	if err != nil {
		return Settings{}, err
	}
	if settings.Validate() != nil {
		return DefaultSettings(), nil
	}
	return settings, nil
}

// SaveSettings validates and persists a complete settings record. Disabling
// reminders also removes any durable pending occurrence before returning.
func (in *Intake) SaveSettings(ctx context.Context, settings Settings) error {
	if settings.Validate() != nil {
		return ErrInvalidSettings
	}
	if in.store == nil {
		return ErrUnavailable
	}
	in.commandMu.Lock()
	defer in.commandMu.Unlock()
	in.sendMu.Lock()
	defer in.sendMu.Unlock()
	if err := in.store.SaveSettings(ctx, settings); err != nil {
		return err
	}
	if !settings.Water.Remind {
		if err := in.clearPendingReminder(ctx, ReasonNone); err != nil {
			return err
		}
	}
	in.wakeScheduler()
	return nil
}

// Log records one entry. An empty Operation is generated once; callers that
// retry an uncertain result must reuse the same Operation (and therefore ID).
func (in *Intake) Log(ctx context.Context, command AddEntry) (Entry, bool, error) {
	if in.store == nil {
		return Entry{}, false, ErrUnavailable
	}
	if command.Operation == "" && command.ID == "" {
		command.Operation = newOperationID()
	}
	if command.Operation != "" {
		if !validOperationID(command.Operation) {
			return Entry{}, false, ErrInvalidEntry
		}
		if command.ID == "" {
			command.ID = operationEntryID(command.Operation)
		}
	}
	if !validEntryID(command.ID) || !command.Kind.Valid() || !command.Amount.ValidFor(command.Kind) {
		return Entry{}, false, ErrInvalidEntry
	}
	if len(command.Note) > 4096 || strings.ContainsRune(command.Note, '\x00') {
		return Entry{}, false, ErrInvalidEntry
	}
	now := in.clock.Now()
	if command.At.IsZero() {
		command.At = now.In(in.location)
	}
	if command.Zone == "" {
		command.Zone = in.location.String()
	}

	in.commandMu.Lock()
	defer in.commandMu.Unlock()
	in.sendMu.Lock()
	defer in.sendMu.Unlock()

	saved, changed, err := in.store.AddEntry(ctx, command)
	if err != nil {
		return Entry{}, false, err
	}
	if saved.Kind == KindWater && saved.DeletedAt == nil {
		if err := in.noteWaterEntry(ctx, saved, changed); err != nil {
			return saved, changed, err
		}
	}
	in.wakeScheduler()
	return saved, changed, nil
}

// Undo marks an entry once. A missing ID returns (nil, false, nil); a repeated
// undo returns the same tombstone and false without advancing its sequence.
func (in *Intake) Undo(ctx context.Context, id EntryID) (*Entry, bool, error) {
	if !validEntryID(id) {
		return nil, false, ErrInvalidEntry
	}
	if in.store == nil {
		return nil, false, ErrUnavailable
	}
	in.commandMu.Lock()
	defer in.commandMu.Unlock()
	in.sendMu.Lock()
	defer in.sendMu.Unlock()
	saved, changed, err := in.store.UndoEntry(ctx, id)
	if err != nil {
		return nil, false, err
	}
	in.wakeScheduler()
	return saved, changed, nil
}

// Dashboard returns a bounded local-calendar view for the owner location.
func (in *Intake) Dashboard(ctx context.Context, days int) (Dashboard, error) {
	return in.DashboardAt(ctx, in.clock.Now(), in.location, days)
}

// DashboardAt is the deterministic time-zone-aware form used by tests and the
// page request's client time zone.
func (in *Intake) DashboardAt(ctx context.Context, now time.Time, loc *time.Location, days int) (Dashboard, error) {
	if days < 1 || days > 366 {
		return Dashboard{}, ErrInvalidEntry
	}
	return in.dashboard(ctx, now, loc, days)
}

func (in *Intake) dashboard(ctx context.Context, now time.Time, loc *time.Location, days int) (Dashboard, error) {
	if in.store == nil {
		return Dashboard{}, ErrUnavailable
	}
	settings, err := in.loadSettings(ctx)
	if err != nil {
		return Dashboard{}, err
	}
	from, until := dayRange(now, loc, days)
	entries, err := in.store.EntriesBetween(ctx, from, until)
	if err != nil {
		return Dashboard{}, err
	}
	return summarize(entries, settings, now, loc, days), nil
}

func (in *Intake) locationFor(req *ext.UIRequest) *time.Location {
	if req != nil && req.TZ != "" {
		if loc, err := time.LoadLocation(req.TZ); err == nil {
			return loc
		}
	}
	return in.location
}

func (in *Intake) wakeScheduler() {
	select {
	case in.wake <- struct{}{}:
	default:
	}
}

func cloneIDs(ids []ItemID) []ItemID {
	if ids == nil {
		return nil
	}
	out := make([]ItemID, len(ids))
	copy(out, ids)
	return out
}

func normalizeLocale(value string) string {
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
