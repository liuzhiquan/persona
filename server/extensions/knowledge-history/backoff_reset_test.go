package kbhistory

import (
	"context"
	"encoding/json"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/history"
)

func newResumeBackoffHistory(t *testing.T) *historyTest {
	t.Helper()
	src := &fakeHistory{
		info:  history.ArchiveSource{ID: testSource, History: true},
		chats: []history.HistoryChat{{ID: "a", Kind: "dm"}},
		convs: map[string][]history.SourceMessage{
			"a": historyConv("a", 10, recentStart(10, time.Hour), time.Hour),
		},
	}
	ht := newHistoryTest(t, src)
	ht.plan(true, nil)
	return ht
}

func resumeBackoffPace(mult float64, waiting string, until time.Time) *historyPaceState {
	return &historyPaceState{Mult: mult, Waiting: waiting, NotBefore: until, BatchLeft: 40}
}

func mustCallResume(t *testing.T, ht *historyTest, args string) {
	t.Helper()
	if _, err := ht.driver.Call(context.Background(), "kb_history_resume", []byte(args)); err != nil {
		t.Fatalf("kb_history_resume %s: %v", args, err)
	}
}

func assertAdaptivePaceReset(t *testing.T, label string, ps *historyPaceState) {
	t.Helper()
	if ps == nil {
		t.Fatalf("%s: missing pace state", label)
	}
	if ps.Mult != 1 {
		t.Fatalf("%s: mult = %v, want 1", label, ps.Mult)
	}
	if !ps.NotBefore.IsZero() || ps.Waiting != "" {
		t.Fatalf("%s: adaptive wait survived: not_before=%v waiting=%q", label, ps.NotBefore, ps.Waiting)
	}
}

func TestHistoryResumeExplicitNormalResetsAdaptiveBackoff(t *testing.T) {
	ht := newResumeBackoffHistory(t)
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.State, st.Until = "resting", until
		st.Pace = resumeBackoffPace(10, "resting", until)
		st.LocalPace = resumeBackoffPace(8, "resting", until)
	}); err != nil {
		t.Fatal(err)
	}

	mustCallResume(t, ht, `{"source":"chat","slow":false}`)

	st := readStatus(ht.data)[testSource]
	if st.BackoffResetVersion != 1 {
		t.Fatalf("reset version = %d, want 1", st.BackoffResetVersion)
	}
	if st.State != "idle" || !st.Until.IsZero() {
		t.Fatalf("source wait = %q until %v, want idle with no deadline", st.State, st.Until)
	}
	assertAdaptivePaceReset(t, "remote", st.Pace)
	assertAdaptivePaceReset(t, "local", st.LocalPace)

	// The next import process restores the already-reset JSON rather than recovering the old multiplier.
	now := time.Now().UTC()
	pc := newHistoryPacer(historyProfile(historyProfileStandard), ht.d.rng, time.UTC, now, time.Time{})
	pc.restore(*st.Pace, now)
	if pc.mult != 1 || !pc.notBefore.IsZero() || pc.waiting != "" {
		t.Fatalf("restored remote pacer = mult %v, not_before %v, waiting %q", pc.mult, pc.notBefore, pc.waiting)
	}
}

