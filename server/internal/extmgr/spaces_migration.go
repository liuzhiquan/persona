package extmgr

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extension"
)

// This one-time migration installs the product surface that used to be built
// in. It is deliberately based on persisted pre-cutover records, never on
// whether this binary happens to be running for the first time.
const (
	spacesMigrationID     = "space-conversations"
	spacesMigrationKey    = "spaces.extension_migration_v1"
	spacesBackfillKey     = "spaces.space_bindings_backfill_v1"
	spacesMigrationActor  = "Spaces upgrade"
	spacesMigrationNeeded = "needed"
	spacesTrackKind       = "space"
)

type spacesMigrationState struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type spacesMigrationStore interface {
	Tracks(context.Context) ([]db.Track, error)
}

type spacesBackfillStore interface {
	spacesMigrationStore
	BackfillUnboundTracksForKind(ctx context.Context, kind, boundExtension, boundInstallation string) (int64, error)
}

func (h *Manager) startSpacesMigration(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			done, err := h.migrateSpaces(ctx)
			if err != nil {
				h.logf("spaces migration: %v", err)
			}
			if done {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

var spacesMigrationRun sync.Map

// spaceBindingBackfillAllowed is the one-time upgrade's trust gate. Only the current, enabled official
// space-conversations installation with the spaces grant and active space kind may claim pre-binding rows.
func spaceBindingBackfillAllowed(p *extension.Extension, provenance extension.VerifiedProvenance) bool {
	if p == nil || p.Record.ID != spacesMigrationID || !p.Record.Enabled || p.Problem != "" ||
		p.Record.InstalledAt.IsZero() || p.Manifest == nil || provenance != extension.OfficialSigned() {
		return false
	}
	return slices.Contains(p.Record.Granted.Hub, extension.ScopeSpaces) &&
		slices.ContainsFunc(p.Manifest.TrackKinds(), func(item extension.TrackKindItem) bool { return item.ID == spacesTrackKind })
}

// backfillSpaceBindings settles the independent one-time marker. With no unbound legacy rows it settles immediately;
// otherwise it leaves the marker unset unless the verified official installation completes the conditional update.
// A later restart or migration pass can therefore retry, while a settled marker never rebinds a reinstallation.
func (h *Manager) backfillSpaceBindings(ctx context.Context) (bool, error) {
	var marker spacesMigrationState
	found, err := h.store.Setting(ctx, spacesBackfillKey, &marker)
	if err != nil {
		return false, err
	}
	if found && marker.Status == "done" {
		return true, nil
	}
	st, ok := h.store.(spacesMigrationStore)
	if !ok {
		return false, nil
	}
	tracks, err := st.Tracks(ctx)
	if err != nil {
		return false, err
	}
	unbound := false
	for _, t := range tracks {
		if (t.Kind == spacesTrackKind || t.Kind == "") && !t.Builtin && t.Slug != "health" && t.BoundExtension == "" && t.BoundInstallation == "" {
			unbound = true
			break
		}
	}
	if !unbound {
		return true, h.store.PutSetting(ctx, spacesBackfillKey, spacesMigrationState{Status: "done"})
	}
	p := h.extensions.reg.Get(spacesMigrationID)
	writer, canBackfill := st.(spacesBackfillStore)
	if !canBackfill || p == nil || !spaceBindingBackfillAllowed(p, h.verifiedProvenance(ctx, p.Record)) {
		return false, nil
	}
	n, err := writer.BackfillUnboundTracksForKind(ctx, spacesTrackKind, p.Record.ID,
		db.ExtensionInstallationScope(p.Record.StorageKey(), p.Record.InstalledAt))
	if err != nil {
		return false, err
	}
	if n > 0 {
		h.tracksChanged()
	}
	return true, h.store.PutSetting(ctx, spacesBackfillKey, spacesMigrationState{Status: "done"})
}

// migrateSpaces is one bounded step of the upgrade. An existing installation,
// including a disabled one, always wins over migration. An uninstalled fresh
// hub has no pre-cutover records and therefore never receives the extension.
func (h *Manager) migrateSpaces(ctx context.Context) (bool, error) {
	if h.store == nil || h.extensions == nil || h.extensions.reg == nil {
		return false, nil
	}
	backfilled, err := h.backfillSpaceBindings(ctx)
	if err != nil {
		return false, err
	}
	if p := h.extensions.reg.Get(spacesMigrationID); p != nil {
		if err := h.store.PutSetting(ctx, spacesMigrationKey, spacesMigrationState{Status: "present"}); err != nil {
			return false, err
		}
		return backfilled, nil
	}
	var state spacesMigrationState
	found, err := h.store.Setting(ctx, spacesMigrationKey, &state)
	if err != nil {
		return false, err
	}
	if found && (state.Status == "not_needed" || state.Status == "present") {
		return true, nil
	}
	st, ok := h.store.(spacesMigrationStore)
	if !ok {
		return false, nil
	}
	tracks, err := st.Tracks(ctx)
	if err != nil {
		return false, err
	}
	used := false
	for _, t := range tracks {
		if !t.Builtin && t.Slug != "health" {
			used = true
			break
		}
	}
	if !used {
		return true, h.store.PutSetting(ctx, spacesMigrationKey, spacesMigrationState{Status: "not_needed"})
	}
	_, loaded := spacesMigrationRun.LoadOrStore(h, struct{}{})
	if loaded {
		return false, nil
	}
	defer spacesMigrationRun.Delete(h)
	if err := h.installSpacesExtension(ctx); err != nil {
		_ = h.store.PutSetting(ctx, spacesMigrationKey, spacesMigrationState{Status: spacesMigrationNeeded, Error: err.Error()})
		return false, err
	}
	backfilled, err = h.backfillSpaceBindings(ctx)
	if err != nil {
		return false, err
	}
	if err := h.store.PutSetting(ctx, spacesMigrationKey, spacesMigrationState{Status: "present"}); err != nil {
		return false, err
	}
	return backfilled, nil
}

func (h *Manager) installSpacesExtension(ctx context.Context) error {
	return h.installSpacesOperation(ctx, h.startOp(opInstall, spacesMigrationID, spacesMigrationActor, h.contextLang(ctx), true))
}

func (h *Manager) installSpacesOperation(ctx context.Context, op *extOp) error {
	var installErr error
	defer func() {
		if installErr != nil {
			h.opFail(op, installErr)
		}
	}()
	if err := h.marketsLoad(ctx); err != nil {
		installErr = err
		return installErr
	}
	var official string
	for _, view := range h.marketViews() {
		if view.Official {
			official = view.ID
			break
		}
	}
	if official == "" {
		installErr = errors.New("the official extension market is not registered")
		return installErr
	}
	if _, err := h.marketRead(ctx, official); err != nil {
		// The market keeps its last verified catalog for an unavailable read.
		// A signature failure is never bypassed by this migration.
		if errors.Is(err, errMarketSignature) || errors.Is(err, extension.ErrCatalogUnverified) {
			installErr = err
			return installErr
		}
		h.logf("spaces migration: refreshing the official market: %v", err)
	}
	rec, entry, err := h.marketEntry(official, spacesMigrationID)
	if err != nil {
		installErr = err
		return installErr
	}
	if !extension.IsOfficialMarket(rec.Spec) || rec.Signature.State != extension.SigSigned || rec.Signature.KeyID != keyIDOf(extension.Official.SigningKey) {
		installErr = errors.New("the Spaces extension requires a verified official market")
		return installErr
	}
	if err := entry.EngineProblem(h.build.Number); err != nil {
		installErr = err
		return installErr
	}
	mk, err := h.market(rec)
	if err != nil {
		installErr = err
		return installErr
	}
	pv, err := h.extensions.reg.PreviewMarket(extension.WithProgress(ctx, h.progress(op)), mk, rec.ID, entry, "")
	if err != nil {
		installErr = err
		return installErr
	}
	if pv.Manifest.ID != spacesMigrationID || pv.RenameFrom != "" {
		h.extensions.reg.Discard(pv.ID)
		installErr = fmt.Errorf("unexpected Spaces migration identity %q", pv.Manifest.ID)
		return installErr
	}
	h.opPreviewed(op, pv, nil)
	h.installing(op, pv, pv.Digest)
	h.extensions.packageMu.Lock()
	p, err := h.extensions.reg.Install(ctx, pv.ID, pv.Digest, spacesMigrationActor)
	h.extensions.packageMu.Unlock()
	if err != nil {
		installErr = err
		return installErr
	}
	op.retry = func() (*extOp, error) {
		next := h.startOp(opInstall, spacesMigrationID, spacesMigrationActor, h.contextLang(context.Background()), true)
		go func() {
			if err := h.installSpacesOperation(context.Background(), next); err != nil {
				h.logf("spaces migration retry: %v", err)
			}
		}()
		return next, nil
	}
	h.settle(ctx, op, p, false)
	if op.v.State == opFailed {
		installErr = errors.New(op.v.Error)
		return installErr
	}
	h.tracksChanged()
	return nil
}
