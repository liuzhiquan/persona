package docwriter

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/materialalgo"
)

// errUploadStale is an internal signal that the upload's client revision is
// older than the stored business revision; PutRecording maps it to StatusStale.
var errUploadStale = errors.New("upload revision is older than stored")

// PutRecording creates, updates or synchronously uploads one recording's whole
// document. It mirrors the legacy phone PUT path: CleanUpload normalizes the
// payload, the meta fields the upload owns are replaced while all other fields
// (tags, minutes/recap state, meeting references, …) are carried forward, and
// the atomic commit writes meta.json, segments.json and transcript.md.
func (s *Service) PutRecording(ctx context.Context, req PutRecordingRequest) (*WriteOutcome, error) {
	did, err := domainID(req.ID)
	if err != nil {
		return nil, err
	}
	u := req.Upload
	// CleanUpload validates and normalizes in place (the caller's slice backing
	// array is not mutated; the Upload value itself is the algorithm's input).
	if err := materialalgo.CleanUpload(&u); err != nil {
		return nil, validationError(materialalgo.ErrBadUpload, "%s", err.Error())
	}
	endedAt := normalizeEnded(req.EndedAt)
	now := s.clock().UTC()
	out := &WriteOutcome{
		DomainID: did, Status: StatusStored,
		Attendance: "off", Transcription: TranscriptionDevice,
	}
	var receipt kbdoc.CommitReceipt
	var replayed bool

	build := func(attempt int) (kbdoc.Commit, error) {
		cur, baseRev, exists, err := s.loadMeta(ctx, did)
		if err != nil {
			return kbdoc.Commit{}, err
		}
		out.Created = !exists
		// Legacy retention guard: once retention trims a recording's transcript,
		// the hub never accepts a re-upload back over it (putRecording).
		if exists && cur.Trimmed() {
			return kbdoc.Commit{}, ErrTranscriptExpired
		}
		// Legacy kind guard: a record is fixed as all-day or not at its first
		// upload; a later PUT cannot switch sides (putRecording).
		if exists && (cur.Kind == KindDay) != (u.Kind == materialalgo.KindDay) {
			return kbdoc.Commit{}, ErrKindChanged
		}
		// Legacy stale guard: a newer client revision is already stored.
		if exists && cur.Revision > u.Revision {
			out.Status = StatusStale
			out.Revision = baseRev
			out.MetaRevision = cur.Revision
			out.Attendance = attendanceRole(cur)
			out.Base = cur.Base
			out.Next = cur.Next
			out.Stopped = cur.Stopped()
			out.Complete = cur.Complete
			out.TitleDue = false
			out.MinutesDue = false
			out.DayRecapDue = false
			return kbdoc.Commit{}, errUploadStale
		}
		// A day upload over the position/text caps is day_full, not a stored
		// oversized record: the client splits it into the next part. Next is the
		// held position count (zero for a brand-new record), as putRecording
		// reports put.Next.
		if u.DayFull {
			return kbdoc.Commit{}, DayFullError{Next: cur.Next}
		}

		var meet *rawMeeting
		if exists {
			meet, err = s.readRecord(ctx, did)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					meet = &rawMeeting{meta: cur, meeting: map[string]json.RawMessage{}}
				} else {
					return kbdoc.Commit{}, err
				}
			}
			if meet.meta == nil {
				meet.meta = cur
			}
		} else {
			meet = &rawMeeting{meta: cur, meeting: map[string]json.RawMessage{}}
		}
		existingRoom, _ := meet.room()
		roomPresent := existingRoom != nil || req.Room != nil
		attendance, attendanceProblem, session := normalizeUploadAttendanceFull(u, &req, roomPresent)
		req.Attendance = attendance
		req.AttendingSession = session
		m := buildUploadMeta(cur, exists, did, u, req, endedAt, now)
		m.AttendingSession = session
		segs := uploadSegments(u.Segments)

		meetingChanged, meetingParts, room, roomProblem, transMode, transProblem :=
			applyUploadMeeting(meet, &req, u, now)
		if roomPresent {
			m.Attendance = ""
			m.AttendingSession = nil
			attendanceProblem = roomProblem
		}
		_ = meetingParts

		// The hub stopped this record: whatever the recorder sends now is its
		// last state and stays complete (stoppedUpload).
		if cur.Stopped() {
			m.Complete = true
			if m.EndedAt.IsZero() && !cur.EndedAt.IsZero() {
				m.EndedAt = cur.EndedAt
			}
		}

		m.Segments = len(segs)
		m.Chars = recordChars(segs)
		m.Name = recordingName(m, s.zoneFor(m))
		m.Updated = now

		metaRaw, err := encodeMeta(m)
		if err != nil {
			return kbdoc.Commit{}, err
		}
		segRaw, err := encodeSegments(segs)
		if err != nil {
			return kbdoc.Commit{}, err
		}
		transcript := renderTranscriptAt(m, segs, s.zoneFor(m))

		out.Base = m.Base
		out.Next = m.Next
		out.MetaRevision = m.Revision
		out.Attendance = attendanceRole(m)
		if roomPresent {
			if rm, _ := meet.room(); rm != nil && rm.Attendance != "" {
				out.Attendance = rm.Attendance
			} else {
				out.Attendance = "off"
			}
		}
		out.AttendanceProblem = attendanceProblem
		out.Stopped = m.Stopped()
		out.Complete = m.Complete
		out.Transcription = transMode
		out.TranscriptionProblem = transProblem
		out.Room = room
		out.RoomProblem = roomProblem
		out.TitleDue = titleDue(m)
		out.MinutesDue = m.Complete && m.Kind != KindDay && m.Chars > 0 && m.MinutesState == ""
		out.DayRecapDue = m.Kind == KindDay && m.Complete

		docs := []kbdoc.DocPart{
			{Kind: kbdoc.DocMeta, Content: metaRaw},
			{Kind: kbdoc.DocSegments, Content: segRaw},
			{Kind: kbdoc.DocTranscript, Content: []byte(transcript)},
		}
		if meetingChanged {
			if err := bumpMeetingRevs(meet.meeting, meetingParts...); err != nil {
				return kbdoc.Commit{}, err
			}
			if raw, err := meet.encodeMeeting(); err == nil {
				docs = append(docs, kbdoc.DocPart{
					Kind: kbdoc.DocMeeting, Content: raw, Revision: meet.meetRev,
				})
			}
		}
		return kbdoc.Commit{
			DomainID:     did,
			BaseRevision: baseRev,
			Docs:         docs,
		}, nil
	}

	receipt, replayed, err = s.commitWithRetry(ctx, req.IdempotencyKey, build)
	if err != nil {
		if errors.Is(err, errUploadStale) {
			out.Changed = false
			out.Replayed = false
			return out, nil
		}
		return nil, err
	}
	out.Revision = receipt.Revision
	out.Changed = true
	out.Replayed = replayed || receipt.Unchanged
	return out, nil
}