func TestHistoryResumeOmittedSlowConservesBackoffUnlessExplicitlyRequested(t *testing.T) {
	ht := newResumeBackoffHistory(t)
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.State, st.Until = "resting", until
		st.Pace = resumeBackoffPace(10, "resting", until)
	}); err != nil {
		t.Fatal(err)
	}

	mustCallResume(t, ht, `{"source":"chat"}`)
	st := readStatus(ht.data)[testSource]
	if st.BackoffResetVersion != 0 || st.Pace.Mult != 10 || !st.Pace.NotBefore.Equal(until) {
		t.Fatalf("omitted slow cleared state: version=%d pace=%+v", st.BackoffResetVersion, st.Pace)
	}
	if st.State != "resting" || !st.Until.Equal(until) {
		t.Fatalf("omitted slow changed source wait: %q until %v", st.State, st.Until)
	}

	// Explicit slow:null behaves the same as omitting slow.
	mustCallResume(t, ht, `{"source":"chat","slow":null}`)
	st = readStatus(ht.data)[testSource]
	if st.BackoffResetVersion != 0 || st.Pace.Mult != 10 || !st.Pace.NotBefore.Equal(until) {
		t.Fatalf("slow:null cleared state: version=%d pace=%+v", st.BackoffResetVersion, st.Pace)
	}
	if st.State != "resting" || !st.Until.Equal(until) {
		t.Fatalf("slow:null changed source wait: %q until %v", st.State, st.Until)
	}

	// Explicit reset_backoff:false or reset:false overrides the slow:false default.
	mustCallResume(t, ht, `{"source":"chat","slow":false,"reset_backoff":false}`)
	st = readStatus(ht.data)[testSource]
	if st.BackoffResetVersion != 0 || st.Pace.Mult != 10 || !st.Pace.NotBefore.Equal(until) {
		t.Fatalf("explicit reset_backoff:false still reset: version=%d pace=%+v", st.BackoffResetVersion, st.Pace)
	}
	mustCallResume(t, ht, `{"source":"chat","slow":false,"reset":false}`)
	st = readStatus(ht.data)[testSource]
	if st.BackoffResetVersion != 0 || st.Pace.Mult != 10 || !st.Pace.NotBefore.Equal(until) {
		t.Fatalf("explicit reset:false still reset: version=%d pace=%+v", st.BackoffResetVersion, st.Pace)
	}

	mustCallResume(t, ht, `{"source":"chat","reset_backoff":true}`)
	st = readStatus(ht.data)[testSource]
	if st.BackoffResetVersion != 1 {
		t.Fatalf("explicit reset_backoff version = %d, want 1", st.BackoffResetVersion)
	}
	assertAdaptivePaceReset(t, "remote after reset_backoff", st.Pace)

	// slow=true keeps its two-hour slow start even if a reset alias is also present.
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.Pace = resumeBackoffPace(10, "resting", until)
	}); err != nil {
		t.Fatal(err)
	}
	mustCallResume(t, ht, `{"source":"chat","slow":true,"reset_backoff":true}`)
	st = readStatus(ht.data)[testSource]
	if st.BackoffResetVersion != 1 || !st.SlowPending || st.Pace.Mult != 10 {
		t.Fatalf("slow resume did not win: version=%d pending=%v mult=%v", st.BackoffResetVersion, st.SlowPending, st.Pace.Mult)
	}
}

