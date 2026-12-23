package docwriter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/kbport"
)

var errSpeakerImportNoop = errors.New("speaker import is an idempotent replay")

const speakerTurnsProjection = "speaker_turns.json"

func (r *rawMeeting) speakersBlock() (*MeetingSpeakers, error) {
	raw, ok := r.meeting["speakers"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var s MeetingSpeakers
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, validationError(nil, "meeting speakers block is not valid JSON: %v", err)
	}
	return &s, nil
}

// EditSpeakers applies one batch of owner speaker edits atomically to the
// roster in meeting.json; clearing also removes speaker_turns.json in the same
// journaled commit group.
func (s *Service) EditSpeakers(ctx context.Context, id string, req SpeakerEditRequest, ownerName string) (*SpeakerEditOutcome, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, err
	}
	if req.Rev < 0 {
		return nil, fmt.Errorf("%w: rev must be 0 or more", ErrBadSpeakers)
	}
	if len(req.Ops) == 0 {
		return nil, fmt.Errorf("%w: ops is required", ErrBadSpeakers)
	}
	allClear := true
	for _, op := range req.Ops {
		if op.Op != speakerOpClear {
			allClear = false
			break
		}
	}
	out := &SpeakerEditOutcome{Undo: []SpeakerEditOp{}}
	decide := func(attempt int) (kbdoc.Commit, []kbport.AuxChange, error) {
		rec, err := s.readRecord(ctx, did)
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		if !rec.hasMeta {
			return kbdoc.Commit{}, nil, ErrNotFound
		}
		if !rec.speakerSupported() {
			return kbdoc.Commit{}, nil, ErrNotMeeting
		}
		block, err := rec.speakersBlock()
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		revs := rec.revs()
		curRev := revs[partSpeakers]
		if block != nil && block.State == SpeakerStateCleared {
			if !allClear {
				return kbdoc.Commit{}, nil, ErrSpeakersCleared
			}
			if req.Rev != curRev {
				return kbdoc.Commit{}, nil, ErrSpeakersStale
			}
			out.Undo = []SpeakerEditOp{}
			return kbdoc.Commit{}, nil, errEditNoop
		}
		if req.Rev != curRev {
			return kbdoc.Commit{}, nil, ErrSpeakersStale
		}
		if block == nil {
			if allClear {
				out.Undo = []SpeakerEditOp{}
				return kbdoc.Commit{}, nil, errEditNoop
			}
			return kbdoc.Commit{}, nil, fmt.Errorf("%w: speaker %s has no roster entry", ErrBadSpeakers, req.Ops[0].ID)
		}
		people, edits, next, undo, cleared, err := applySpeakerEdits(
			block.People, block.Edits, block.Next, block.Stats, req.Ops, ownerName)
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		block.People = people
		block.Edits = edits
		block.Next = next
		if cleared {
			block.State = SpeakerStateCleared
			block.Done = 0
			block.Reason = ""
			block.Quality = ""
			block.QualityWhy = ""
			block.People = nil
			block.Stats = nil
		}
		if err := putRaw(rec.meeting, "speakers", block); err != nil {
			return kbdoc.Commit{}, nil, err
		}
		if err := bumpMeetingRevs(rec.meeting, partSpeakers); err != nil {
			return kbdoc.Commit{}, nil, err
		}
		commit := rec.meetingCommit(did)
		var aux []kbport.AuxChange
		if cleared {
			expected, err := s.auxDigest(ctx, string(did), speakerTurnsProjection)
			if err != nil {
				return kbdoc.Commit{}, nil, err
			}
			aux = []kbport.AuxChange{{
				Kind: kbport.AuxKindSpeakerTurns, Mode: kbport.AuxModeRemove, ExpectedDigest: expected,
			}}
		}
		out.Undo = undo
		out.Changed = true
		out.SpeakersRev = curRev + 1
		return commit, aux, nil
	}
	_, _, err = s.commitWithAuxRetry(ctx, "", decide)
	if err != nil {
		if errors.Is(err, errEditNoop) {
			out.Changed = false
			return out, nil
		}
		return nil, err
	}
	return out, nil
}

var errEditNoop = errors.New("speaker edit is a no-op")

func (s *Service) auxDigest(ctx context.Context, id, file string) (string, error) {
	st, err := s.aux()
	if err != nil {
		return "", err
	}
	found, raw, sha, err := st.AuxRead(ctx, id, file)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	if sha == "" {
		sha = sha256Hex(raw)
	}
	return sha, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}

