package docwriter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/kbport"
)

// Live logging limits, mirrored from the legacy writers.
const (
	MaxLiveRequest   = 200
	MaxLiveText      = 4000
	maxLivePositions = 20000
	maxLiveBytes     = 4 << 20
	liveProjection   = "live.json"
)

// liveSegment is one finished live sentence kept by position.
type liveSegment struct {
	Start  float64 `json:"start"`
	End    float64 `json:"end"`
	Text   string  `json:"text"`
	Source string  `json:"source,omitempty"`
}

// LiveSegment is the exported alias of one live sentence.
type LiveSegment = liveSegment

type askSource struct {
	Kind  string    `json:"kind"`
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	When  string    `json:"when,omitempty"`
	Start time.Time `json:"start,omitzero"`
	End   time.Time `json:"end,omitzero"`
}

// AskSource is the exported alias of a source an answer drew on.
type AskSource = askSource

// AskAttempt is the exported alias of one room ask attempt.
type AskAttempt = askAttempt

type askAttempt struct {
	K      int       `json:"k"`
	MsgID  string    `json:"msg_id"`
	Base   int       `json:"base"`
	SentAt time.Time `json:"sent_at,omitzero"`
}

// liveAsk mirrors recordingwire.LiveAsk.
type liveAsk struct {
	ID             string        `json:"id"`
	Question       string        `json:"question"`
	QuestionSent   string        `json:"question_sent,omitempty"`
	QuestionSource string        `json:"question_source"`
	At             *float64      `json:"at,omitempty"`
	LiveNext       *int          `json:"live_next,omitempty"`
	State          string        `json:"state"`
	Answer         string        `json:"answer"`
	Lang           string        `json:"lang"`
	Speak          bool          `json:"speak"`
	Sources        []askSource   `json:"sources"`
	Error          string        `json:"error,omitempty"`
	AskedAt        time.Time     `json:"asked_at"`
	AnsweredAt     *time.Time    `json:"answered_at,omitempty"`
	Fed            bool          `json:"fed,omitempty"`
	Via            string        `json:"via,omitempty"`
	Spoken         bool          `json:"spoken,omitempty"`
	Heard          []liveSegment `json:"heard,omitempty"`
	Attempts       []askAttempt  `json:"attempts,omitempty"`
	Captions       bool          `json:"captions,omitempty"`
}

// LiveAsk is the exported alias of a persisted live ask.
type LiveAsk = liveAsk

type liveTopic struct {
	Title string   `json:"title"`
	State string   `json:"state"`
	At    *float64 `json:"at,omitempty"`
	Note  string   `json:"note,omitempty"`
}

// LiveTopic is the exported alias of a meeting topic.
type LiveTopic = liveTopic

type liveHighlight struct {
	Text string  `json:"text"`
	At   float64 `json:"at"`
	End  float64 `json:"end"`
}

// LiveHighlight is the exported alias of a resolved highlight.
type LiveHighlight = liveHighlight

// liveDoc is live.json: the live log of an attended meeting and what became of it.
type liveDoc struct {
	Segments      []liveSegment   `json:"segments"`
	Bytes         int             `json:"bytes"`
	Fed           int             `json:"fed"`
	FedTo         *SessionRef     `json:"fed_to,omitempty"`
	FedAt         time.Time       `json:"fed_at,omitzero"`
	EndedAt       time.Time       `json:"ended_at,omitzero"`
	EndFed        bool            `json:"end_fed,omitempty"`
	Problem       string          `json:"problem,omitempty"`
	Full          bool            `json:"full,omitempty"`
	Asks          []liveAsk       `json:"asks,omitempty"`
	AsksRev       int64           `json:"asks_rev,omitempty"`
	Topics        []liveTopic     `json:"topics,omitempty"`
	TopicsAt      time.Time       `json:"topics_at,omitzero"`
	TopicsRev     int64           `json:"topics_rev,omitempty"`
	Highlights    []liveHighlight `json:"highlights,omitempty"`
	HighlightsAt  time.Time       `json:"highlights_at,omitzero"`
	HighlightsRev int64           `json:"highlights_rev,omitempty"`
}