func TestHistoryResumeResetPreservesHardAndQuietWaits(t *testing.T) {
	ht := newResumeBackoffHistory(t)
	now := time.Now().UTC()
	pausedUntil := now.Add(2 * time.Hour).Truncate(time.Second)
	quietUntil := now.Add(3 * time.Hour).Truncate(time.Second)
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.State, st.Until = "paused", pausedUntil
		st.Pace = resumeBackoffPace(10, "paused", pausedUntil)
		st.LocalPace = resumeBackoffPace(8, "quiet", quietUntil)
	}); err != nil {
		t.Fatal(err)
	}

	mustCallResume(t, ht, `{"source":"chat","slow":false}`)
	st := readStatus(ht.data)[testSource]
	if st.Pace.Mult != 1 || !st.Pace.NotBefore.Equal(pausedUntil) || st.Pace.Waiting != "paused" {
		t.Fatalf("source rate-limit pause was weakened: %+v", st.Pace)
	}
	if st.LocalPace.Mult != 1 || !st.LocalPace.NotBefore.Equal(quietUntil) || st.LocalPace.Waiting != "quiet" {
		t.Fatalf("scheduled quiet period was weakened: %+v", st.LocalPace)
	}
	if st.State != "paused" || !st.Until.Equal(pausedUntil) {
		t.Fatalf("top-level hard pause changed to %q until %v", st.State, st.Until)
	}

	// A per-chat retry deadline has its own source-level state and must survive too.
	retryUntil := now.Add(4 * time.Hour).Truncate(time.Second)
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.State, st.Until = "retry_wait", retryUntil
	}); err != nil {
		t.Fatal(err)
	}
	mustCallResume(t, ht, `{"source":"chat","reset":true}`)
	st = readStatus(ht.data)[testSource]
	if st.State != "retry_wait" || !st.Until.Equal(retryUntil) {
		t.Fatalf("retry wait changed to %q until %v", st.State, st.Until)
	}

	// An unknown future waiting value is not assumed to be a local rest.
	unknown := resumeBackoffPace(6, "future_hard_limit", pausedUntil)
	unknown.resetAdaptiveBackoff(true)
	if unknown.Mult != 1 || unknown.Waiting != "future_hard_limit" || !unknown.NotBefore.Equal(pausedUntil) {
		t.Fatalf("unknown wait was cleared: %+v", unknown)
	}

	// WatchUntil survives explicit normal resume both on disk and across restart restoration.
	watchUntil := now.Add(90 * time.Minute).Truncate(time.Second)
	restingUntil := now.Add(30 * time.Minute).Truncate(time.Second)
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.State, st.Until = "resting", restingUntil
		st.Pace = resumeBackoffPace(10, "resting", restingUntil)
		st.Pace.WatchUntil = watchUntil
		st.LocalPace = resumeBackoffPace(8, "quiet", quietUntil)
	}); err != nil {
		t.Fatal(err)
	}
	mustCallResume(t, ht, `{"source":"chat","slow":false}`)
	st = readStatus(ht.data)[testSource]
	assertAdaptivePaceReset(t, "remote with watch", st.Pace)
	if !st.Pace.WatchUntil.Equal(watchUntil) {
		t.Fatalf("watch_until lost on reset: got %v, want %v", st.Pace.WatchUntil, watchUntil)
	}
	// Mixed resting + quiet refreshes top-level state/until to the surviving quiet wait.
	if st.State != "quiet" || !st.Until.Equal(quietUntil) {
		t.Fatalf("mixed resting+quiet top-level = %q until %v, want quiet until %v", st.State, st.Until, quietUntil)
	}
	if st.LocalPace.Mult != 1 || st.LocalPace.Waiting != "quiet" || !st.LocalPace.NotBefore.Equal(quietUntil) {
		t.Fatalf("local quiet pace changed: %+v", st.LocalPace)
	}
	restored := newHistoryPacer(historyProfile(historyProfileStandard), ht.d.rng, time.UTC, now, time.Time{})
	restored.restore(*st.Pace, now)
	if !restored.watchUntil.Equal(watchUntil) {
		t.Fatalf("restored watch_until = %v, want %v", restored.watchUntil, watchUntil)
	}
}

type legacyResumePace struct {
	NotBefore time.Time `json:"not_before"`
	Waiting   string    `json:"waiting"`
	Mult      float64   `json:"mult"`
	BatchLeft int       `json:"batch_left"`
}

type legacyResumeStatus struct {
	State     string            `json:"state"`
	Until     time.Time         `json:"until"`
	Pace      *legacyResumePace `json:"pace"`
	LocalPace *legacyResumePace `json:"local_pace"`
}

