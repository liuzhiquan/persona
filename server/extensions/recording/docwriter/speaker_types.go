package docwriter

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

// Speaker wire limits and vocabularies, mirrored from recordingwire.
const (
	MaxSpeakerTurns     = 20000
	MaxSpeakerTurnsBody = 2 << 20
	MaxSpeakerEditBody  = 64 << 10
	MaxSpeakerRoleHints = 64
	speakerNameMaxRunes = 100
)

const (
	SpeakerStateWaiting = "waiting"
	SpeakerStateReady   = "ready"
	SpeakerStateFailed  = "failed"
	SpeakerStateCleared = "cleared"

	speakerQualityOk  = "ok"
	speakerQualityLow = "low"

	speakerSourceHub       = "hub"
	speakerSourceExtension = "extension"

	speakerOpName    = "name"
	speakerOpMerge   = "merge"
	speakerOpUnmerge = "unmerge"
	speakerOpClear   = "clear"

	speakerRoleOwner   = "owner"
	speakerRoleOther   = "other"
	speakerRoleUnknown = "unknown"
)

// SpeakerPerson is one speaker entry stored in meeting.json's speakers.people.
type speakerPerson struct {
	ID         SpeakerID `json:"id"`
	Name       string    `json:"name,omitempty"`
	Me         bool      `json:"me,omitempty"`
	MergedInto SpeakerID `json:"merged_into,omitempty"`
	Minor      bool      `json:"minor,omitempty"`
}

// SpeakerPerson is the exported alias of a roster person.
type SpeakerPerson = speakerPerson

// SpeakerEdits counts how many speaker edits of each kind were applied.
type speakerEdits struct {
	Name    int `json:"name,omitempty"`
	Merge   int `json:"merge,omitempty"`
	Unmerge int `json:"unmerge,omitempty"`
	Clear   int `json:"clear,omitempty"`
}

// SpeakerEdits is the exported alias of the edit counters.
type SpeakerEdits = speakerEdits

// SpeakerStat is one original speaker's speaking seconds and attributed line count,
// serialized as [seconds, lines].
type speakerStat struct {
	Seconds float64
	Lines   int
}

// SpeakerStat is the exported alias of one speaker stat.
type SpeakerStat = speakerStat

func (s speakerStat) MarshalJSON() ([]byte, error) {
	return json.Marshal([2]any{s.Seconds, s.Lines})
}

func (s *speakerStat) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != 2 {
		return fmt.Errorf("speaker stat must have 2 elements, got %d", len(raw))
	}
	var sec float64
	var lines int
	if err := json.Unmarshal(raw[0], &sec); err != nil {
		return fmt.Errorf("speaker stat seconds: %w", err)
	}
	if err := json.Unmarshal(raw[1], &lines); err != nil {
		return fmt.Errorf("speaker stat lines: %w", err)
	}
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || lines < 0 {
		return fmt.Errorf("invalid speaker stat values")
	}
	*s = speakerStat{Seconds: sec, Lines: lines}
	return nil
}

// MeetingSpeakers is meeting.json's speakers block.
type meetingSpeakers struct {
	State      string                    `json:"state"`
	Since      time.Time                 `json:"since,omitzero"`
	Tries      int                       `json:"tries,omitempty"`
	Done       float64                   `json:"done,omitempty"`
	Reason     string                    `json:"reason,omitempty"`
	Quality    string                    `json:"quality,omitempty"`
	QualityWhy string                    `json:"quality_why,omitempty"`
	Next       int                       `json:"next,omitempty"`
	People     []SpeakerPerson           `json:"people,omitempty"`
	Stats      map[SpeakerID]SpeakerStat `json:"stats,omitempty"`
	Edits      SpeakerEdits              `json:"edits,omitzero"`
}

// MeetingSpeakers is the exported alias of the persisted speaker block.
type MeetingSpeakers = meetingSpeakers