// Live is the exported alias of the live.json document.
type Live = liveDoc

// LiveContext is one consistent read of the inputs the live view needs.
type liveContext struct {
	Meta          *Meta
	HasMeeting    bool
	Room          *roomInfo
	Private       *bool
	Followup      *followupInfo
	Transcription *transcriptionInfo
	Revs          map[string]int64
	Live          Live
}

// LiveContext is the exported alias of the live view's read model.
type LiveContext = liveContext

// LiveView is the derived view fields shared by POST/GET …/live.
type liveViewInfo struct {
	Attendance       string
	AttendingSession *SessionRef
	Fed              int
	Problem          string
	Private          *bool
	Room             *roomView
	Followup         *followupView
	Revs             map[string]int64
	Transcription    *transcriptionView
	Full             bool
	HasConv          bool
	RoomMeeting      bool
	Attending        bool
	Complete         bool
	Stopped          bool
}

// LiveViewInfo is the exported alias of the derived live view.
type LiveViewInfo = liveViewInfo

type roomView struct {
	State     string `json:"state"`
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Problem   string `json:"problem,omitempty"`
}

// RoomView is the exported alias of the room view.
type RoomView = roomView

type followupView struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
}

// FollowupView is the exported alias of the follow-up view.
type FollowupView = followupView

type transcriptionView struct {
	Mode      string        `json:"mode"`
	State     string        `json:"state,omitempty"`
	Gaps      *[][2]float64 `json:"gaps,omitempty"`
	Problem   string        `json:"problem,omitempty"`
	Fallback  bool          `json:"fallback,omitempty"`
	FinalDone *float64      `json:"final_done,omitempty"`
	End       *float64      `json:"end,omitempty"`
}

// TranscriptionView is the exported alias of the transcription view.
type TranscriptionView = transcriptionView

func (r *rawMeeting) roomView() *roomView {
	rm, _ := r.room()
	if rm == nil {
		return nil
	}
	v := &roomView{State: rm.State}
	if v.State == "" {
		v.State = "none"
	}
	if v.State == "unavailable" {
		v.Problem = rm.Problem
	}
	if v.State != "none" && v.State != "deleted" && rm.Started && rm.SessionID != "" {
		v.MachineID, v.SessionID = rm.MachineID, rm.SessionID
	}
	return v
}

func (r *rawMeeting) followupView() *followupView {
	f, _ := r.followup()
	if f == nil || f.Pending || f.SessionID == "" {
		return nil
	}
	return &followupView{MachineID: f.MachineID, SessionID: f.SessionID}
}

func (r *rawMeeting) transcriptionView() *transcriptionView {
	t, _ := r.transcription()
	if t == nil || t.Mode == "" {
		return nil
	}
	if !t.hub() {
		return &transcriptionView{Mode: t.Mode}
	}
	gaps := append([][2]float64{}, t.Gaps...)
	state := t.State
	if state == "" {
		state = "live"
	}
	v := &transcriptionView{Mode: t.Mode, State: state, Gaps: &gaps, Problem: t.Problem, Fallback: t.Fallback}
	if t.State == "finishing" && !t.FinalFrom.IsZero() && t.End > 0 {
		done := min(max(t.FinalDone, 0), t.End)
		end := t.End
		v.FinalDone, v.End = &done, &end
	}
	return v
}