func TestHistoryResumeLegacyStatusJSONAndRestart(t *testing.T) {
	ht := newResumeBackoffHistory(t)
	pausedUntil := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	restingUntil := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	old := map[string]any{testSource: map[string]any{
		"state": "paused",
		"until": pausedUntil,
		"pace": map[string]any{
			"not_before": pausedUntil, "waiting": "paused", "mult": 10, "batch_left": 40,
		},
		"local_pace": map[string]any{
			"not_before": restingUntil, "waiting": "resting", "mult": 8, "batch_left": 40,
		},
	}}
	raw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	path := historyStatusPath(ht.data)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}

	mustCallResume(t, ht, `{"source":"chat","slow":false}`)

	// The current reader accepts the old document without a reset version or other newer fields.
	current := readStatus(ht.data)[testSource]
	if current.Pace.Mult != 1 || !current.Pace.NotBefore.Equal(pausedUntil) || current.Pace.Waiting != "paused" {
		t.Fatalf("legacy hard pause changed: %+v", current.Pace)
	}
	assertAdaptivePaceReset(t, "legacy local", current.LocalPace)

	// An N-1 reader ignores the additive reset version and understands the reset mult/not_before values.
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]legacyResumeStatus
	if err := json.Unmarshal(raw, &legacy); err != nil {
		t.Fatalf("N-1 reader cannot decode reset status: %v", err)
	}
	got := legacy[testSource]
	if got.Pace == nil || got.Pace.Mult != 1 || !got.Pace.NotBefore.Equal(pausedUntil) {
		t.Fatalf("N-1 remote pace = %+v", got.Pace)
	}
	if got.LocalPace == nil || got.LocalPace.Mult != 1 || !got.LocalPace.NotBefore.IsZero() {
		t.Fatalf("N-1 local pace = %+v", got.LocalPace)
	}

	// Restart restoration keeps the hard pause while the cleared local track starts at the base interval.
	now := time.Now().UTC()
	remote := newHistoryPacer(historyProfile(historyProfileStandard), ht.d.rng, time.UTC, now, time.Time{})
	remote.restore(*current.Pace, now)
	if remote.mult != 1 || !remote.notBefore.Equal(pausedUntil) || remote.waiting != "paused" {
		t.Fatalf("restored hard pause = mult %v, not_before %v, waiting %q", remote.mult, remote.notBefore, remote.waiting)
	}
	local := newHistoryPacer(historyProfile(historyProfileLocal), ht.d.rng, time.UTC, now, time.Time{})
	local.restore(*current.LocalPace, now)
	if local.mult != 1 || !local.notBefore.IsZero() || local.waiting != "" {
		t.Fatalf("restored local reset = mult %v, not_before %v, waiting %q", local.mult, local.notBefore, local.waiting)
	}
}

func TestObserveBackoffResetBeforeSnapshot(t *testing.T) {
	now := time.Now().UTC()
	rng := func() *mrand.Rand { return mrand.New(mrand.NewPCG(1, 2)) }
	remote := newHistoryPacer(historyProfile(historyProfileStandard), rng(), time.UTC, now, time.Time{})
	local := newHistoryPacer(historyProfile(historyProfileLocal), rng(), time.UTC, now, time.Time{})
	watchUntil := now.Add(45 * time.Minute)
	remote.mult, local.mult = 10, 8
	remote.slowPending, remote.slowUntil = true, now.Add(2*time.Hour)
	local.slowPending, local.slowUntil = true, now.Add(2*time.Hour)
	remote.watchUntil = watchUntil
	remote.notBefore, remote.waiting = now.Add(time.Hour), "resting"
	local.notBefore, local.waiting = now.Add(2*time.Hour), "paused"
	if remote.floor(now) <= 1 || local.floor(now) <= 1 {
		t.Fatalf("expected active slow-start floor > 1 before reset: remote=%v local=%v", remote.floor(now), local.floor(now))
	}
	d := &historyDriver{remotePacer: remote, localPacer: local, localPaceUsed: true}
	st := sourceStatus{BackoffResetVersion: 1}

	if !d.savePaceStates(&st) {
		t.Fatal("savePaceStates did not report observed reset")
	}

	if remote.mult != 1 || !remote.notBefore.IsZero() || remote.waiting != "" {
		t.Fatalf("remote was not reset: %+v", remote)
	}
	if remote.slowPending || !remote.slowUntil.IsZero() || remote.floor(now) != 1 {
		t.Fatalf("remote slow start was not cleared: pending=%v until=%v floor=%v", remote.slowPending, remote.slowUntil, remote.floor(now))
	}
	if !remote.watchUntil.Equal(watchUntil) {
		t.Fatalf("remote watch_until lost: got %v, want %v", remote.watchUntil, watchUntil)
	}
	if local.mult != 1 || !local.notBefore.Equal(now.Add(2*time.Hour)) || local.waiting != "paused" {
		t.Fatalf("local hard pause was reset: %+v", local)
	}
	if local.slowPending || !local.slowUntil.IsZero() || local.floor(now) != 1 {
		t.Fatalf("local slow start was not cleared: pending=%v until=%v floor=%v", local.slowPending, local.slowUntil, local.floor(now))
	}
	if st.Pace == nil || st.LocalPace == nil || st.Pace.Mult != 1 || st.LocalPace.Mult != 1 {
		t.Fatalf("snapshot would overwrite the reset: %+v %+v", st.Pace, st.LocalPace)
	}
}

