package recordingext

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/recording/audioport"
	"github.com/nwverse/persona/server/extensions/recording/capturelive"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/kbport"
	"github.com/nwverse/persona/server/extensions/recording/livealgo"
	"github.com/nwverse/persona/server/extensions/recording/meetingroom"
	"github.com/nwverse/persona/server/extensions/recording/sessionport"
	"github.com/nwverse/persona/server/extensions/recording/summarywriter"
	"github.com/nwverse/persona/server/extensions/recording/transcribeport"
)

const (
	purposeMeetingMinutes = "meeting.minutes"
	purposeKBCompress     = "kb.compress"
	purposeMeetingTitle   = "meeting.title"
	purposeMeetingAnswer  = "meeting.answer"
	purposeMeetingRoom    = "meeting.room"
	liveProjectionFile    = "live.json"
	hostEventWait         = 5 * time.Second
)

var errHostCapability = errors.New("recording host capability is unavailable")

// runtimeApp is the fully initialized dependency graph. The HTTP gateway does
// not publish its handler until this value is complete.
type runtimeApp struct {
	kb             *kbport.Client
	store          kbport.Store
	sessions       *sessionport.Client
	audio          *audioport.Client
	transcribe     *transcribeport.Client
	docs           recordingDocs
	summaries      *summarywriter.Service
	rooms          *meetingroom.Service
	capture        *capturelive.Service
	background     *backgroundRunner
	final          *finalCoordinator
	hub            *ext.Hub
	apiBroadcast   func(context.Context, string, any) error
	finalKick      func(context.Context, string)
	policySnapshot func(context.Context, string) (sessionport.PolicySnapshot, error)
	phoneMu        sync.Mutex
	phones         map[string]*phoneAudioSocket
	phoneLockMu    sync.Mutex
	phoneLocks     map[string]*phoneIDLock
	api            http.Handler

	gate admissionGate

	// Ask bookkeeping: in-flight answer channels by recording/ask.
	askMu      sync.Mutex
	askRunning map[askRunKey]chan struct{}

	// Tunables (zero uses the production defaults; tests may shorten them).
	ownerName    string
	zone         *time.Location
	stopGrace    time.Duration
	askHold      time.Duration
	askTimeout   time.Duration
	askLiveWait  time.Duration
	askLivePoll  time.Duration
	guardKeep    time.Duration
	guardAutoEnd time.Duration
}

// phoneIDLock is a reference-counted per-recording mutex serializing phone
// audio writes with stop-driven closure.
type phoneIDLock struct {
	mu   sync.Mutex
	refs int
}

func (a *runtimeApp) lockPhoneID(id string) func() {
	a.phoneLockMu.Lock()
	if a.phoneLocks == nil {
		a.phoneLocks = map[string]*phoneIDLock{}
	}
	l := a.phoneLocks[id]
	if l == nil {
		l = &phoneIDLock{}
		a.phoneLocks[id] = l
	}
	l.refs++
	a.phoneLockMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		a.phoneLockMu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(a.phoneLocks, id)
		}
		a.phoneLockMu.Unlock()
	}
}

// kickFinal wakes the final-pass coordinator for id (set by C5c2 PR C). The
// hook is optional so media routes can run in isolation.
func (a *runtimeApp) kickFinal(ctx context.Context, id string) {
	if a != nil && a.finalKick != nil {
		a.finalKick(ctx, id)
	}
}

func newRuntimeApp(hub *ext.Hub, token string) (*runtimeApp, error) {
	kb, err := kbport.FromEnv()
	if err != nil {
		return nil, err
	}
	sessions, err := sessionport.FromEnv()
	if err != nil {
		return nil, err
	}
	audio, err := audioport.FromEnv()
	if err != nil {
		return nil, err
	}
	transcribe, err := transcribeport.FromEnv()
	if err != nil {
		return nil, err
	}

	store := &recordingKBStore{Client: kb}
	docs := docwriter.New(store)
	app := &runtimeApp{
		kb: kb, store: store, sessions: sessions, audio: audio, transcribe: transcribe,
		docs: docs, hub: hub, zone: time.UTC,
		apiBroadcast: func(ctx context.Context, event string, payload any) error {
			return hub.APIBroadcast(ctx, event, payload)
		},
		policySnapshot: sessions.PolicySnapshot,
	}
	notifier := summaryNotifier{app: app}
	summaries := summarywriter.New(store, &hostModel{sessions: sessions},
		summarywriter.WithNotifier(summarywriter.Notifier{
			OnMinutesWritten:  notifier.OnMinutesWritten,
			OnMinutesFailed:   notifier.OnMinutesFailed,
			OnDayRecapWritten: notifier.OnDayRecapWritten,
		}),
		summarywriter.WithZone(time.UTC),
		summarywriter.WithPushChannels("app", "feishu", "channels"),
	)
	app.summaries = summaries
	agent := &sessionAgentPort{app: app}
	settings := &sessionSettings{app: app}
	finder := &sessionFollowupFinder{app: app}
	rooms := meetingroom.New(
		meetingroom.WithSessions(sessions),
		meetingroom.WithDocs(docs),
		meetingroom.WithSummaries(summaries),
		meetingroom.WithTitles(summaries),
		meetingroom.WithAgents(agent),
		meetingroom.WithSettings(settings),
		meetingroom.WithFollowupFinder(finder),
		meetingroom.WithNotifier(&sessionMeetingNotifier{app: app}),
		meetingroom.WithEventSink(publishMeetingEvent(hub)),
	)
	app.rooms = rooms
	capture, err := capturelive.New(
		capturelive.WithToken(token),
		capturelive.WithAudioClient(audio),
		capturelive.WithTranscriptionClient(transcribe),
		capturelive.WithDocWriter(docs),
		capturelive.WithOwnerAskedHandler(docs.MarkCaptureOwnerAsked),
		capturelive.WithCaptionAskHandler(app.captionAsk),
		capturelive.WithLiveEventSink(publishFeedEvent(hub)),
		capturelive.WithHubSegments(func(ctx context.Context, id string) ([]livealgo.TranscriptSegment, error) {
			h, err := docs.ReadHubTranscript(ctx, id)
			if err != nil {
				return nil, err
			}
			out := make([]livealgo.TranscriptSegment, 0, len(h.Segments))
			for _, sg := range h.Segments {
				out = append(out, livealgo.TranscriptSegment{
					Start: sg.Start, End: sg.End, Text: sg.Text, N: sg.N, Source: sg.Source,
					Echo: sg.Echo, Speaker: livealgo.SpeakerID(sg.Speaker), SpeakerUnsure: sg.SpeakerUnsure,
				})
			}
			return out, nil
		}),
	)
	if err != nil {
		return nil, err
	}
	app.capture = capture
	ticker := time.NewTicker(backgroundPoll)
	app.background = newBackgroundRunner(summaries, ticker.C)
	finalTicker := time.NewTicker(finalEveryDefault)
	app.final = newFinalCoordinator(app, finalTicker.C)
	app.finalKick = func(context.Context, string) { app.final.kick() }
	app.api = newRecordingAPI(app)
	return app, nil
}