// SpeakerEditOp is one edit operation in POST …/speakers and its undo response.
type speakerEditOp struct {
	Op   string    `json:"op"`
	ID   SpeakerID `json:"id,omitempty"`
	Name string    `json:"name,omitempty"`
	Me   bool      `json:"me,omitempty"`
	From SpeakerID `json:"from,omitempty"`
	Into SpeakerID `json:"into,omitempty"`
}

// SpeakerEditOp is the exported alias of one edit operation.
type SpeakerEditOp = speakerEditOp

// SpeakerEditRequest is the request body of POST …/speakers.
type speakerEditRequest struct {
	Rev int64           `json:"rev"`
	Ops []SpeakerEditOp `json:"ops"`
}

// SpeakerEditRequest is the exported alias of the edit request.
type SpeakerEditRequest = speakerEditRequest

// RawSpeakerTurn is an incoming engine-labelled turn serialized as
// [start, end, cluster].
type rawSpeakerTurn struct {
	Start   float64
	End     float64
	Cluster SpeakerClusterID
}

// RawSpeakerTurn is the exported alias of one raw turn.
type RawSpeakerTurn = rawSpeakerTurn

// SpeakerClusterID is an engine cluster label.
type SpeakerClusterID = string

func (t rawSpeakerTurn) MarshalJSON() ([]byte, error) {
	return json.Marshal([3]any{t.Start, t.End, t.Cluster})
}

func (t *rawSpeakerTurn) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != 3 {
		return fmt.Errorf("raw speaker turn must have 3 elements, got %d", len(raw))
	}
	var start, end float64
	var cluster string
	if err := json.Unmarshal(raw[0], &start); err != nil {
		return fmt.Errorf("raw speaker turn start: %w", err)
	}
	if err := json.Unmarshal(raw[1], &end); err != nil {
		return fmt.Errorf("raw speaker turn end: %w", err)
	}
	if err := json.Unmarshal(raw[2], &cluster); err != nil {
		return fmt.Errorf("raw speaker turn cluster: %w", err)
	}
	if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) {
		return fmt.Errorf("raw speaker turn times must be finite")
	}
	*t = rawSpeakerTurn{Start: start, End: end, Cluster: SpeakerClusterID(cluster)}
	return nil
}

// speakerSignal is one value in speaker_turns.json's signals map: a finite
// number or a single-line enum string.
type speakerSignal struct {
	Number float64
	Enum   string
	IsEnum bool
}

// SpeakerSignal is the exported alias of one signal value.
type SpeakerSignal = speakerSignal

func (s speakerSignal) MarshalJSON() ([]byte, error) {
	if s.IsEnum {
		return json.Marshal(s.Enum)
	}
	return json.Marshal(s.Number)
}

func (s *speakerSignal) UnmarshalJSON(data []byte) error {
	var num float64
	if err := json.Unmarshal(data, &num); err == nil {
		if math.IsNaN(num) || math.IsInf(num, 0) {
			return fmt.Errorf("signal number must be finite")
		}
		*s = speakerSignal{Number: num}
		return nil
	}
	var word string
	if err := json.Unmarshal(data, &word); err == nil {
		trimmed := strings.TrimSpace(word)
		if trimmed == "" || strings.ContainsAny(word, "\n\r") {
			return fmt.Errorf("signal enum must be a non-empty single line")
		}
		*s = speakerSignal{Enum: trimmed, IsEnum: true}
		return nil
	}
	return fmt.Errorf("signal value must be a number or enum string")
}

// speakerTurn is one hub-numbered speaking interval serialized as
// [start, end, speaker].
type speakerTurn struct {
	Start   float64
	End     float64
	Speaker SpeakerID
}

// SpeakerTurn is the exported alias of one numbered turn.
type SpeakerTurn = speakerTurn

func (t speakerTurn) MarshalJSON() ([]byte, error) {
	return json.Marshal([3]any{t.Start, t.End, t.Speaker})
}

