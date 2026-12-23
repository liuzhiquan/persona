package recordingext

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/recording/capturelive"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/echo"
	"github.com/nwverse/persona/server/extensions/recording/livealgo"
	"github.com/nwverse/persona/server/extensions/recording/transcribeport"
)

const (
	finalEveryDefault    = time.Minute
	finalGapWaitDefault  = 30 * time.Minute
	finalReplayWindowPCM = 1 << 20
	finalReplayFramePCM  = 64 << 10
	finalReplayJobWait   = 5 * time.Minute
	finalNoRunnerTimeout = 30 * time.Second
)

type finalRetryConfig struct {
	normal      []time.Duration
	unreachable []time.Duration
}

var defaultFinalRetries = finalRetryConfig{
	normal:      []time.Duration{time.Minute, 5 * time.Minute},
	unreachable: []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour},
}

type finalStat struct {
	running bool
	nextAt  time.Time
	fails   int
}

// finalCoordinator schedules the final transcription pass of hub-transcribed
// recordings. It is the extension-side replacement of the legacy finalPasses
// loop: scans are coalesced, retries are bounded, and drain waits for active
// passes before cutting over.
type finalCoordinator struct {
	app   *runtimeApp
	wake  chan struct{}
	ticks <-chan time.Time

	mu     sync.Mutex
	paused bool
	active int
	idle   chan struct{}
	stats  map[string]*finalStat
	retry  finalRetryConfig
}

func newFinalCoordinator(app *runtimeApp, ticks <-chan time.Time) *finalCoordinator {
	return &finalCoordinator{
		app: app, wake: make(chan struct{}, 1), ticks: ticks,
		stats: map[string]*finalStat{}, retry: defaultFinalRetries,
	}
}

func (f *finalCoordinator) kick() {
	if f == nil {
		return
	}
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *finalCoordinator) start(ctx context.Context) {
	if f == nil {
		return
	}
	f.kick()
	go f.loop(ctx)
}

func (f *finalCoordinator) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.wake:
			f.run(ctx)
		case <-f.ticks:
			f.run(ctx)
		}
	}
}

func (f *finalCoordinator) run(ctx context.Context) {
	f.mu.Lock()
	if f.paused || ctx.Err() != nil {
		f.mu.Unlock()
		return
	}
	f.active++
	if f.active == 1 {
		f.idle = make(chan struct{})
	}
	f.mu.Unlock()
	defer f.finish()

	if f.app == nil || f.app.store == nil || f.app.docs == nil {
		return
	}
	ids, err := f.listIDs(ctx)
	if err != nil {
		return
	}
	now := time.Now()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		state, err := f.app.recordingState(ctx, id)
		if err != nil || state == nil || state.Meta == nil || state.Transcription == nil {
			continue
		}
		if !state.HubTranscribed || state.Trimmed || state.Transcription.Mode != "hub" {
			continue
		}
		t := state.Transcription
		if t.State == "final" || t.State == "failed" {
			continue
		}
		complete := state.Meta.Complete || state.Meta.Stopped() || !t.CompleteAt.IsZero()
		stale := !complete && !state.Meta.Updated.IsZero() && now.Sub(state.Meta.Updated) >= livealgo.FeedStale
		if !complete && !stale {
			continue
		}
		f.mu.Lock()
		st := f.stats[id]
		if st == nil {
			st = &finalStat{}
			f.stats[id] = st
		}
		busy := st.running || now.Before(st.nextAt)
		f.mu.Unlock()
		if busy {
			continue
		}
		f.markRunning(id, true)
		f.runPass(ctx, id, state)
		f.markRunning(id, false)
	}
}

func (f *finalCoordinator) listIDs(ctx context.Context) ([]string, error) {
	var out []string
	cursor := ""
	for {
		page, err := f.app.store.List(ctx, kbdoc.ListQuery{Cursor: cursor, Limit: kbdoc.MaxListLimit})
		if err != nil {
			return nil, err
		}
		for _, snap := range page.Items {
			if snap.DomainID != "" {
				out = append(out, string(snap.DomainID))
			}
		}
		if !page.More || page.Next == "" {
			return out, nil
		}
		cursor = page.Next
	}
}

func (f *finalCoordinator) markRunning(id string, running bool) {
	f.mu.Lock()
	st := f.stats[id]
	if st == nil {
		st = &finalStat{}
		f.stats[id] = st
	}
	st.running = running
	f.mu.Unlock()
}

func (f *finalCoordinator) runPass(ctx context.Context, id string, state *docwriter.RecordingState) {
	t := state.Transcription
	if t.FinalFrom.IsZero() || t.State == "live" || t.State == "" {
		now := time.Now().UTC()
		_ = f.app.updateTranscription(ctx, id, func(tr *docwriter.TranscriptionInfo) (bool, error) {
			if tr.Mode != "hub" || tr.State == "final" || tr.State == "failed" {
				return false, nil
			}
			if tr.FinalFrom.IsZero() {
				tr.FinalFrom = now
			}
			if tr.State == "" || tr.State == "live" {
				tr.State = "finishing"
			}
			tr.FinalTries++
			return true, nil
		})
		t, _ = f.refreshTranscription(ctx, id)
	}
	passCtx, cancel := context.WithTimeout(ctx, finalReplayJobWait)
	defer cancel()
	var result *capturelive.FinalResult
	var passErr error
	if f.app.capture != nil && f.app.transcribe != nil {
		runner := &finalReplayRunner{client: f.app.transcribe}
		result, passErr = f.app.capture.RunFinalPass(passCtx, id, runner)
	}
	if passErr != nil {
		f.retryOrFinalize(ctx, id, state, t, passErr)
		return
	}
	f.finalize(ctx, id, state, t, result, "")
}