func (a *runtimeApp) drainStatus() wire.DrainResult {
	captureQuiescing, captureActive := true, 0
	if a.capture != nil {
		st := a.capture.Status()
		captureQuiescing, captureActive = st.Quiescing, st.Active
	}
	bgPaused, bgActive := true, 0
	if a.background != nil {
		bgPaused, bgActive = a.background.status()
	}
	finPaused, finActive := a.final.status()
	gateQuiescing, gateActive := a.gate.status()
	captureStatus := struct {
		Quiescing bool
		Active    int
	}{captureQuiescing, captureActive}
	totalActive := captureStatus.Active + bgActive + finActive + gateActive
	quiescent := captureStatus.Quiescing && bgPaused && finPaused && gateQuiescing
	drained := quiescent && totalActive == 0
	return wire.DrainResult{
		Drained:       drained,
		SafeToCutover: drained,
		Committing:    totalActive > 0,
	}
}

// resumeAdmission reopens every admission gate after a canceled or timed-out
// drain and coalesces a rescan so retained work is picked up on the same
// instance.
func (a *runtimeApp) resumeAdmission() {
	if a.capture != nil {
		a.capture.Resume()
	}
	if a.background != nil {
		a.background.resume()
	}
	a.final.resume()
	a.gate.resume()
}

// recordingKBStore adds the controlled live-log projection to the eight Store
// methods promoted from the bridge client. All other live fields (asks,
// topics, highlights and delivery markers) are preserved as raw JSON.
type recordingKBStore struct {
	*kbport.Client
}

func (s *recordingKBStore) SaveLiveProjection(ctx context.Context, id kbdoc.DomainID, segments []docwriter.Segment) error {
	found, raw, sha, err := s.AuxRead(ctx, string(id), liveProjectionFile)
	if err != nil {
		return err
	}
	top := make(map[string]json.RawMessage)
	if found && len(raw) > 0 {
		if err := json.Unmarshal(raw, &top); err != nil {
			return err
		}
	}
	encodedSegments, err := json.Marshal(segments)
	if err != nil {
		return err
	}
	encodedBytes, err := json.Marshal(liveTextBytes(segments))
	if err != nil {
		return err
	}
	top["segments"] = encodedSegments
	top["bytes"] = encodedBytes
	next, err := json.Marshal(top)
	if err != nil {
		return err
	}
	_, _, err = s.AuxWrite(ctx, string(id), liveProjectionFile, next, sha, !found)
	return err
}

func liveTextBytes(segments []docwriter.Segment) int {
	total := 0
	for _, segment := range segments {
		total += len(segment.Text)
	}
	return total
}

type liveAPIEvent struct {
	RecordingID string           `json:"recording_id"`
	Changed     []string         `json:"changed,omitempty"`
	Revs        map[string]int64 `json:"revs,omitempty"`
}

func publishMeetingEvent(hub *ext.Hub) meetingroom.EventSink {
	return func(ev meetingroom.MeetingEvent) {
		ctx, cancel := context.WithTimeout(context.Background(), hostEventWait)
		defer cancel()
		_ = hub.APIBroadcast(ctx, "meeting_live", liveAPIEvent{
			RecordingID: ev.RecordingID, Changed: ev.Changed, Revs: ev.Revs,
		})
	}
}

type feedAPIEvent struct {
	RecordingID string `json:"recording_id"`
	capturelive.FeedEvent
}

func publishFeedEvent(hub *ext.Hub) func(string, capturelive.FeedEvent) {
	return func(id string, ev capturelive.FeedEvent) {
		ctx, cancel := context.WithTimeout(context.Background(), hostEventWait)
		defer cancel()
		_ = hub.APIBroadcast(ctx, "meeting_live", feedAPIEvent{RecordingID: id, FeedEvent: ev})
	}
}

// publishLiveEvent announces that recording id's live-view parts changed with
// their current revisions. It runs after the durable write it describes.
func (a *runtimeApp) publishLiveEvent(id string, changed []string, revs map[string]int64) {
	if a == nil || len(changed) == 0 {
		return
	}
	broadcast := a.apiBroadcast
	if broadcast == nil && a.hub != nil {
		broadcast = a.hub.APIBroadcast
	}
	if broadcast == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hostEventWait)
	defer cancel()
	_ = broadcast(ctx, "meeting_live", liveAPIEvent{
		RecordingID: id, Changed: changed, Revs: revs,
	})
}