// ImportSpeakerTurns numbers or pairs an imported timeline, stores
// speaker_turns.json and the updated meeting.json speakers block in one
// journaled commit group, and treats the same run + digest as an idempotent
// replay while refusing a reused run with a different body.
func (s *Service) ImportSpeakerTurns(ctx context.Context, id string, req SpeakerTurnsImportRequest) (bool, error) {
	did, err := domainID(id)
	if err != nil {
		return false, err
	}
	if err := ValidateSpeakerImportRequest(req); err != nil {
		return false, err
	}
	digest, err := SpeakerImportDigest(req)
	if err != nil {
		return false, err
	}
	now := s.clock().UTC()
	changed := false
	decide := func(attempt int) (kbdoc.Commit, []kbport.AuxChange, error) {
		rec, err := s.readRecord(ctx, did)
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		if !rec.hasMeta {
			return kbdoc.Commit{}, nil, ErrNotFound
		}
		if !rec.speakerSupported() {
			return kbdoc.Commit{}, nil, ErrNotMeeting
		}
		if rec.meta.Trimmed() {
			return kbdoc.Commit{}, nil, ErrTranscriptExpired
		}
		block, err := rec.speakersBlock()
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		if block != nil && block.State == SpeakerStateCleared {
			return kbdoc.Commit{}, nil, ErrSpeakersCleared
		}
		st, err := s.aux()
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		prevFound, prevRaw, prevSHA, err := st.AuxRead(ctx, string(did), speakerTurnsProjection)
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		var prev *SpeakerTurnsFile
		if prevFound && len(prevRaw) > 0 {
			var f SpeakerTurnsFile
			if err := json.Unmarshal(prevRaw, &f); err == nil {
				prev = &f
			}
		}
		if prev != nil && prev.Run == req.Run {
			if prev.RunDigest == digest {
				return kbdoc.Commit{}, nil, errSpeakerImportNoop
			}
			return kbdoc.Commit{}, nil, ErrOpIDReused
		}

		// Transcript of record and timing.
		hub, _ := s.ReadHubTranscript(ctx, id)
		segs, err := s.readSegments(ctx, did)
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		hubSegs := make([]Segment, 0, len(hub.Segments))
		for _, sg := range hub.Segments {
			hubSegs = append(hubSegs, Segment{
				Start: sg.Start, End: sg.End, Text: sg.Text, N: sg.N, Source: sg.Source,
				Echo: sg.Echo, Speaker: SpeakerID(sg.Speaker), SpeakerUnsure: sg.SpeakerUnsure,
			})
		}
		record := transcriptOfRecord(rec.hubTranscribed(), segs, hubSegs)
		spSegs := make([]spSegment, 0, len(record))
		addSegment := func(start, end float64, text, source string, echo bool) {
			if math.IsNaN(start) || math.IsInf(start, 0) || start < 0 {
				start = 0
			}
			if math.IsNaN(end) || math.IsInf(end, 0) || end < start {
				end = start
			}
			src := "device"
			if strings.EqualFold(source, "hub") {
				src = "hub"
			}
			spSegs = append(spSegs, spSegment{Start: start, End: end, Text: text, Source: src, Echo: echo})
		}
		for _, sg := range record {
			addSegment(sg.Start, sg.End, sg.Text, sg.Source, sg.Echo)
		}
		timing := effectiveTiming(hub.Timing)
		if !timingValid(timing) {
			timing = timingSpread
		}
		duration := speakerRecordingDuration(rec.meta, spSegs)
		attendees := 0
		if rec.meta.Calendar != nil {
			attendees = len(rec.meta.Calendar.Attendees)
		}
		var prevTurns []SpeakerTurn
		if prev != nil {
			prevTurns = prev.Turns
		}
		numbered, people, next := pairTimeline(prevTurns, block, req.Turns)
		stats := spComputeStats(numbered, spSegs, timing, req.Covered)
		spMarkMinor(stats, people)
		labels := spAlignSegments(spSegs, numbered, req.Covered, timing, people, speakerQualityOk)
		quality, why := spEvaluateQuality(spSegs, labels, req.Covered, duration, stats, people, attendees)

		clusterToSpeaker := map[string]SpeakerID{}
		for i, raw := range req.Turns {
			clusterToSpeaker[strings.TrimSpace(raw.Cluster)] = numbered[i].Speaker
		}
		roles := make(map[SpeakerID]SpeakerRoleHint, len(req.Speakers))
		for cluster, hint := range req.Speakers {
			sid := clusterToSpeaker[strings.TrimSpace(cluster)]
			if sid == "" {
				return kbdoc.Commit{}, nil, fmt.Errorf("%w: speaker role cluster has no numbered speaker", ErrBadSpeakers)
			}
			roles[sid] = hint
		}
		if block == nil || block.Edits.Name == 0 {
			applyAutomaticOwnerRole(people, req.Speakers, clusterToSpeaker)
		}
		covered := make([][2]float64, 0, len(req.Covered))
		covered = append(covered, req.Covered...)
		turnsFile := SpeakerTurnsFile{
			Run:          req.Run,
			Source:       req.Source,
			Engine:       strings.TrimSpace(req.Engine),
			Covered:      covered,
			Turns:        numbered,
			Signals:      maps.Clone(req.Signals),
			SpeakerRoles: roles,
			RunDigest:    digest,
		}
		turnsRaw, err := json.MarshalIndent(turnsFile, "", "  ")
		if err != nil {
			return kbdoc.Commit{}, nil, err
		}
		turnsRaw = append(turnsRaw, '\n')
		tries := 1
		if block != nil && block.Tries > 0 {
			tries = block.Tries
		}
		nextBlock := &MeetingSpeakers{
			State:      SpeakerStateReady,
			Since:      now,
			Tries:      tries,
			Quality:    quality,
			QualityWhy: why,
			Next:       next,
			People:     people,
			Stats:      stats,
			Edits:      editsOf(block),
		}
		if err := putRaw(rec.meeting, "speakers", nextBlock); err != nil {
			return kbdoc.Commit{}, nil, err
		}
		if err := bumpMeetingRevs(rec.meeting, partSpeakers); err != nil {
			return kbdoc.Commit{}, nil, err
		}
		commit := rec.meetingCommit(did)
		expected := prevSHA
		if !prevFound {
			expected = ""
		}
		aux := []kbport.AuxChange{{
			Kind: kbport.AuxKindSpeakerTurns, Mode: kbport.AuxModeReplace,
			ExpectedDigest: expected, Bytes: turnsRaw,
		}}
		changed = true
		return commit, aux, nil
	}
	_, _, err = s.commitWithAuxRetry(ctx, "", decide)
	if err != nil {
		if errors.Is(err, errSpeakerImportNoop) {
			return false, nil
		}
		return false, err
	}
	return changed, nil
}

