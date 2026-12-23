// Package cardledger is the assistant's card ledger: daily counts of cards and pushes to the owner by source and
// decision-rights category, with durable storage and idempotent settlement of pushes replayed from the manager
// outbox. Only outcomes that actually reached a device route count as pushed; held outcomes are counted separately.
//
//persona:layer application
package cardledger

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/assistant/pushgrade"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Settings keys and retention used by the ledger (the historical root names stay the same).
const (
	DaysKey    = "assistant.card_ledger"
	ToldKey    = "assistant.card_ledger_told"
	PendingKey = "assistant.card_ledger_pending"
	SettledKey = "assistant.card_ledger_settled"
	Days       = 8

	// PendingMax bounds queued notification identities from earlier managers waiting for outbox replay; new queued
	// pushes carry their card identity in the durable outbox item. It matches the manager outbox's push capacity
	// (assistant.outbox pushesKept).
	PendingMax    = 1000
	pendingMaxAge = Days * 24 * time.Hour

	// settledReplayWindow matches the hub's durable receipt replay window: tombstones younger than this are never
	// evicted. settledHighWater bounds settings JSON growth only for older history, never within the window.
	settledReplayWindow = 25 * time.Hour
	settledHighWater    = 20000
)

var (
	errLedgerLoad       = errors.New("card ledger could not be loaded")
	errNoAtomicSettings = errors.New("card ledger store does not support atomic batched settings")
)

// Store is the settings storage the ledger reads and writes; platform.Store satisfies it.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

// batchSettingsStore writes several settings rows in one transaction. The production database store and the
// in-memory stores support it; settlement requires it so card counts, pending removal and the settled-ID tombstone
// commit atomically.
type batchSettingsStore interface {
	PutSettings(ctx context.Context, values map[string]any) error
}

// pending is a queued notification's card identity, kept until the hub's replay settles it by notification ID.
type pendingEntry struct {
	Source string    `json:"source"`
	Owner  string    `json:"owner"`
	At     time.Time `json:"at"`
}

// Ledger holds the counts by the owner's local day (2006-01-02), the last day told, queued cards pending
// settlement, and recently settled notification IDs that make replayed results idempotent across restarts.
// The zero value is ready to use; without a store the state is kept in memory only.
type Ledger struct {
	mu      sync.Mutex
	loaded  bool
	days    map[string][]cardpolicy.LedgerCount
	told    string
	pending map[string]pendingEntry
	settled map[string]time.Time
}

// Count adds c to the day of at, drops days past Days and saves.
func (l *Ledger) Count(ctx context.Context, st Store, at time.Time, c cardpolicy.LedgerCount, logf func(string, ...any)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.loadLocked(ctx, st, logf) {
		return
	}
	days := cloneDays(l.days)
	addCount(days, at, c)
	// Keep the delta in memory even when saving fails: a direct count has no durable replay to settle it again, so
	// a later save must carry it forward instead of silently undercounting.
	_ = l.saveDaysLocked(ctx, st, days, logf)
	l.days = days
}

func cloneDays(src map[string][]cardpolicy.LedgerCount) map[string][]cardpolicy.LedgerCount {
	out := make(map[string][]cardpolicy.LedgerCount, len(src))
	for day, rows := range src {
		out[day] = slices.Clone(rows)
	}
	return out
}

func clonePending(src map[string]pendingEntry) map[string]pendingEntry {
	out := make(map[string]pendingEntry, len(src))
	for id, p := range src {
		out[id] = p
	}
	return out
}

func cloneSettled(src map[string]time.Time) map[string]time.Time {
	out := make(map[string]time.Time, len(src))
	for id, at := range src {
		out[id] = at
	}
	return out
}