func (f *finalCoordinator) refreshTranscription(ctx context.Context, id string) (*docwriter.TranscriptionInfo, error) {
	st, err := f.app.recordingState(ctx, id)
	if err != nil || st == nil {
		return nil, err
	}
	return st.Transcription, nil
}

func (f *finalCoordinator) retryOrFinalize(ctx context.Context, id string, state *docwriter.RecordingState, t *docwriter.TranscriptionInfo,
	passErr error) {
	if ctx.Err() != nil {
		return
	}
	tries := 1
	if t != nil {
		tries = t.FinalTries
	}
	waits := f.retry.normal
	if tries < 1 {
		tries = 1
	}
	if tries <= len(waits) {
		f.mu.Lock()
		if st := f.stats[id]; st != nil {
			st.nextAt = time.Now().Add(waits[tries-1])
		}
		f.mu.Unlock()
		_ = passErr
		return
	}
	f.finalize(ctx, id, state, t, nil, "failed")
}

func (f *finalCoordinator) finalize(ctx context.Context, id string, state *docwriter.RecordingState,
	t *docwriter.TranscriptionInfo, res *capturelive.FinalResult, forcedState string) {
	var segs []docwriter.HubSegment
	timing := "spread"
	if res != nil {
		timing = string(res.Timing)
		if timing == "" {
			timing = "spread"
		}
		for _, sg := range res.Segments {
			segs = append(segs, docwriter.HubSegment{
				Start: sg.Start, End: sg.End, Text: sg.Text, N: sg.N,
				Source: "hub", Echo: sg.Echo, Speaker: string(sg.Speaker), SpeakerUnsure: sg.SpeakerUnsure,
			})
		}
	} else {
		doc, err := f.app.readHubTranscript(ctx, id)
		if err == nil {
			if doc.Timing != "" {
				timing = doc.Timing
			}
			segs = append(segs, doc.Segments...)
		}
	}
	// Mark Persona's echo against the persisted speaking spans.
	var tl echo.Timeline
	if t != nil && t.Timeline != nil {
		for _, sp := range t.Timeline.Speaking {
			tl.Speaking = append(tl.Speaking, echo.Span{Start: sp.Start, End: sp.End, Text: sp.Text})
		}
	}
	for i, sg := range segs {
		if !sg.Echo {
			segs[i].Echo = echo.Of(tl, sg.Start, sg.End, sg.Text)
		}
	}
	if len(segs) > 0 {
		if _, err := f.app.writeHubTranscriptFinal(ctx, id, timing, segs); err != nil {
			// A deleted/trimmed recording simply has nothing left to store.
			if !errors.Is(err, docwriter.ErrNotFound) {
				return
			}
		}
	}
	now := time.Now().UTC()
	_ = f.app.updateTranscription(ctx, id, func(tr *docwriter.TranscriptionInfo) (bool, error) {
		tr.State = "final"
		if len(segs) == 0 || forcedState == "failed" {
			tr.State = "failed"
		}
		tr.FinalAt = now
		tr.Problem = ""
		tr.Fallback = false
		if tr.FinalFrom.IsZero() {
			tr.FinalFrom = now
		}
		return true, nil
	})
	if f.app.capture != nil && len(segs) > 0 {
		_ = f.app.capture.FinalizeAudio(ctx, id)
	}
	if f.app.background != nil {
		f.app.background.wakeUp()
	}
	f.mu.Lock()
	delete(f.stats, id)
	f.mu.Unlock()
}

func (f *finalCoordinator) finish() {
	f.mu.Lock()
	f.active--
	if f.active == 0 && f.idle != nil {
		close(f.idle)
		f.idle = nil
	}
	f.mu.Unlock()
}

func (f *finalCoordinator) drain(ctx context.Context) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	f.paused = true
	if f.active == 0 {
		f.mu.Unlock()
		return nil
	}
	idle := f.idle
	f.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *finalCoordinator) resume() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.paused = false
	for _, st := range f.stats {
		st.nextAt = time.Time{}
	}
	f.mu.Unlock()
	f.kick()
}

