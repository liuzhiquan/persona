package docwriter

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/kbdoc"
)

// RecordingState is the decoded meta and meeting view the HTTP handlers read
// before choosing an operation.
type recordingState struct {
	Meta             *Meta
	HasMeeting       bool
	Room             *roomInfo
	Private          *bool
	Followup         *followupInfo
	Transcription    *transcriptionInfo
	Revs             map[string]int64
	RoomMeeting      bool
	Attending        bool
	AttendanceRole   string
	HubTranscribed   bool
	SpeakerSupported bool
	Stopped          bool
	Trimmed          bool
	Complete         bool
}

// RecordingState is the exported alias of the recording read model.
type RecordingState = recordingState

// ReadRecordingState reads meta.json and meeting.json once.
func (s *Service) ReadRecordingState(ctx context.Context, id string) (*RecordingState, error) {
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
	room, err := rec.room()
	if err != nil {
		return nil, err
	}
	priv, err := rec.private()
	if err != nil {
		return nil, err
	}
	fu, err := rec.followup()
	if err != nil {
		return nil, err
	}
	tr, err := rec.transcription()
	if err != nil {
		return nil, err
	}
	return &RecordingState{
		Meta: rec.meta, HasMeeting: rec.hasMeet || len(rec.meeting) > 0,
		Room: room, Private: priv, Followup: fu, Transcription: tr,
		Revs: rec.revs(), RoomMeeting: rec.roomMeeting(), Attending: rec.attending(),
		AttendanceRole: rec.attendanceRole(), HubTranscribed: rec.hubTranscribed(),
		SpeakerSupported: rec.speakerSupported(), Stopped: rec.stopped(),
		Trimmed: rec.meta.Trimmed(), Complete: rec.meta.Complete,
	}, nil
}