func addCount(days map[string][]cardpolicy.LedgerCount, at time.Time, c cardpolicy.LedgerCount) {
	day := at.Format(time.DateOnly)
	rows := days[day]
	if i := slices.IndexFunc(rows, func(r cardpolicy.LedgerCount) bool { return r.Source == c.Source && r.Owner == c.Owner }); i >= 0 {
		rows[i].N += c.N
		rows[i].Held += c.Held
		rows[i].Category = c.Category
	} else {
		rows = append(rows, c)
	}
	days[day] = rows
	oldest := at.AddDate(0, 0, -Days).Format(time.DateOnly)
	for d := range days {
		if d < oldest {
			delete(days, d)
		}
	}
}

// RecordResult attributes the outcome of a NotifyRequest to source/owner. A push counts only when a device route
// took it (or an older hub did not report device counts); a hold counts as held; a queued push counts nothing yet
// and its durable outbox item carries its identity for SettleOutbox; an unconfirmed result counts nothing. A final
// result with a notification ID shares the same per-ID idempotent settlement as outbox replay: the ID is counted at
// most once across direct retries and replays, including after restarts.
func (l *Ledger) RecordResult(ctx context.Context, st Store, at time.Time, source, owner, id string, res assistantwire.NotifyResult, logf func(string, ...any)) {
	source = cmp.Or(source, "untagged")
	if res.Queued {
		return
	}
	if id != "" {
		if res.Unknown {
			return
		}
		// A zero-value receipt is an older hub that did not report OK or device counts; it still counts as before.
		res.OK = true
		results := []assistantwire.OutboxNotificationResult{{ID: assistantwire.NotificationID(id), Result: res}}
		identity := func(string) (string, string, bool) { return source, owner, true }
		if err := l.settle(ctx, st, at, results, identity, true, logf); err != nil && logf != nil {
			logf("assistant: settle card result: %v", err)
		}
		return
	}
	cat := cardpolicy.CategoryOf(source)
	switch {
	case res.Held:
		if logf != nil {
			logf("assistant: card held by push grading: kind %d, source %s, owner %q, reason %q", cat, source, owner, res.Reason)
		}
		l.Count(ctx, st, at, cardpolicy.LedgerCount{Source: source, Category: cat, Owner: owner, Held: 1}, logf)
	case pushgrade.Delivered(res):
		if logf != nil {
			logf("assistant: card to the owner: kind %d, source %s, owner %q", cat, source, owner)
		}
		l.Count(ctx, st, at, cardpolicy.LedgerCount{Source: source, Category: cat, Owner: owner, N: 1}, logf)
	}
}

// SettleOutbox credits queued notifications by notification ID once their replay reaches a final result. Held
// outcomes count as held; actual device deliveries count as pushed; missed outcomes neither. Settlement removes the
// pending ID, records a settled tombstone, and updates the day's counts in one atomic persistent commit. A settled
// ID is never counted again by repeated, stale or late replays; on a write error nothing changes in memory or
// storage and the caller retries the same results.
func (l *Ledger) SettleOutbox(ctx context.Context, st Store, at time.Time, results []assistantwire.OutboxNotificationResult, logf func(string, ...any)) error {
	return l.SettleOutboxWithCards(ctx, st, at, results, nil, logf)
}

// SettleOutboxWithCards is SettleOutbox with each result's card identity taken from the durable outbox item that
// produced it (identity returns source, owner, ok). Results without an identity fall back to the pending book kept
// by older managers. Both paths share the same per-ID tombstone, so any combination of replay and direct retry
// settles an ID at most once.
func (l *Ledger) SettleOutboxWithCards(ctx context.Context, st Store, at time.Time, results []assistantwire.OutboxNotificationResult, identity func(id string) (source, owner string, ok bool), logf func(string, ...any)) error {
	return l.settle(ctx, st, at, results, identity, false, logf)
}