// normalizeUploadAttendance mirrors the legacy upload rule: a bad role or a
// role on a non-meeting turns attendance off and reports why without failing
// the transcript upload. The empty stored role is reported to clients as "off".
func normalizeUploadAttendance(raw string, bad bool, kind materialalgo.UploadKind) (role, problem string) {
	role = strings.ToLower(strings.TrimSpace(raw))
	switch {
	case bad:
		return "", "unknown_role"
	case role == "" || role == "off":
		return "", ""
	case role != "participant" && role != "listener":
		return "", "unknown_role"
	case kind != materialalgo.KindMeeting:
		return "", "not_meeting"
	default:
		return role, ""
	}
}

func attendanceRole(m *Meta) string {
	if m == nil || m.Attendance == "" || m.Trimmed() {
		return "off"
	}
	return m.Attendance
}

// buildUploadMeta maps a cleaned upload onto the current meta, replacing the
// fields the upload owns and carrying every other field forward.
func buildUploadMeta(cur *Meta, exists bool, did kbdoc.DomainID, u materialalgo.Upload, req PutRecordingRequest, endedAt time.Time, now time.Time) *Meta {
	m := &Meta{ID: RecordID(did)}
	if exists && cur != nil {
		cp := *cur
		m = &cp
	}
	m.ID = RecordID(did)
	m.Revision = u.Revision
	m.StartedAt = u.StartedAt.UTC()
	m.EndedAt = endedAt
	m.Duration = req.Duration
	m.Language = u.Language
	m.Device = u.Device
	// The phone renamed it since the web did: the newer phone title wins and
	// the stale web rename must stop masking it (#8877, legacy putRecording).
	// Compare against the title carried by the stored record before replacing.
	if m.Renamed != "" && u.Title != m.Title {
		m.Renamed = ""
		m.RenamedAt = time.Time{}
	}
	m.Title = u.Title
	m.Bookmarks = mapBookmarks(u.Bookmarks)
	m.Complete = req.Complete
	m.Kind = Kind(u.Kind)
	m.Calendar = mapCalendar(u.Calendar)
	// The upload owns the main-chat attendance role. The separate meeting-room
	// endpoint updates meeting.json and must not be used for this field.
	m.Attendance = req.Attendance
	m.AttendingSession = nil

	if m.Kind == KindDay {
		m.Day = u.Day
		m.TZ = u.TZ
		m.Part = u.Part
		m.Coverage = mapCoverage(u.Coverage)
		m.Base = u.Revision
		m.Next = u.Next
		// A day recording is never a meeting; the upload drops those hints.
		m.Calendar = nil
		m.Meeting = nil
		m.MinutesAsked = false
		// dayGuard: keep matching/summarization pinned to this revision.
		m.MatchedRev = u.Revision
		m.SummarizedRev = u.Revision
		m.TextRev++
		if !m.Complete {
			m.RecapComplete = false
		}
	}
	return m
}