// NewLiveContext derives the live view fields from a read model.
func (c *LiveContext) ViewInfo() LiveViewInfo {
	r := &rawMeeting{meta: c.Meta, meeting: map[string]json.RawMessage{}}
	if c.Room != nil {
		if raw, err := json.Marshal(c.Room); err == nil {
			r.meeting["room"] = raw
		}
	}
	if c.Followup != nil {
		if raw, err := json.Marshal(c.Followup); err == nil {
			r.meeting["followup"] = raw
		}
	}
	if c.Transcription != nil {
		if raw, err := json.Marshal(c.Transcription); err == nil {
			r.meeting["transcription"] = raw
		}
	}
	out := liveViewInfo{
		Attendance:    r.attendanceRole(),
		Fed:           min(c.Live.Fed, len(c.Live.Segments)),
		Private:       c.Private,
		Room:          r.roomView(),
		Followup:      r.followupView(),
		Transcription: r.transcriptionView(),
		Revs:          map[string]int64{},
		RoomMeeting:   r.roomMeeting(),
		Attending:     r.attending(),
		Complete:      c.Meta != nil && c.Meta.Complete,
		Stopped:       c.Meta != nil && c.Meta.Stopped(),
		Full:          c.Live.Full,
		HasConv:       c.HasMeeting,
	}
	for k, v := range c.Revs {
		out.Revs[k] = v
	}
	out.Revs["asks"] = c.Live.AsksRev
	out.Revs["lines"] = int64(len(c.Live.Segments))
	out.Revs["topics"] = c.Live.TopicsRev
	out.Revs["highlights"] = c.Live.HighlightsRev
	if c.Transcription != nil && c.Transcription.End != 0 {
		// no-op: revision comes from meeting.json revs
	}
	if out.RoomMeeting {
		if c.Live.Full {
			out.Problem = "live_full"
		}
		return out
	}
	if !out.Attending {
		return out
	}
	if c.Meta != nil && c.Meta.AttendingSession != nil {
		m := SessionRef{MachineID: c.Meta.AttendingSession.MachineID, SessionID: c.Meta.AttendingSession.SessionID}
		out.AttendingSession = &m
	}
	switch {
	case c.Live.Full:
		out.Problem = "live_full"
	default:
		out.Problem = c.Live.Problem
	}
	return out
}

// ReadLiveContext reads meta.json, meeting.json and live.json together.
func (s *Service) ReadLiveContext(ctx context.Context, id string) (*LiveContext, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, err
	}
	rec, err := s.readRecord(ctx, did)
	if err != nil {
		return nil, err
	}
	if !rec.hasMeta {
		return nil, ErrNotFound
	}
	out, err := rec.liveContext()
	if err != nil {
		return nil, err
	}
	l, _, err := s.readLive(ctx, did)
	if err != nil {
		return nil, err
	}
	out.Live = l
	return out, nil
}

func (r *rawMeeting) liveContext() (*LiveContext, error) {
	rm, err := r.room()
	if err != nil {
		return nil, err
	}
	priv, err := r.private()
	if err != nil {
		return nil, err
	}
	fu, err := r.followup()
	if err != nil {
		return nil, err
	}
	tr, err := r.transcription()
	if err != nil {
		return nil, err
	}
	return &liveContext{
		Meta: r.meta, HasMeeting: r.hasMeet || len(r.meeting) > 0,
		Room: rm, Private: priv, Followup: fu, Transcription: tr,
		Revs: r.revs(),
	}, nil
}

func (s *Service) readLive(ctx context.Context, did kbdoc.DomainID) (Live, bool, error) {
	st, err := s.aux()
	if err != nil {
		return Live{}, false, err
	}
	found, raw, _, err := st.AuxRead(ctx, string(did), liveProjection)
	if err != nil {
		return Live{}, false, err
	}
	if !found || len(raw) == 0 {
		return Live{}, false, nil
	}
	var l Live
	if err := json.Unmarshal(raw, &l); err != nil {
		return Live{}, false, fmt.Errorf("live log of %s: %w", did, err)
	}
	return l, true, nil
}

func (s *Service) readLiveRaw(ctx context.Context, did kbdoc.DomainID) (Live, bool, string, error) {
	st, err := s.aux()
	if err != nil {
		return Live{}, false, "", err
	}
	found, raw, sha, err := st.AuxRead(ctx, string(did), liveProjection)
	if err != nil {
		return Live{}, false, "", err
	}
	if !found || len(raw) == 0 {
		return Live{}, false, "", nil
	}
	var l Live
	if err := json.Unmarshal(raw, &l); err != nil {
		return Live{}, false, "", fmt.Errorf("live log of %s: %w", did, err)
	}
	return l, true, sha, nil
}