// settle applies final outcomes once per notification ID. Outbox replay rolls back memory and returns the write
// error so the caller retries the same results; a direct receipt (retainOnWriteError) keeps its counts and
// tombstones in memory so a later save persists them instead of dropping the occurrence.
func (l *Ledger) settle(ctx context.Context, st Store, at time.Time, results []assistantwire.OutboxNotificationResult, identity func(id string) (source, owner string, ok bool), retainOnWriteError bool, logf func(string, ...any)) error {
	if len(results) == 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.loadLocked(ctx, st, logf) {
		return errLedgerLoad
	}
	days := cloneDays(l.days)
	pending := clonePending(l.pending)
	settled := cloneSettled(l.settled)
	// Prune before checking duplicates so an expired tombstone no longer suppresses a reused ID.
	changed := pruneSettled(settled, at)
	for _, item := range results {
		res := item.Result
		id := string(item.ID)
		if id == "" || !res.OK || res.Unknown || res.Queued {
			continue
		}
		if _, already := settled[id]; already {
			continue
		}
		var source, owner string
		var ok bool
		if identity != nil {
			source, owner, ok = identity(id)
		}
		if ok {
			source = cmp.Or(source, "untagged")
		} else {
			p, found := pending[id]
			if !found {
				continue
			}
			source, owner = p.Source, p.Owner
		}
		delete(pending, id)
		settled[id] = at
		changed = true
		cat := cardpolicy.CategoryOf(source)
		switch {
		case res.Held:
			if logf != nil {
				logf("assistant: card held by push grading: kind %d, source %s, owner %q, reason %q", cat, source, owner, res.Reason)
			}
			addCount(days, at, cardpolicy.LedgerCount{Source: source, Category: cat, Owner: owner, Held: 1})
		case pushgrade.Delivered(res):
			if logf != nil {
				logf("assistant: card to the owner: kind %d, source %s, owner %q", cat, source, owner)
			}
			addCount(days, at, cardpolicy.LedgerCount{Source: source, Category: cat, Owner: owner, N: 1})
		}
	}
	if !changed {
		return nil
	}
	pruneSettled(settled, at)
	err := l.saveStateLocked(ctx, st, days, pending, settled, logf)
	if err != nil && !retainOnWriteError {
		return err
	}
	// Keep l.loaded true: a later load must not replace these unsaved direct deltas with the older stored state.
	l.days, l.pending, l.settled = days, pending, settled
	return err
}

// ForgetSettled drops id's settled tombstone so a resolved card that is later retried under the same notification
// ID counts again. Pending metadata for an unsettled ID stays untouched; like a direct count, the removal is kept
// in memory when saving fails and persisted by the next save.
func (l *Ledger) ForgetSettled(st Store, id string, logf func(string, ...any)) {
	if id == "" {
		return
	}
	ctx := context.Background()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.loadLocked(ctx, st, logf) {
		return
	}
	if _, ok := l.settled[id]; !ok {
		return
	}
	settled := cloneSettled(l.settled)
	delete(settled, id)
	l.settled = settled
	_ = l.saveStateLocked(ctx, st, l.days, l.pending, settled, logf)
}

