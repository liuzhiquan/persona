package kbhistory

import (
	"crypto/rand"
	"path/filepath"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/history"
)

// ---- the log and the status ----

func (d *historyDriver) log(l logLine) {
	if l.At.IsZero() {
		l.At = d.now()
	}
	if l.Source == "" {
		l.Source = d.source
	}
	l.historyReason = l.historyReason.logged()
	if err := appendLog(d.data, d.zone, l); err != nil {
		d.logf("kb history: log: %v", err)
	}
}

// historyAlerts spans scheduler rounds and tool calls, including when the
// archive cannot persist status. A connector outage does not start a new run.
type historyAlerts struct {
	mu   sync.Mutex
	seen map[alertKey]bool
}

type alertKey struct{ data, source, state, code string }

func (a *historyAlerts) clear(data, source string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for key := range a.seen {
		if key.data == data && key.source == source {
			delete(a.seen, key)
		}
	}
}

// A withdrawn plan becomes not_approved on the next poll. A missing plan
// likewise becomes no_plan. Keep the more specific cause in LastStop.
func blockState(code string) string {
	switch code {
	case "plan_changed":
		return "not_approved"
	case "plan_gone":
		return "no_plan"
	case "plan_save_failed":
		return "stopped"
	}
	return code
}

func (d *historyDriver) recordBlock(source string, why historyReason) bool {
	a := d.alerts
	a.mu.Lock()
	defer a.mu.Unlock()
	state := blockState(why.Code)
	key := alertKey{d.data, source, state, why.Code}
	if a.seen == nil {
		a.seen = make(map[alertKey]bool)
	}
	repeated := a.seen[key]
	a.seen[key] = true
	// Suppress the less specific follow-up even when status cannot be saved.
	if state == "not_approved" || state == "no_plan" {
		a.seen[alertKey{d.data, source, state, state}] = true
	}
	st := d.status(source)
	if st.State == state && st.LastStop != nil && (st.LastStop.Code == why.Code || why.Code == state && blockState(st.LastStop.Code) == state) {
		return false
	}
	err := updateStatus(d.data, source, func(st *sourceStatus) {
		st.State, st.Until = state, time.Time{}
		st.LastStop = &statusEvent{At: d.now().UTC(), historyReason: why}
	})
	if err != nil && !repeated {
		d.logf("kb history: save blocked status: %v", err)
	}
	return !repeated
}