// SetPrivate sets recording id's private mark through the DocMeeting CAS. A
// repeated value is a no-op. It uses the same meeting revision vector as the
// legacy writer (partPrivate).
func (s *Service) SetPrivate(ctx context.Context, id string, private bool) (bool, error) {
	did, err := domainID(id)
	if err != nil {
		return false, err
	}
	changed := false
	_, _, err = s.commitMeeting(ctx, did, "", func(rec *rawMeeting) (kbdoc.Commit, bool, error) {
		if !rec.hasMeta {
			return kbdoc.Commit{}, false, ErrNotFound
		}
		if !rec.isMeeting() {
			return kbdoc.Commit{}, false, ErrNotMeeting
		}
		cur, err := rec.private()
		if err != nil {
			return kbdoc.Commit{}, false, err
		}
		if cur != nil && *cur == private {
			return kbdoc.Commit{}, false, nil
		}
		v := private
		raw, err := json.Marshal(v)
		if err != nil {
			return kbdoc.Commit{}, false, err
		}
		rec.meeting["private"] = raw
		if err := bumpMeetingRevs(rec.meeting, partPrivate); err != nil {
			return kbdoc.Commit{}, false, err
		}
		changed = true
		return rec.meetingCommit(did), true, nil
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// meetingCommit builds a DocMeeting commit carrying the current meeting CAS token.
func (r *rawMeeting) meetingCommit(did kbdoc.DomainID) kbdoc.Commit {
	raw, _ := r.encodeMeeting()
	return kbdoc.Commit{
		DomainID:     did,
		BaseRevision: r.baseRev,
		Docs: []kbdoc.DocPart{{
			Kind:     kbdoc.DocMeeting,
			Content:  raw,
			Revision: r.meetRev,
		}},
	}
}

// commitMeeting runs a read-decide-commit loop for meeting.json updates. A
// no-op fn (changed=false) writes nothing and returns nil.
func (s *Service) commitMeeting(ctx context.Context, did kbdoc.DomainID, key string,
	decide func(*rawMeeting) (kbdoc.Commit, bool, error),
) (int64, bool, error) {
	var (
		lastErr error
		written bool
		receipt kbdoc.CommitReceipt
	)
	for attempt := 1; attempt <= s.casAttempts; attempt++ {
		rec, err := s.readRecord(ctx, did)
		if err != nil {
			return 0, false, err
		}
		if !rec.hasMeta {
			return 0, false, ErrNotFound
		}
		commit, changed, err := decide(rec)
		if err != nil {
			return 0, false, err
		}
		if !changed {
			return 0, written, nil
		}
		if key != "" && commit.IdempotencyKey == "" {
			commit.IdempotencyKey = key
		}
		receipt, err = s.store.Commit(ctx, commit)
		if err == nil {
			return receipt.Revision, true, nil
		}
		lastErr = err
		if conflictField(err) == "idempotency_key" {
			return 0, false, fmtIdempotencyConflict(err)
		}
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		if isCASConflict(err) || kbdoc.ErrorCodeOf(err) == kbdoc.CodeUnavailable {
			written = written || kbdoc.ErrorCodeOf(err) == kbdoc.CodeUnavailable
			continue
		}
		return 0, false, err
	}
	if isCASConflict(lastErr) {
		return 0, false, errors.Join(ErrConflictExhausted, lastErr)
	}
	return 0, written, lastErr
}

// UpdateTranscription mutates meeting.json's transcription block under CAS. fn
// returns changed=false to leave the file untouched.
func (s *Service) UpdateTranscription(ctx context.Context, id string, fn func(t *transcriptionInfo) (bool, error)) error {
	did, err := domainID(id)
	if err != nil {
		return err
	}
	_, _, err = s.commitMeeting(ctx, did, "", func(rec *rawMeeting) (kbdoc.Commit, bool, error) {
		if !rec.hasMeta {
			return kbdoc.Commit{}, false, ErrNotFound
		}
		if rec.meta.Trimmed() {
			return kbdoc.Commit{}, false, ErrTranscriptExpired
		}
		t, err := rec.transcription()
		if err != nil {
			return kbdoc.Commit{}, false, err
		}
		if t == nil {
			t = &transcriptionInfo{}
		}
		before, _ := json.Marshal(t)
		changed, err := fn(t)
		if err != nil {
			return kbdoc.Commit{}, false, err
		}
		after, _ := json.Marshal(t)
		if !changed && string(before) == string(after) {
			return kbdoc.Commit{}, false, nil
		}
		if err := putRaw(rec.meeting, "transcription", t); err != nil {
			return kbdoc.Commit{}, false, err
		}
		// The transcription view's revision moves when the shown fields
		// change; timeline-only growth does not (legacy transcriptionShown).
		if transcriptionShownChanged(before, after) {
			if err := bumpMeetingRevs(rec.meeting, partTranscription); err != nil {
				return kbdoc.Commit{}, false, err
			}
		}
		return rec.meetingCommit(did), true, nil
	})
	return err
}

type transcriptionShownInfo struct {
	Mode           string
	State          string
	Problem        string
	Gaps           [][2]float64
	Fallback       bool
	FinalDone, End float64
}

func transcriptionShownChanged(before, after []byte) bool {
	var a, b transcriptionInfo
	_ = json.Unmarshal(before, &a)
	_ = json.Unmarshal(after, &b)
	x, _ := json.Marshal(showTranscription(&a))
	y, _ := json.Marshal(showTranscription(&b))
	return string(x) != string(y)
}

// showTranscription projects exactly the fields Core's transcriptionShown
// compares: the timeline, end bookkeeping and final-pass progress only count
// while the pass is finishing.
func showTranscription(t *transcriptionInfo) transcriptionShownInfo {
	if t == nil {
		return transcriptionShownInfo{}
	}
	if !t.hub() {
		return transcriptionShownInfo{Mode: t.Mode}
	}
	var gaps [][2]float64
	if len(t.Gaps) > 0 {
		gaps = t.Gaps
	}
	done, end := 0.0, 0.0
	if t.State == "finishing" && !t.FinalFrom.IsZero() && t.End > 0 {
		done = min(max(t.FinalDone, 0), t.End)
		end = t.End
	}
	return transcriptionShownInfo{Mode: t.Mode, State: t.State, Problem: t.Problem, Gaps: gaps, Fallback: t.Fallback, FinalDone: done, End: end}
}

// MergeTranscriptionTimeline adds t to meeting.json's transcription timeline.
func (s *Service) MergeTranscriptionTimeline(ctx context.Context, id string, t *timelineInfo) error {
	if t == nil || (len(t.Roles) == 0 && len(t.Speaking) == 0) {
		return nil
	}
	return s.UpdateTranscription(ctx, id, func(cur *transcriptionInfo) (bool, error) {
		if cur.Mode != "hub" {
			return false, nil
		}
		if cur.Timeline == nil {
			cur.Timeline = &timelineInfo{}
		}
		mergeTimeline(cur.Timeline, t)
		return true, nil
	})
}

const (
	// MaxTimelineRoles and MaxTimelineSpans bound the accumulated timeline
	// stored in meeting.json (recordingwire.MaxTimelineRoles/Spans).
	MaxTimelineRoles = 100
	MaxTimelineSpans = 1000
)

// spokenJoin joins two overlapping speaking spans' texts as legacy spokenJoin
// does: a text the other already holds counts once (every upload and socket
// start resends the whole timeline), and the whole is cut to MaxLiveText bytes.
func spokenJoin(a, b string) string {
	switch {
	case b == "" || strings.Contains(a, b):
		return a
	case a == "" || strings.Contains(b, a):
		return cutBytes(b, MaxLiveText)
	}
	return cutBytes(a+" "+b, MaxLiveText)
}

func mergeTimeline(dst, add *timelineInfo) {
	for _, r := range add.Roles {
		role := normalizeTimelineRole(r.Attendance)
		if role == "" || !finiteFloat(r.At) || r.At < 0 {
			continue
		}
		replaced := false
		for i := range dst.Roles {
			if dst.Roles[i].At == r.At {
				dst.Roles[i].Attendance = role
				replaced = true
				break
			}
		}
		if !replaced {
			dst.Roles = append(dst.Roles, timelineRoleInfo{At: r.At, Attendance: role})
		}
	}
	sort.SliceStable(dst.Roles, func(i, j int) bool { return dst.Roles[i].At < dst.Roles[j].At })
	if len(dst.Roles) > MaxTimelineRoles {
		dst.Roles = dst.Roles[:MaxTimelineRoles]
	}
	for _, sp := range add.Speaking {
		if !finiteFloat(sp.Start) || !finiteFloat(sp.End) || sp.Start < 0 || sp.End < sp.Start {
			continue
		}
		dst.Speaking = append(dst.Speaking, spokenSpanInfo{Start: sp.Start, End: sp.End, Text: cutBytes(sp.Text, MaxLiveText)})
	}
	if len(dst.Speaking) > 0 {
		sort.SliceStable(dst.Speaking, func(i, j int) bool {
			if dst.Speaking[i].Start != dst.Speaking[j].Start {
				return dst.Speaking[i].Start < dst.Speaking[j].Start
			}
			return dst.Speaking[i].End < dst.Speaking[j].End
		})
		merged := dst.Speaking[:0]
		for _, sp := range dst.Speaking {
			if n := len(merged); n > 0 && sp.Start <= merged[n-1].End {
				merged[n-1].End = max(merged[n-1].End, sp.End)
				merged[n-1].Text = spokenJoin(merged[n-1].Text, sp.Text)
				continue
			}
			merged = append(merged, sp)
		}
		dst.Speaking = merged
		if len(dst.Speaking) > MaxTimelineSpans {
			dst.Speaking = dst.Speaking[:MaxTimelineSpans]
		}
	}
	if len(dst.Roles) == 0 && len(dst.Speaking) == 0 {
		*dst = timelineInfo{}
	}
}

func normalizeTimelineRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off":
		return "off"
	case "notes":
		return "notes"
	case "listener":
		return "listener"
	case "participant":
		return "participant"
	}
	return ""
}

// SetTranscriptionEnd stores the phone socket's end position.
func (s *Service) SetTranscriptionEnd(ctx context.Context, id string, at float64) error {
	return s.UpdateTranscription(ctx, id, func(t *transcriptionInfo) (bool, error) {
		if t.Mode != "hub" {
			return false, nil
		}
		t.End = at
		return true, nil
	})
}

// SetTranscriptionGaps stores the current audio gaps when changed.
func (s *Service) SetTranscriptionGaps(ctx context.Context, id string, gaps [][2]float64) error {
	return s.UpdateTranscription(ctx, id, func(t *transcriptionInfo) (bool, error) {
		if t.Mode != "hub" || t.audioClosed() {
			return false, nil
		}
		if sameFloatSpans(t.Gaps, gaps) {
			return false, nil
		}
		t.Gaps = gaps
		if t.State == "" {
			t.State = "live"
		}
		return true, nil
	})
}

// MarkTranscriptionFinal records the final pass started (the final replay
// hook's first step in a candidate run): final_from now and state finishing.
func (s *Service) MarkTranscriptionFinal(ctx context.Context, id string, now time.Time) error {
	return s.UpdateTranscription(ctx, id, func(t *transcriptionInfo) (bool, error) {
		if t.Mode != "hub" || !t.FinalFrom.IsZero() || t.done() {
			return false, nil
		}
		t.FinalFrom = now.UTC()
		if t.State == "" || t.State == "live" {
			t.State = "finishing"
		}
		return true, nil
	})
}

func sameFloatSpans(a, b [][2]float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// HubTranscript is the persisted hub_segments.json document.
type hubTranscriptDoc struct {
	Rev      int64        `json:"rev"`
	Pass     string       `json:"pass"`
	Timing   string       `json:"timing,omitempty"`
	Segments []hubSegment `json:"segments"`
}

// HubTranscript is the exported alias of hub_segments.json.
type HubTranscript = hubTranscriptDoc

type hubSegment struct {
	Start         float64 `json:"start"`
	End           float64 `json:"end"`
	Text          string  `json:"text"`
	N             int     `json:"n,omitempty"`
	Source        string  `json:"source,omitempty"`
	Echo          bool    `json:"echo,omitempty"`
	Speaker       string  `json:"speaker,omitempty"`
	SpeakerUnsure bool    `json:"speaker_unsure,omitempty"`
}

// HubSegment is the exported alias of one persisted hub sentence.
type HubSegment = hubSegment

// ReadHubTranscript reads hub_segments.json; a missing file is an empty document.
func (s *Service) ReadHubTranscript(ctx context.Context, id string) (HubTranscript, error) {
	did, err := domainID(id)
	if err != nil {
		return HubTranscript{}, err
	}
	st, err := s.aux()
	if err != nil {
		return HubTranscript{}, err
	}
	found, raw, _, err := st.AuxRead(ctx, string(did), "hub_segments.json")
	if err != nil {
		return HubTranscript{}, err
	}
	var out HubTranscript
	if !found || len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return HubTranscript{}, err
	}
	return out, nil
}

// MediaRevs returns the photos and artifacts book revisions (0 when absent).
func (s *Service) MediaRevs(ctx context.Context, id string) (photos, artifacts int64) {
	did, err := domainID(id)
	if err != nil {
		return 0, 0
	}
	revOf := func(book kbdoc.BookName) int64 {
		patch, err := s.store.ReadBook(ctx, did, book)
		if err != nil || len(patch.Data) == 0 {
			return 0
		}
		var b struct {
			Rev int64 `json:"rev"`
		}
		if json.Unmarshal(patch.Data, &b) != nil {
			return 0
		}
		return b.Rev
	}
	return revOf(kbdoc.BookPhotos), revOf(kbdoc.BookArtifacts)
}

// MeetingTimeline is the exported alias of the persisted timeline shape.
type MeetingTimeline = timelineInfo

// ParseTimeline validates and normalizes a timeline as the phone's upload/start
// carries it: roles in time order with known role words, speaking spans finite
// and ordered, text cut to MaxLiveText. ok is false when the raw value is
// absent, malformed or over the limits.
func ParseTimeline(raw json.RawMessage) (MeetingTimeline, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return MeetingTimeline{}, false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return MeetingTimeline{}, false
	}
	var roles, speaking []json.RawMessage
	if v := obj["roles"]; len(v) > 0 && string(v) != "null" && json.Unmarshal(v, &roles) != nil {
		return MeetingTimeline{}, false
	}
	if v := obj["speaking"]; len(v) > 0 && string(v) != "null" && json.Unmarshal(v, &speaking) != nil {
		return MeetingTimeline{}, false
	}
	if len(roles) > MaxTimelineRoles || len(speaking) > MaxTimelineSpans {
		return MeetingTimeline{}, false
	}
	var out MeetingTimeline
	for _, rawRole := range roles {
		var role struct {
			At         *float64 `json:"at"`
			Attendance *string  `json:"attendance"`
		}
		if json.Unmarshal(rawRole, &role) != nil || role.At == nil || role.Attendance == nil || *role.At < 0 {
			return MeetingTimeline{}, false
		}
		word := normalizeTimelineRole(*role.Attendance)
		if word == "" {
			return MeetingTimeline{}, false
		}
		out.Roles = append(out.Roles, timelineRoleInfo{At: *role.At, Attendance: word})
	}
	for _, rawSpan := range speaking {
		var span struct {
			Start *float64 `json:"start"`
			End   *float64 `json:"end"`
			Text  *string  `json:"text"`
		}
		if json.Unmarshal(rawSpan, &span) != nil || span.Start == nil || span.End == nil ||
			!finiteFloat(*span.Start) || !finiteFloat(*span.End) || *span.Start < 0 || *span.End < *span.Start {
			return MeetingTimeline{}, false
		}
		text := ""
		if span.Text != nil {
			text = cutBytes(*span.Text, MaxLiveText)
		}
		out.Speaking = append(out.Speaking, spokenSpanInfo{Start: *span.Start, End: *span.End, Text: text})
	}
	return out, true
}