// pruneSettled keeps tombstones for the full hub durable replay window (25 hours) and beyond: eviction by age only
// until past that window, then an oldest-first high-water trim of older history bounds settings JSON growth without
// ever dropping an ID the hub may still replay from its durable receipt. It reports whether any tombstone left.
func pruneSettled(settled map[string]time.Time, at time.Time) bool {
	removed := false
	cutoff := at.Add(-pendingMaxAge)
	for id, t := range settled {
		if !t.IsZero() && t.Before(cutoff) {
			delete(settled, id)
			removed = true
		}
	}
	if len(settled) <= settledHighWater {
		return removed
	}
	replayCutoff := at.Add(-settledReplayWindow)
	historical := make([]string, 0, len(settled))
	for id, t := range settled {
		if t.Before(replayCutoff) {
			historical = append(historical, id)
		}
	}
	if len(historical) == 0 {
		return removed
	}
	slices.SortFunc(historical, func(a, b string) int {
		if c := settled[a].Compare(settled[b]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	remove := min(len(settled)-settledHighWater, len(historical))
	for _, id := range historical[:remove] {
		delete(settled, id)
		removed = true
	}
	return removed
}

// CardsOn is a copy of the counts of day (2006-01-02) and whether the ledger loaded cleanly.
func (l *Ledger) CardsOn(ctx context.Context, st Store, day string, logf func(string, ...any)) ([]cardpolicy.LedgerCount, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.loadLocked(ctx, st, logf) {
		return nil, false
	}
	return slices.Clone(l.days[day]), true
}

// ReportDay returns a copy of day's rows and whether the day still needs its report (the ledger loaded and told
// is before day).
func (l *Ledger) ReportDay(ctx context.Context, st Store, day string, logf func(string, ...any)) ([]cardpolicy.LedgerCount, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.loadLocked(ctx, st, logf) || l.told >= day {
		return nil, false
	}
	return slices.Clone(l.days[day]), true
}

// MarkTold records that day's card-ledger report was handed to the main conversation.
func (l *Ledger) MarkTold(ctx context.Context, st Store, day string, logf func(string, ...any)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.loadLocked(ctx, st, logf) {
		return
	}
	l.told = day
	if st != nil {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := st.PutSetting(wctx, ToldKey, day); err != nil && logf != nil {
			logf("assistant: save the card ledger's last report: %v", err)
		}
	}
}

func (l *Ledger) loadLocked(ctx context.Context, st Store, logf func(string, ...any)) bool {
	if l.loaded {
		return true
	}
	days := map[string][]cardpolicy.LedgerCount{}
	var told string
	pending := map[string]pendingEntry{}
	settled := map[string]time.Time{}
	if st != nil {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := st.Setting(wctx, DaysKey, &days); err != nil {
			if logf != nil {
				logf("assistant: load the card ledger: %v", err)
			}
			return false
		}
		if _, err := st.Setting(wctx, ToldKey, &told); err != nil {
			if logf != nil {
				logf("assistant: load the card ledger's last report: %v", err)
			}
			return false
		}
		if _, err := st.Setting(wctx, PendingKey, &pending); err != nil {
			if logf != nil {
				logf("assistant: load the card ledger's pending outbox: %v", err)
			}
			return false
		}
		if _, err := st.Setting(wctx, SettledKey, &settled); err != nil {
			if logf != nil {
				logf("assistant: load the card ledger's settled ids: %v", err)
			}
			return false
		}
	}
	if days == nil {
		days = map[string][]cardpolicy.LedgerCount{}
	}
	if pending == nil {
		pending = map[string]pendingEntry{}
	}
	if settled == nil {
		settled = map[string]time.Time{}
	}
	l.days, l.told, l.pending, l.settled, l.loaded = days, told, pending, settled, true
	return true
}

func (l *Ledger) saveDaysLocked(ctx context.Context, st Store, days map[string][]cardpolicy.LedgerCount, logf func(string, ...any)) error {
	if st == nil {
		return nil
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := st.PutSetting(wctx, DaysKey, days); err != nil {
		if logf != nil {
			logf("assistant: save the card ledger: %v", err)
		}
		return err
	}
	return nil
}

// saveStateLocked commits counts, pending removal and the settled tombstone in one batch transaction. A store that
// cannot write them atomically fails instead of leaving a partial settlement that would under- or over-count.
func (l *Ledger) saveStateLocked(ctx context.Context, st Store, days map[string][]cardpolicy.LedgerCount, pending map[string]pendingEntry, settled map[string]time.Time, logf func(string, ...any)) error {
	if st == nil {
		return nil
	}
	batch, ok := st.(batchSettingsStore)
	if !ok {
		if logf != nil {
			logf("assistant: save the settled card ledger: %v", errNoAtomicSettings)
		}
		return errNoAtomicSettings
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := batch.PutSettings(wctx, map[string]any{
		DaysKey:    days,
		PendingKey: pending,
		SettledKey: settled,
	}); err != nil {
		if logf != nil {
			logf("assistant: save the settled card ledger: %v", err)
		}
		return err
	}
	return nil
}