// sourceStatus is a source's line of history/status.json.
type sourceStatus struct {
	State     string       `json:"state,omitempty"` // running, resting, quiet, paused, stopped, retry_wait, deferred, error, done, idle, unavailable
	Since     time.Time    `json:"since,omitzero"`
	Until     time.Time    `json:"until,omitzero"` // the end of a rest, quiet period or pause
	Calls     int          `json:"calls,omitempty"`
	LastCall  *logLine     `json:"last_call,omitempty"`
	LastSlow  *statusEvent `json:"last_slow,omitempty"` // Latest slowdown across both tracks for older readers.
	LastPause *statusEvent `json:"last_pause,omitempty"`
	LastStop  *statusEvent `json:"last_stop,omitempty"`
	// Events outlive backoff and can precede the first pace snapshot (a plan refresh).
	RemoteLastSlow *statusEvent `json:"remote_last_slow,omitempty"`
	LocalLastSlow  *statusEvent `json:"local_last_slow,omitempty"`
	// SlowUntil: kb_history_resume with slow: the slowest pace until then. SlowPending: asked for, and the two hours
	// start with the next call (the first after the resume).
	SlowUntil   time.Time `json:"slow_until,omitzero"`
	SlowPending bool      `json:"slow_pending,omitempty"`
	// Pace is the remote pacer's state, kept under "pace" for backward compatibility across restarts (pace.go).
	Pace *historyPaceState `json:"pace,omitempty"`
	// LocalPace is the local-read pacer's state for archive.history when history_fill is "local".
	LocalPace *historyPaceState `json:"local_pace,omitempty"`
	// HistoryFill is the read mode last reported by the source. A different value releases conversations deferred
	// under the previous mode.
	HistoryFill string `json:"history_fill,omitempty"`
	// RequeueDeferred is set by kb_history_resume with requeue_deferred until the writer persists the released checkpoints.
	RequeueDeferred bool `json:"requeue_deferred,omitempty"`
	// RequeueVersion distinguishes a newer request arriving during a checkpoint scan.
	RequeueVersion uint64 `json:"requeue_version,omitempty"`
	// BackoffResetVersion counts explicit normal resumes that reset local adaptive pacing. A running writer notices
	// a newer value before its next pace snapshot, so it cannot overwrite the reset with its in-memory multiplier.
	// Older readers ignore this optional field; the reset itself is already visible in mult and not_before.
	BackoffResetVersion uint64 `json:"backoff_reset_version,omitempty"`
	// BackoffResetID uniquely identifies each explicit normal resume so an N-1 write that strips the numeric
	// version cannot mask a subsequent resume. Optional and ignored by older readers.
	BackoffResetID string `json:"backoff_reset_id,omitempty"`
	// CursorBatchAnchor is the hashed chat ref (same 12-hex HMAC ref as Chats/Turn) after which the next bounded
	// cursor batch begins rotating. Optional and ignored by older readers.
	CursorBatchAnchor string `json:"cursor_batch_anchor,omitempty"`
	// PressureLevel and PressureReason report the active infrastructure backpressure tier ("L1", "L2"; omitted at L0)
	// and triggering metric family. Optional and ignored by older readers.
	PressureLevel  string `json:"pressure_level,omitempty"`
	PressureReason string `json:"pressure_reason,omitempty"`
	// Read, Written and Deferred are the totals over Chats. Deferred counts deferred pages; DeferredChats is the
	// number currently waiting in the deferred state.
	Read          int `json:"read,omitempty"`
	Written       int `json:"written,omitempty"`
	Deferred      int `json:"deferred,omitempty"`
	DeferredChats int `json:"deferred_chats,omitempty"`
	RetryChats    int `json:"retry_chats,omitempty"`
	ErrorChats    int `json:"error_chats,omitempty"`
	// Chats is each conversation's progress, keyed by the same 12-hex HMAC reference the call log uses (never the
	// source chat id). It is the reconciliation view; the authoritative resume state remains history/state/<chat>.json.
	Chats map[string]historyChatStatus `json:"chats,omitempty"`
	// Turn is the reference (as in Chats) of the chat whose turn is in progress, empty between turns. A run that ends
	// in the middle of a turn leaves it set, and the next run reads that chat first (historyDriver.resumeTurn).
	Turn string `json:"turn,omitempty"`
}

func (st *sourceStatus) requestRequeue() {
	st.RequeueDeferred = true
	st.RequeueVersion++
}

// A marker without a version came from an older writer and can still be consumed.
func (st *sourceStatus) acknowledgeRequeue(observed sourceStatus) {
	if observed.RequeueDeferred && st.RequeueVersion == observed.RequeueVersion {
		st.RequeueDeferred = false
		st.RequeueVersion = 0
	}
}

// historyChatStatus is one conversation's line in status.json. Cursor and filter state stay in the chat's state
// file: this is the countable progress a person reconciles.
type historyChatStatus struct {
	State    string `json:"state"`
	Read     int    `json:"read"`
	Written  int    `json:"written"`
	Deferred int    `json:"deferred,omitempty"`
	// RetryWaiting: the chat is still running after a page asked to be read again (history.HistoryState.Retries > 0),
	// so it waits for its retry. The key stays "retrying" in status.json.
	RetryWaiting bool      `json:"retrying,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitzero"`
}

// recomputeTotals folds Chats into the source-level counters.
func (st *sourceStatus) recomputeTotals() {
	st.Read, st.Written, st.Deferred, st.DeferredChats = 0, 0, 0, 0
	st.RetryChats, st.ErrorChats = 0, 0
	for _, c := range st.Chats {
		st.Read += c.Read
		st.Written += c.Written
		st.Deferred += c.Deferred
		if c.RetryWaiting {
			st.RetryChats++
		}
		if c.State == history.HistoryError {
			st.ErrorChats++
		}
		if c.State == history.HistoryDeferred {
			st.DeferredChats++
		}
	}
}

type statusEvent struct {
	At time.Time `json:"at"`
	historyReason
}