func TestHistoryResumeLegacyTopLevelPausedWithoutTrackPause(t *testing.T) {
	ht := newResumeBackoffHistory(t)
	now := time.Now().UTC().Truncate(time.Second)
	pausedUntil := now.Add(2 * time.Hour)
	restingUntil := now.Add(time.Hour)
	// Legacy status.json records a top-level pause while neither track carries waiting="paused".
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.State, st.Until = "paused", pausedUntil
		st.Pace = resumeBackoffPace(10, "", pausedUntil)
		st.LocalPace = resumeBackoffPace(8, "resting", restingUntil)
	}); err != nil {
		t.Fatal(err)
	}

	mustCallResume(t, ht, `{"source":"chat","slow":false}`)
	st := readStatus(ht.data)[testSource]
	if st.State != "paused" || !st.Until.Equal(pausedUntil) {
		t.Fatalf("legacy paused top-level changed: %q until %v", st.State, st.Until)
	}
	if st.Pace.Mult != 1 || !st.Pace.NotBefore.Equal(pausedUntil) {
		t.Fatalf("legacy paused remote deadline changed: %+v", st.Pace)
	}
	if st.LocalPace.Mult != 1 || !st.LocalPace.NotBefore.Equal(restingUntil) || st.LocalPace.Waiting != "resting" {
		t.Fatalf("legacy paused local deadline cleared without paused track: %+v", st.LocalPace)
	}

	// The live writer applies the same conservative fallback when observing a legacy paused document.
	remote := newHistoryPacer(historyProfile(historyProfileStandard), mrand.New(mrand.NewPCG(1, 2)), time.UTC, now, time.Time{})
	remote.mult = 10
	remote.notBefore, remote.waiting = pausedUntil, ""
	d := &historyDriver{remotePacer: remote}
	live := sourceStatus{
		State:               "paused",
		Until:               pausedUntil,
		BackoffResetVersion: 1,
		Pace:                resumeBackoffPace(10, "", pausedUntil),
	}
	if !d.observeBackoffReset(&live) {
		t.Fatal("expected observeBackoffReset to consume newer version")
	}
	if remote.mult != 1 || !remote.notBefore.Equal(pausedUntil) {
		t.Fatalf("live legacy paused deadline changed: mult=%v not_before=%v", remote.mult, remote.notBefore)
	}
}

func initResumeBackoffDriver(t *testing.T, ht *historyTest) {
	t.Helper()
	key, err := logKey(ht.data)
	if err != nil {
		t.Fatal(err)
	}
	now := ht.clock.Now()
	ht.d.source = testSource
	ht.d.zone = time.UTC
	ht.d.key = key
	ht.d.remotePacer = newHistoryPacer(historyProfile(historyProfileStandard), mrand.New(mrand.NewPCG(1, 2)), time.UTC, now, time.Time{})
	ht.d.localPacer = newHistoryPacer(historyProfile(historyProfileLocal), mrand.New(mrand.NewPCG(3, 4)), time.UTC, now, time.Time{})
	ht.d.localPaceUsed = true
}

