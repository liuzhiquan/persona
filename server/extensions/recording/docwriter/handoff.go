package docwriter

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nwverse/persona/sdk/go/kbdoc"
)

// HandoffRecord is one persisted meeting-to-Agent handoff attempt.
type handoffRecord struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	MachineID  string    `json:"machine_id"`
	SessionID  string    `json:"session_id"`
	Title      string    `json:"title"`
	Transcript bool      `json:"transcript"`
	State      string    `json:"state"`
	Problem    string    `json:"problem,omitempty"`
}

// HandoffRecord is the persisted handoff projection.
type HandoffRecord = handoffRecord

// MaxMeetingHandoffs is how many handoff records meeting.json keeps.
const MaxMeetingHandoffs = 20

// ReadMeetingHandoffs returns the persisted handoff attempts (oldest first).
func (s *Service) ReadMeetingHandoffs(ctx context.Context, id string) ([]HandoffRecord, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, ErrNotFound
	}
	rec, err := s.readRecord(ctx, did)
	if err != nil {
		return nil, err
	}
	if !rec.hasMeta {
		return nil, ErrNotFound
	}
	return decodeHandoffs(rec.meeting["handoffs"])
}

func decodeHandoffs(raw json.RawMessage) ([]HandoffRecord, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return []HandoffRecord{}, nil
	}
	var out []HandoffRecord
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, validationError(nil, "meeting handoffs are not valid JSON: %v", err)
	}
	if out == nil {
		out = []HandoffRecord{}
	}
	return out, nil
}

// AppendMeetingHandoff stores one handoff record in meeting.json, keeping the
// most recent MaxMeetingHandoffs entries. The returned slice is the kept set.
func (s *Service) AppendMeetingHandoff(ctx context.Context, id string, h HandoffRecord) ([]HandoffRecord, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, ErrNotFound
	}
	var kept []HandoffRecord
	_, _, err = s.commitMeeting(ctx, did, "", func(rec *rawMeeting) (kbdoc.Commit, bool, error) {
		if !rec.hasMeta {
			return kbdoc.Commit{}, false, ErrNotFound
		}
		items, err := decodeHandoffs(rec.meeting["handoffs"])
		if err != nil {
			return kbdoc.Commit{}, false, err
		}
		items = append(items, h)
		if len(items) > MaxMeetingHandoffs {
			items = items[len(items)-MaxMeetingHandoffs:]
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return kbdoc.Commit{}, false, err
		}
		rec.meeting["handoffs"] = raw
		kept = items
		return rec.meetingCommit(did), true, nil
	})
	if err != nil {
		return nil, err
	}
	return kept, nil
}