func (f *finalCoordinator) status() (paused bool, active int) {
	if f == nil {
		return true, 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused, f.active
}

// finalReplayRunner dials one replay transcription job for each PCM window
// capturelive.RunFinalPass hands it and returns the job's windows.
type finalReplayRunner struct {
	client *transcribeport.Client
}

func (r *finalReplayRunner) RunAt(ctx context.Context, id string, fromSamples int64, pcm []byte) ([]livealgo.FinalWindow, error) {
	if r.client == nil {
		return nil, errors.New("transcription client is not configured")
	}
	sess, err := r.client.Dial(ctx)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	at := float64(fromSamples) / float64(livealgo.AudioRate)
	start := wire.TranscriptionFrame{
		Type: wire.TFStart, Mode: wire.TranscriptionReplay, Speed: 4,
		At: &at,
	}
	if err := sess.Send(ctx, start); err != nil {
		return nil, err
	}
	exact := false
	for {
		frame, err := sess.Read(ctx)
		if err != nil {
			return nil, err
		}
		switch frame.Type {
		case wire.TFReady:
			for _, feat := range frame.Features {
				if feat == wire.TranscriptionExactTimes {
					exact = true
				}
			}
			goto sendAudio
		case wire.TFError:
			if frame.Fatal {
				return nil, fmt.Errorf("transcription replay: %s", frame.Code)
			}
		case wire.TFDone:
			return nil, errors.New("transcription replay ended before ready")
		}
	}
sendAudio:
	for off := 0; off < len(pcm); off += finalReplayFramePCM {
		end := min(off+finalReplayFramePCM, len(pcm))
		if err := sess.SendAudio(ctx, pcm[off:end]); err != nil {
			return nil, err
		}
	}
	if err := sess.Send(ctx, wire.TranscriptionFrame{Type: wire.TFEnd}); err != nil {
		return nil, err
	}
	var windows []livealgo.FinalWindow
	var cur []livealgo.TranscriptSegment
	chunkEnd := at + float64(len(pcm)/2)/float64(livealgo.AudioRate)
	for {
		frame, err := sess.Read(ctx)
		if err != nil {
			return nil, err
		}
		switch frame.Type {
		case wire.TFSentence:
			if frame.Start == nil || frame.End == nil || frame.Text == nil {
				continue
			}
			cur = append(cur, livealgo.TranscriptSegment{
				Start: *frame.Start, End: max(*frame.End, *frame.Start), Text: *frame.Text, Source: "hub",
			})
		case wire.TFWindow:
			from, to := at, chunkEnd
			if frame.From != nil {
				from = *frame.From
			}
			if frame.To != nil {
				to = *frame.To
			}
			windows = append(windows, livealgo.FinalWindow{
				From: from, To: to, Kept: frame.Kept, Exact: exact, Sentences: cur,
			})
			cur = nil
		case wire.TFDone:
			if len(cur) > 0 {
				windows = append(windows, livealgo.FinalWindow{
					From: at, To: chunkEnd, Exact: exact, Sentences: cur,
				})
			}
			return windows, nil
		case wire.TFError:
			if frame.Fatal {
				return nil, fmt.Errorf("transcription replay: %s", frame.Code)
			}
		}
	}
}

// Document-store adapters used by the final pass. Isolated tests construct
// runtimeApp with a minimal recordingDocs; a missing optional reader degrades
// instead of panicking.
func (a *runtimeApp) recordingState(ctx context.Context, id string) (*docwriter.RecordingState, error) {
	if a == nil || a.docs == nil {
		return nil, docwriter.ErrNotFound
	}
	st, ok := a.docs.(interface {
		ReadRecordingState(context.Context, string) (*docwriter.RecordingState, error)
	})
	if !ok || st == nil {
		return nil, docwriter.ErrNotFound
	}
	return st.ReadRecordingState(ctx, id)
}

func (a *runtimeApp) updateTranscription(ctx context.Context, id string, fn func(*docwriter.TranscriptionInfo) (bool, error)) error {
	if a == nil || a.docs == nil {
		return docwriter.ErrNotFound
	}
	st, ok := a.docs.(interface {
		UpdateTranscription(context.Context, string, func(*docwriter.TranscriptionInfo) (bool, error)) error
	})
	if !ok || st == nil {
		return docwriter.ErrNotFound
	}
	return st.UpdateTranscription(ctx, id, fn)
}

func (a *runtimeApp) readHubTranscript(ctx context.Context, id string) (docwriter.HubTranscript, error) {
	if a == nil || a.docs == nil {
		return docwriter.HubTranscript{}, docwriter.ErrNotFound
	}
	st, ok := a.docs.(interface {
		ReadHubTranscript(context.Context, string) (docwriter.HubTranscript, error)
	})
	if !ok || st == nil {
		return docwriter.HubTranscript{}, docwriter.ErrNotFound
	}
	return st.ReadHubTranscript(ctx, id)
}

func (a *runtimeApp) writeHubTranscriptFinal(ctx context.Context, id, timing string, segs []docwriter.HubSegment) (docwriter.HubTranscript, error) {
	if a == nil || a.docs == nil {
		return docwriter.HubTranscript{}, docwriter.ErrNotFound
	}
	st, ok := a.docs.(interface {
		WriteHubTranscriptFinal(context.Context, string, string, []docwriter.HubSegment) (docwriter.HubTranscript, error)
	})
	if !ok || st == nil {
		return docwriter.HubTranscript{}, docwriter.ErrNotFound
	}
	return st.WriteHubTranscriptFinal(ctx, id, timing, segs)
}