func TestBackoffResetMonotonicVersionAndReadFailure(t *testing.T) {
	ht := newResumeBackoffHistory(t)
	initResumeBackoffDriver(t, ht)
	now := ht.clock.Now()
	restUntil := now.Add(time.Hour)
	ht.d.backoffResetVersion = 2
	ht.d.remotePacer.mult = 10
	ht.d.remotePacer.notBefore, ht.d.remotePacer.waiting = restUntil, "resting"

	// Simulate an N-1 writer stripping backoff_reset_version back to 0.
	if err := updateStatus(ht.data, testSource, func(st *sourceStatus) {
		st.State, st.Until = "resting", restUntil
		st.BackoffResetVersion = 0
		st.Pace = resumeBackoffPace(10, "resting", restUntil)
	}); err != nil {
		t.Fatal(err)
	}
	if ht.d.backoffResetPending() {
		t.Fatal("smaller version on disk must not report a pending reset")
	}

	// Persisting pace states must backfill the driver's watermark without resetting the active rest or multiplier.
	ht.d.persistPaceStates()
	if ht.d.remotePacer.mult != 10 || !ht.d.remotePacer.notBefore.Equal(restUntil) || ht.d.remotePacer.waiting != "resting" {
		t.Fatalf("N-1 zeroed version caused spurious reset: mult=%v not_before=%v waiting=%q",
			ht.d.remotePacer.mult, ht.d.remotePacer.notBefore, ht.d.remotePacer.waiting)
	}
	if got := readStatus(ht.data)[testSource].BackoffResetVersion; got != 2 {
		t.Fatalf("backfilled version = %d, want 2", got)
	}

	// A subsequent legitimate resume now increments 2 -> 3, which strictly exceeds the watermark.
	mustCallResume(t, ht, `{"source":"chat","slow":false}`)
	if got := readStatus(ht.data)[testSource].BackoffResetVersion; got != 3 {
		t.Fatalf("version after resume = %d, want 3", got)
	}
	if !ht.d.backoffResetPending() {
		t.Fatal("strictly newer version 3 > 2 must report a pending reset")
	}
	ht.d.persistPaceStates()
	if ht.d.backoffResetVersion != 3 || ht.d.remotePacer.mult != 1 || !ht.d.remotePacer.notBefore.IsZero() {
		t.Fatalf("legitimate reset after N-1 backfill did not apply: ver=%d mult=%v not_before=%v",
			ht.d.backoffResetVersion, ht.d.remotePacer.mult, ht.d.remotePacer.notBefore)
	}

	// A corrupt/unreadable status.json must not report a pending reset or interrupt an active resting wait.
	path := historyStatusPath(ht.data)
	if err := os.WriteFile(path, []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if ht.d.backoffResetPending() {
		t.Fatal("corrupt status.json must not report a pending reset")
	}
	var sleeps int
	ht.d.sleep = func(ctx context.Context, d time.Duration) error {
		sleeps++
		return ht.clock.Sleep(ctx, d)
	}
	if err := ht.d.wait(context.Background(), ht.d.remotePacer, 2*historyWaitStep, "resting", historyReason{}); err != nil {
		t.Fatalf("wait resting with corrupt status.json: %v", err)
	}
	if sleeps != 2 {
		t.Fatalf("corrupt status.json interrupted resting wait: sleeps=%d, want 2", sleeps)
	}
}

func TestWaitAndPreparePacerObserveBackoffReset(t *testing.T) {
	t.Run("reset before wait resting skips sleep", func(t *testing.T) {
		ht := newResumeBackoffHistory(t)
		initResumeBackoffDriver(t, ht)
		ht.d.remotePacer.mult = 10
		ht.d.remotePacer.slowPending = true
		ht.d.remotePacer.slowUntil = ht.clock.Now().Add(2 * time.Hour)

		var sleeps int
		ht.d.sleep = func(ctx context.Context, d time.Duration) error {
			sleeps++
			return ht.clock.Sleep(ctx, d)
		}

		// Resume arrives before wait(..., "resting") starts.
		mustCallResume(t, ht, `{"source":"chat","slow":false}`)

		if err := ht.d.wait(context.Background(), ht.d.remotePacer, 45*time.Minute, "resting", historyReason{}); err != nil {
			t.Fatalf("wait resting: %v", err)
		}
		if sleeps != 0 {
			t.Fatalf("wait slept %d times after pre-existing reset, want 0", sleeps)
		}
		if ht.d.remotePacer.mult != 1 || !ht.d.remotePacer.notBefore.IsZero() || ht.d.remotePacer.waiting != "" {
			t.Fatalf("pacer not reset: mult=%v not_before=%v waiting=%q",
				ht.d.remotePacer.mult, ht.d.remotePacer.notBefore, ht.d.remotePacer.waiting)
		}
		if ht.d.remotePacer.floor(ht.clock.Now()) != 1 {
			t.Fatalf("slow floor still active: %v", ht.d.remotePacer.floor(ht.clock.Now()))
		}
		st := readStatus(ht.data)[testSource]
		if st.State != "running" || !st.Until.IsZero() || st.BackoffResetVersion != 1 {
			t.Fatalf("status after bypassed resting wait = %q until %v ver=%d", st.State, st.Until, st.BackoffResetVersion)
		}
		assertAdaptivePaceReset(t, "remote after bypassed wait", st.Pace)
	})

	t.Run("reset before preparePacer rest skips resting hold", func(t *testing.T) {
		ht := newResumeBackoffHistory(t)
		initResumeBackoffDriver(t, ht)
		now := ht.clock.Now()
		ht.d.remotePacer.mult = 10
		ht.d.remotePacer.batchLeft = 0 // triggers pc.rest(now) > 0

		mustCallResume(t, ht, `{"source":"chat","slow":false}`)

		at, hold := ht.d.preparePacer(ht.d.remotePacer, now)
		if hold != "" || !ht.d.remotePacer.notBefore.IsZero() || ht.d.remotePacer.mult != 1 {
			t.Fatalf("preparePacer returned hold=%q not_before=%v mult=%v after reset",
				hold, ht.d.remotePacer.notBefore, ht.d.remotePacer.mult)
		}
		if at.Sub(now) > time.Minute {
			t.Fatalf("preparePacer armed rest-length delay %v instead of base interval", at.Sub(now))
		}

		// Also cover an existing resting notBefore cleared by a newer reset before preparePacer.
		ht.d.remotePacer.mult = 8
		ht.d.remotePacer.notBefore, ht.d.remotePacer.waiting = now.Add(time.Hour), "resting"
		mustCallResume(t, ht, `{"source":"chat","slow":false}`)

		_, hold = ht.d.preparePacer(ht.d.remotePacer, now)
		if hold != "" || !ht.d.remotePacer.notBefore.IsZero() || ht.d.remotePacer.mult != 1 {
			t.Fatalf("preparePacer kept existing resting hold=%q not_before=%v mult=%v",
				hold, ht.d.remotePacer.notBefore, ht.d.remotePacer.mult)
		}
	})

	t.Run("concurrent reset during wait resting wakes early", func(t *testing.T) {
		ht := newResumeBackoffHistory(t)
		initResumeBackoffDriver(t, ht)
		ht.d.remotePacer.mult = 10
		ht.d.remotePacer.slowPending = true
		ht.d.remotePacer.slowUntil = ht.clock.Now().Add(2 * time.Hour)

		enteredSleep := make(chan struct{})
		resumeDone := make(chan struct{})
		var sleeps int
		ht.d.sleep = func(ctx context.Context, d time.Duration) error {
			sleeps++
			if sleeps == 1 {
				close(enteredSleep)
				<-resumeDone
			}
			return ht.clock.Sleep(ctx, d)
		}

		waitErr := make(chan error, 1)
		go func() {
			waitErr <- ht.d.wait(context.Background(), ht.d.remotePacer, 45*time.Minute, "resting", historyReason{})
		}()

		<-enteredSleep
		mustCallResume(t, ht, `{"source":"chat","slow":false}`)
		close(resumeDone)

		if err := <-waitErr; err != nil {
			t.Fatalf("concurrent wait resting: %v", err)
		}
		if sleeps != 1 {
			t.Fatalf("wait slept %d steps, want 1 before waking on reset", sleeps)
		}
		if ht.d.remotePacer.mult != 1 || !ht.d.remotePacer.notBefore.IsZero() || ht.d.remotePacer.floor(ht.clock.Now()) != 1 {
			t.Fatalf("pacer after concurrent wake: mult=%v not_before=%v floor=%v",
				ht.d.remotePacer.mult, ht.d.remotePacer.notBefore, ht.d.remotePacer.floor(ht.clock.Now()))
		}
		st := readStatus(ht.data)[testSource]
		if st.State != "running" || !st.Until.IsZero() {
			t.Fatalf("status after concurrent wake = %q until %v", st.State, st.Until)
		}
	})

	t.Run("reset does not interrupt paused or quiet waits", func(t *testing.T) {
		for _, state := range []string{"paused", "quiet"} {
			t.Run(state, func(t *testing.T) {
				ht := newResumeBackoffHistory(t)
				initResumeBackoffDriver(t, ht)
				ht.d.remotePacer.mult = 10
				ht.d.localPacer.mult = 8

				// One reset before entering wait, and another concurrently during sleep.
				mustCallResume(t, ht, `{"source":"chat","slow":false}`)

				enteredSleep := make(chan struct{})
				resumeDone := make(chan struct{})
				var sleeps int
				ht.d.sleep = func(ctx context.Context, d time.Duration) error {
					sleeps++
					if sleeps == 1 {
						close(enteredSleep)
						<-resumeDone
					}
					return ht.clock.Sleep(ctx, d)
				}

				waitErr := make(chan error, 1)
				go func() {
					waitErr <- ht.d.wait(context.Background(), ht.d.remotePacer, 3*historyWaitStep, state, historyReason{})
				}()

				<-enteredSleep
				mustCallResume(t, ht, `{"source":"chat","slow":false}`)
				close(resumeDone)

				if err := <-waitErr; err != nil {
					t.Fatalf("wait %s: %v", state, err)
				}
				if sleeps != 3 {
					t.Fatalf("%s wait interrupted early: sleeps=%d, want 3", state, sleeps)
				}
				if ht.d.remotePacer.mult != 1 || ht.d.localPacer.mult != 1 {
					t.Fatalf("%s wait did not adopt mult reset: remote=%v local=%v",
						state, ht.d.remotePacer.mult, ht.d.localPacer.mult)
				}
			})
		}
	})

	t.Run("reset before first call cancels pending slow start", func(t *testing.T) {
		ht := newResumeBackoffHistory(t)
		initResumeBackoffDriver(t, ht)
		ht.d.remotePacer.mult = 10
		ht.d.remotePacer.slowPending = true
		ht.d.remotePacer.ready = true

		// Slow start was armed, then explicit slow:false arrived before the first call ran.
		mustCallResume(t, ht, `{"source":"chat","slow":false}`)

		_, err := ht.d.call(context.Background(), ht.d.remotePacer, "history", testSource, "a", false,
			func(context.Context) (int, string, string, error) {
				return 1, "ok", "", nil
			})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		if ht.d.remotePacer.slowPending || !ht.d.remotePacer.slowUntil.IsZero() || ht.d.remotePacer.floor(ht.clock.Now()) != 1 {
			t.Fatalf("slow start was still activated after reset: pending=%v until=%v floor=%v",
				ht.d.remotePacer.slowPending, ht.d.remotePacer.slowUntil, ht.d.remotePacer.floor(ht.clock.Now()))
		}
		st := readStatus(ht.data)[testSource]
		if st.SlowPending || !st.SlowUntil.IsZero() {
			t.Fatalf("status.json recorded slow start after reset: pending=%v until=%v", st.SlowPending, st.SlowUntil)
		}
	})
}