// resetAdaptiveBackoff restores the base interval on one track and clears a local resting deadline. An empty
// waiting value is how older status documents record a carried-over rest. Source pauses ("paused", including
// 429 / Retry-After) and scheduled "quiet" periods are deliberately left untouched, as are unknown future values.
func (ps *historyPaceState) resetAdaptiveBackoff(clearResting bool) {
	if ps == nil {
		return
	}
	ps.Mult = 1
	if !clearResting {
		return
	}
	switch ps.Waiting {
	case "", "resting":
		ps.NotBefore = time.Time{}
		ps.Waiting = ""
	}
}

// resetAdaptiveBackoff applies an explicit normal resume to both tracks and records the request for a writer that
// is already running. The version is additive and optional in status.json; the reset fields themselves are what
// older versions read. When a paused top-level state has no paused track (an older document), keep its resting
// deadlines; when any track carries the pause, other tracks may clear their ordinary local rests.
func (st *sourceStatus) resetAdaptiveBackoff() {
	clearResting := st.State != "paused" || st.hasPausedPace()
	st.Pace.resetAdaptiveBackoff(clearResting)
	st.LocalPace.resetAdaptiveBackoff(clearResting)
	if st.State == "resting" {
		if wait, until := st.remainingPacedWait(); wait != "" {
			st.State, st.Until = wait, until
		} else {
			st.State, st.Until = "idle", time.Time{}
		}
	}
	st.BackoffResetVersion++
	st.BackoffResetID = rand.Text()
}

func (st *sourceStatus) hasPausedPace() bool {
	for _, ps := range []*historyPaceState{st.Pace, st.LocalPace} {
		if ps != nil && ps.Waiting == "paused" {
			return true
		}
	}
	return false
}

// remainingPacedWait returns the surviving blocking wait after resting tracks are cleared: a source-wide pause
// takes precedence (using the latest deadline, matching carriedPauseUntil), otherwise the earliest remaining wait.
func (st *sourceStatus) remainingPacedWait() (string, time.Time) {
	var bestState string
	var bestUntil time.Time
	for _, ps := range []*historyPaceState{st.Pace, st.LocalPace} {
		if ps == nil || ps.Waiting == "" {
			continue
		}
		if ps.Waiting == "paused" {
			if bestState != "paused" || ps.NotBefore.After(bestUntil) {
				bestState, bestUntil = "paused", ps.NotBefore.UTC()
			}
			continue
		}
		if bestState == "paused" {
			continue
		}
		if bestState == "" || (!ps.NotBefore.IsZero() && (bestUntil.IsZero() || ps.NotBefore.Before(bestUntil))) {
			bestState, bestUntil = ps.Waiting, ps.NotBefore.UTC()
		}
	}
	return bestState, bestUntil
}

func (d *historyDriver) hasNewerBackoffReset(st sourceStatus) bool {
	if st.BackoffResetID != "" {
		return st.BackoffResetID != d.backoffResetID
	}
	return st.BackoffResetVersion > d.backoffResetVersion
}

// observeBackoffReset lets the single active writer adopt a strictly newer resume request before its next status
// snapshot. If an older writer stripped the optional version/id fields back to smaller/empty values, preserve the
// driver's watermark on st without triggering a spurious reset; if a newer resume then arrived with a fresh unique
// BackoffResetID, still detect and adopt it even if its numeric version restarted from 1. savePaceStates runs on the
// writer goroutine, so the pacers need no extra synchronization here.
func (d *historyDriver) observeBackoffReset(st *sourceStatus) bool {
	if !d.hasNewerBackoffReset(*st) {
		if st.BackoffResetVersion < d.backoffResetVersion {
			st.BackoffResetVersion = d.backoffResetVersion
		}
		if st.BackoffResetID == "" && d.backoffResetID != "" {
			st.BackoffResetID = d.backoffResetID
		}
		return false
	}
	if st.BackoffResetVersion > d.backoffResetVersion {
		d.backoffResetVersion = st.BackoffResetVersion
	} else {
		st.BackoffResetVersion = d.backoffResetVersion
	}
	if st.BackoffResetID != "" {
		d.backoffResetID = st.BackoffResetID
	}
	clearResting := st.State != "paused" || st.hasPausedPace()
	for _, pc := range []*historyPacer{d.remotePacer, d.localPacer} {
		if pc == nil {
			continue
		}
		pc.mult = 1
		pc.nextCall = time.Time{}
		pc.slowPending, pc.slowUntil = st.SlowPending, st.SlowUntil
		if !clearResting {
			continue
		}
		switch pc.waiting {
		case "", "resting":
			pc.notBefore, pc.waiting, pc.notBeforeLogged = time.Time{}, "", false
		}
	}
	return true
}