func (t *speakerTurn) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != 3 {
		return fmt.Errorf("speaker turn must have 3 elements, got %d", len(raw))
	}
	var start, end float64
	var id SpeakerID
	if err := json.Unmarshal(raw[0], &start); err != nil {
		return fmt.Errorf("speaker turn start: %w", err)
	}
	if err := json.Unmarshal(raw[1], &end); err != nil {
		return fmt.Errorf("speaker turn end: %w", err)
	}
	if err := json.Unmarshal(raw[2], &id); err != nil {
		return fmt.Errorf("speaker turn id: %w", err)
	}
	if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) {
		return fmt.Errorf("speaker turn times must be finite")
	}
	*t = speakerTurn{Start: start, End: end, Speaker: id}
	return nil
}

// speakerRoleHint is one cluster's optional role and confidence.
type speakerRoleHint struct {
	Role       string   `json:"role"`
	Confidence *float64 `json:"confidence,omitempty"`
}

// SpeakerRoleHint is the exported alias of a cluster role hint.
type SpeakerRoleHint = speakerRoleHint

// SpeakerTurnsFile is speaker_turns.json stored beside meta.json.
type speakerTurnsFile struct {
	Run          string                        `json:"run"`
	Source       string                        `json:"source"`
	Engine       string                        `json:"engine"`
	Covered      [][2]float64                  `json:"covered"`
	Turns        []SpeakerTurn                 `json:"turns"`
	Signals      map[string]SpeakerSignal      `json:"signals,omitempty"`
	SpeakerRoles map[SpeakerID]SpeakerRoleHint `json:"speaker_roles,omitempty"`
	RunDigest    string                        `json:"run_digest,omitempty"`
}

// SpeakerTurnsFile is the exported alias of the persisted timeline file.
type SpeakerTurnsFile = speakerTurnsFile

// SpeakerTurnsImportRequest is the request body of PUT …/speakers/turns.
type speakerTurnsImportRequest struct {
	Run      string                               `json:"run"`
	Engine   string                               `json:"engine"`
	Covered  [][2]float64                         `json:"covered"`
	Turns    []RawSpeakerTurn                     `json:"turns"`
	Source   string                               `json:"source"`
	Signals  map[string]SpeakerSignal             `json:"signals,omitempty"`
	Speakers map[SpeakerClusterID]SpeakerRoleHint `json:"speakers,omitempty"`
}

// SpeakerTurnsImportRequest is the exported alias of the import request.
type SpeakerTurnsImportRequest = speakerTurnsImportRequest

// SpeakerDetailPerson is one person in the projected detail.speakers.
type speakerDetailPerson struct {
	ID         SpeakerID `json:"id"`
	Name       string    `json:"name,omitempty"`
	Me         bool      `json:"me,omitempty"`
	MergedInto SpeakerID `json:"merged_into,omitempty"`
	Minor      bool      `json:"minor,omitempty"`
	Seconds    float64   `json:"seconds,omitempty"`
	Lines      int       `json:"lines,omitempty"`
	Samples    []float64 `json:"samples,omitempty"`
}

// SpeakerDetailPerson is the exported alias of a projected person.
type SpeakerDetailPerson = speakerDetailPerson

// SpeakerDetail is the projected detail.speakers shape.
type speakerDetail struct {
	Rev        int64                 `json:"rev"`
	State      string                `json:"state"`
	Reason     string                `json:"reason"`
	Quality    string                `json:"quality"`
	Source     string                `json:"source"`
	Done       *float64              `json:"done,omitempty"`
	End        *float64              `json:"end,omitempty"`
	People     []SpeakerDetailPerson `json:"people"`
	Candidates []string              `json:"candidates"`
	Spans      []SpeakerTurn         `json:"spans"`
	Covered    [][2]float64          `json:"covered"`
	Trimmed    bool                  `json:"trimmed"`
}

// SpeakerDetail is the exported alias of detail.speakers.
type SpeakerDetail = speakerDetail

// SpeakerEditOutcome reports one edit result and the server-computed undo.
type speakerEditOutcome struct {
	Undo        []SpeakerEditOp
	Changed     bool
	SpeakersRev int64
}

// SpeakerEditOutcome is the exported alias of the edit outcome.
type SpeakerEditOutcome = speakerEditOutcome