// uploadSegments converts cleaned neutral segments into the persisted shape.
// An upload never carries hub-owned source/speaker fields; CleanUpload has
// already assigned day positions (N) and echo marks.
func uploadSegments(in []materialalgo.Segment) []Segment {
	out := make([]Segment, 0, len(in))
	for _, sg := range in {
		out = append(out, Segment{
			Start: sg.Start,
			End:   sg.End,
			Text:  sg.Text,
			N:     sg.N,
			Echo:  sg.Echo,
		})
	}
	return out
}

func mapBookmarks(in []materialalgo.TranscriptBookmark) []Bookmark {
	if len(in) == 0 {
		return nil
	}
	out := make([]Bookmark, len(in))
	for i, b := range in {
		out[i] = Bookmark{At: b.At, Label: b.Label}
	}
	return out
}

func mapCalendar(in *materialalgo.Calendar) *Calendar {
	if in == nil {
		return nil
	}
	return &Calendar{Title: in.Title, Attendees: in.Attendees, Location: in.Location}
}

func mapCoverage(in *materialalgo.Coverage) *Coverage {
	if in == nil {
		return nil
	}
	c := &Coverage{To: in.To}
	if len(in.Gaps) > 0 {
		c.Gaps = make([]Gap, len(in.Gaps))
		for i, g := range in.Gaps {
			c.Gaps[i] = Gap{From: g.From, To: g.To, Reason: g.Reason}
		}
	}
	return c
}

// normalizeEnded UTC-normalizes a client end time. The zero value means no end.
func normalizeEnded(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

// endedAtPtr adapts the value meta field to the pure PhotoAt algorithm's
// nil-means-open convention: a zero end becomes nil (clamp to now), a set end
// becomes a pointer to a copy.
func endedAtPtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// titleDue mirrors the advisory condition the title pipeline consumes: an
// incomplete non-day recording with non-echo text and no owner, calendar or AI
// title yet. C3b owns the call.
func titleDue(m *Meta) bool {
	return !m.Complete && !m.Trimmed() && m.Kind != KindDay &&
		m.Title == "" && m.Renamed == "" && calendarTitle(m) == "" && m.AITitle == "" && m.Chars > 0
}