// backoffResetPending reports a strictly newer resume request written by a concurrent tool call. It returns false
// on read failures so transient disk/JSON errors never interrupt an active wait, and is checked for local resting
// waits as well as dual-track quiet/retry_wait periods where the other track is resting.
func (d *historyDriver) backoffResetPending() bool {
	if d.source == "" {
		return false
	}
	all, err := readStatusErr(d.data)
	if err != nil {
		return false
	}
	return d.hasNewerBackoffReset(all[d.source])
}

// paceStateOf snapshots one pacer with the driver's source-wide pause counter, for status.json.
func (d *historyDriver) paceStateOf(pc *historyPacer) *historyPaceState {
	if pc == nil {
		return nil
	}
	ps := pc.snapshot()
	ps.PausedSince = d.pausedSince
	return &ps
}

// savePaceStates copies the active remote and local pacer snapshots onto st and reports whether a newer
// backoff reset was observed.
func (d *historyDriver) savePaceStates(st *sourceStatus) bool {
	reset := d.observeBackoffReset(st)
	if d.remotePacer != nil {
		st.Pace = d.paceStateOf(d.remotePacer)
	}
	if d.localPacer != nil && d.localPaceUsed {
		st.LocalPace = d.paceStateOf(d.localPacer)
	}
	return reset
}

func (d *historyDriver) persistPaceStates() {
	d.setStatus(d.source, func(st *sourceStatus) { d.savePaceStates(st) })
}

func historyStatusPath(data string) string { return filepath.Join(Dir(data), "status.json") }

var historyStatusMu sync.Mutex

func readStatusErr(data string) (map[string]sourceStatus, error) {
	out := map[string]sourceStatus{}
	if _, err := readJSONFile(historyStatusPath(data), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]sourceStatus{}
	}
	return out, nil
}

func readStatus(data string) map[string]sourceStatus {
	out, err := readStatusErr(data)
	if err != nil {
		return map[string]sourceStatus{}
	}
	return out
}

func changeStatus(data, source string, f func(*sourceStatus)) {
	_ = updateStatus(data, source, f)
}

// Control requests need to know whether their marker reached disk.
func updateStatus(data, source string, f func(*sourceStatus)) error {
	if source == "" || f == nil {
		return nil
	}
	historyStatusMu.Lock()
	defer historyStatusMu.Unlock()
	all := map[string]sourceStatus{}
	raw, _, err := readJSONFileRaw(historyStatusPath(data), &all)
	if err != nil {
		return err
	}
	if all == nil {
		all = map[string]sourceStatus{}
	}
	st := all[source]
	f(&st)
	all[source] = st
	_, err = writeJSONFileIfChanged(historyStatusPath(data), raw, all)
	return err
}

func (d *historyDriver) status(source string) sourceStatus {
	return readStatus(d.data)[source]
}

func (d *historyDriver) setStatus(source string, f func(*sourceStatus)) {
	if source == "" {
		return
	}
	changeStatus(d.data, source, f)
}

// recordChatProgress mirrors a saved chat state into status.json under the log's hashed chat reference, never the
// raw source id. It is best effort, like every status update: the state file, not this mirror, decides where the
// import resumes.
func (d *historyDriver) recordChatProgress(filing, rawID string, st history.HistoryState) {
	id := historyHash(d.key, filing, rawID)
	if d.source == "" || id == "" {
		return
	}
	d.setStatus(d.source, func(ss *sourceStatus) {
		if ss.Chats == nil {
			ss.Chats = map[string]historyChatStatus{}
		}
		ss.Chats[id] = chatProgress(st)
		ss.recomputeTotals()
	})
}

// replaceChatProgress rebuilds the per-chat mirror from the plan's state files and recomputes the totals.
func (d *historyDriver) replaceChatProgress(chats map[string]historyChatStatus) {
	if d.source == "" {
		return
	}
	d.setStatus(d.source, func(ss *sourceStatus) {
		ss.Chats = chats
		ss.recomputeTotals()
	})
}

func orText(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