func editsOf(block *MeetingSpeakers) SpeakerEdits {
	if block == nil {
		return SpeakerEdits{}
	}
	return block.Edits
}

func (s *Service) readSegments(ctx context.Context, did kbdoc.DomainID) ([]Segment, error) {
	part, err := s.store.ReadPart(ctx, did, kbdoc.DocSegments)
	if err != nil {
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(part.Content) == 0 {
		return nil, nil
	}
	var segs []Segment
	if err := json.Unmarshal(part.Content, &segs); err != nil {
		return nil, err
	}
	return segs, nil
}

// SpeakerDetail projects detail.speakers from the stored meta, meeting, turns
// and transcript using the same alignment rules Core applies. It returns nil
// when the meeting has no speakers block.
func (s *Service) SpeakerDetail(ctx context.Context, id string) (*SpeakerDetail, error) {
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
	block, err := rec.speakersBlock()
	if err != nil {
		return nil, err
	}
	if block == nil {
		return nil, nil
	}
	revs := rec.revs()
	rev := revs[partSpeakers]
	turns, _ := s.readSpeakerTurns(ctx, did)
	segs, _ := s.readSegments(ctx, did)
	hub, _ := s.ReadHubTranscript(ctx, id)
	timing := effectiveTiming(hub.Timing)
	if !timingValid(timing) {
		timing = timingSpread
	}
	hubSegs := make([]Segment, 0, len(hub.Segments))
	for _, sg := range hub.Segments {
		hubSegs = append(hubSegs, Segment{
			Start: sg.Start, End: sg.End, Text: sg.Text, N: sg.N, Source: sg.Source,
			Echo: sg.Echo, Speaker: SpeakerID(sg.Speaker), SpeakerUnsure: sg.SpeakerUnsure,
		})
	}
	record := transcriptOfRecord(rec.hubTranscribed(), segs, hubSegs)
	spSegs := make([]spSegment, 0, len(record))
	for _, sg := range record {
		start, end := sg.Start, sg.End
		if math.IsNaN(start) || math.IsInf(start, 0) || start < 0 {
			start = 0
		}
		if math.IsNaN(end) || math.IsInf(end, 0) || end < start {
			end = start
		}
		src := "device"
		if strings.EqualFold(sg.Source, "hub") {
			src = "hub"
		}
		spSegs = append(spSegs, spSegment{Start: start, End: end, Text: sg.Text, Source: src, Echo: sg.Echo})
	}
	ds := &SpeakerDetail{
		Rev: rev, State: block.State, Reason: block.Reason, Quality: block.Quality,
		People: []SpeakerDetailPerson{}, Candidates: []string{}, Spans: []SpeakerTurn{},
		Covered: [][2]float64{}, Trimmed: rec.meta.Trimmed(),
	}
	if turns != nil && turns.Source != "" {
		ds.Source = turns.Source
	} else if block.State == SpeakerStateReady || block.State == SpeakerStateWaiting {
		ds.Source = speakerSourceHub
	}
	if block.State == SpeakerStateWaiting {
		done := block.Done
		end := speakerRecordingDuration(rec.meta, spSegs)
		ds.Done, ds.End = &done, &end
	}
	if block.State == SpeakerStateCleared {
		return ds, nil
	}
	summed := spSumStats(block.Stats, block.People)
	var samples map[SpeakerID][]float64
	if !ds.Trimmed && block.State == SpeakerStateReady && turns != nil {
		if len(turns.Turns) > 0 {
			ds.Spans = slices.Clone(turns.Turns)
		}
		if len(turns.Covered) > 0 {
			ds.Covered = slices.Clone(turns.Covered)
		}
		quality := block.Quality
		if quality == "" {
			quality = speakerQualityOk
		}
		labels := spAlignSegments(spSegs, turns.Turns, turns.Covered, timing, block.People, quality)
		samples = speakerSamples(spSegs, labels)
	}
	for _, p := range block.People {
		dp := SpeakerDetailPerson{ID: p.ID, Name: p.Name, Me: p.Me, MergedInto: p.MergedInto, Minor: p.Minor}
		if p.MergedInto == "" {
			if st, ok := summed[p.ID]; ok {
				dp.Seconds, dp.Lines = st.Seconds, st.Lines
			}
			if sm := samples[p.ID]; len(sm) > 0 {
				dp.Samples = sm
			}
		}
		ds.People = append(ds.People, dp)
	}
	return ds, nil
}

func (s *Service) readSpeakerTurns(ctx context.Context, did kbdoc.DomainID) (*SpeakerTurnsFile, error) {
	st, err := s.aux()
	if err != nil {
		return nil, err
	}
	found, raw, _, err := st.AuxRead(ctx, string(did), speakerTurnsProjection)
	if err != nil {
		return nil, err
	}
	if !found || len(raw) == 0 {
		return nil, nil
	}
	var f SpeakerTurnsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

func speakerSamples(segs []spSegment, labels []spLabel) map[SpeakerID][]float64 {
	type cand struct {
		start, dur float64
	}
	bySpeaker := map[SpeakerID][]cand{}
	for i := range segs {
		if i >= len(labels) || !labels[i].Assigned {
			continue
		}
		if labels[i].Unsure {
			continue
		}
		dur := segs[i].End - segs[i].Start
		if dur < 0 {
			dur = 0
		}
		bySpeaker[labels[i].Speaker] = append(bySpeaker[labels[i].Speaker], cand{segs[i].Start, dur})
	}
	out := map[SpeakerID][]float64{}
	for id, list := range bySpeaker {
		slices.SortFunc(list, func(a, b cand) int {
			if a.dur != b.dur {
				if b.dur > a.dur {
					return 1
				}
				return -1
			}
			if a.start < b.start {
				return -1
			}
			if a.start > b.start {
				return 1
			}
			return 0
		})
		if len(list) > 3 {
			list = list[:3]
		}
		starts := make([]float64, len(list))
		for i, c := range list {
			starts[i] = c.start
		}
		slices.Sort(starts)
		out[id] = starts
	}
	return out
}

var _ = time.Now