func cleanLive(sg LiveSegment) LiveSegment {
	if math.IsNaN(sg.Start) || math.IsInf(sg.Start, 0) || sg.Start < 0 {
		sg.Start = 0
	}
	if math.IsNaN(sg.End) || math.IsInf(sg.End, 0) || sg.End < sg.Start {
		sg.End = sg.Start
	}
	sg.Text = cutBytes(strings.Join(strings.Fields(strings.ToValidUTF8(sg.Text, "\uFFFD")), " "), MaxLiveText)
	return sg
}

func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isLiveCASConflict(err error) bool {
	switch kbdoc.ErrorCodeOf(err) {
	case kbdoc.CodeConflict:
		return conflictField(err) != "idempotency_key"
	}
	return false
}

// LiveAppend stores sentences of recording id's live log, segs[0] at position
// from. Positions already held are skipped; the rest appended through an
// atomic AuxWrite SHA CAS and re-read/merge retry. It mirrors the legacy
// writers' error order.
func (s *Service) LiveAppend(ctx context.Context, id string, from int, segs []LiveSegment) (Live, error) {
	did, err := domainID(id)
	if err != nil {
		return Live{}, ErrNotFound
	}
	rec, err := s.readRecord(ctx, did)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Live{}, ErrNotFound
		}
		return Live{}, err
	}
	if !rec.hasMeta {
		return Live{}, ErrNotFound
	}
	if from < 0 {
		return Live{}, fmt.Errorf("%w: from must be 0 or more", ErrBadLive)
	}
	if len(segs) > MaxLiveRequest {
		return Live{}, fmt.Errorf("%w: at most %d sentences a request", ErrBadLive, MaxLiveRequest)
	}
	if !rec.attending() {
		return Live{}, ErrNotAttending
	}
	if rec.hubTranscribed() {
		return Live{}, ErrHubTranscribes
	}
	st, err := s.aux()
	if err != nil {
		return Live{}, err
	}
	var lastErr error
	for attempt := 1; attempt <= s.casAttempts; attempt++ {
		l, found, sha, err := s.readLiveRaw(ctx, did)
		if err != nil {
			return Live{}, err
		}
		if from > len(l.Segments) {
			return l, LiveGapError{Next: len(l.Segments)}
		}
		skip := min(len(l.Segments)-from, len(segs))
		fresh := segs[skip:]
		if len(fresh) == 0 {
			return l, nil
		}
		add := make([]LiveSegment, len(fresh))
		size := 0
		for i, sg := range fresh {
			add[i] = cleanLive(sg)
			size += len(add[i].Text)
		}
		if len(l.Segments)+len(add) > maxLivePositions || l.Bytes+size > maxLiveBytes {
			if !l.Full {
				l.Full = true
				if raw, err := json.Marshal(l); err == nil {
					_, _, _ = st.AuxWrite(ctx, string(did), liveProjection, append(raw, '\n'), sha, !found)
				}
			}
			return l, ErrLiveFull
		}
		next := l
		next.Segments = append(append(make([]LiveSegment, 0, len(l.Segments)+len(add)), l.Segments...), add...)
		next.Bytes += size
		raw, err := json.Marshal(next)
		if err != nil {
			return Live{}, err
		}
		_, _, err = st.AuxWrite(ctx, string(did), liveProjection, append(raw, '\n'), sha, !found)
		if err == nil {
			return next, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return Live{}, ctx.Err()
		}
		if isLiveCASConflict(err) || kbdoc.ErrorCodeOf(err) == kbdoc.CodeUnavailable {
			if ae := kbport.AsError(err); ae != nil {
				if ae.Code() == "kb_read_only" || strings.Contains(strings.ToLower(ae.Error()), "read-only") {
					return Live{}, ErrReadOnly
				}
				// The host rejects a trimmed/deleted recording with a domain
				// conflict; distinguish it from an ordinary SHA CAS race.
				if ae.Field() == "domain_id" {
					return Live{}, ErrNotAttending
				}
			}
			continue
		}
		return Live{}, err
	}
	return Live{}, errors.Join(ErrConflictExhausted, lastErr)
}
