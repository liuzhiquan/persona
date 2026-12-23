package docwriter

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

const hubSegmentsFile = "hub_segments.json"

// HubPassLive and HubPassFinal are the persisted transcript passes.
const (
	HubPassLive  = "live"
	HubPassFinal = "final"
)

// WriteHubTranscriptFinal persists the merged final transcript to
// hub_segments.json with its timing reliability. The revision advances on
// every write and the write is a SHA CAS on the controlled auxiliary file.
func (s *Service) WriteHubTranscriptFinal(ctx context.Context, id, timing string, segs []HubSegment) (HubTranscript, error) {
	did, err := domainID(id)
	if err != nil {
		return HubTranscript{}, ErrNotFound
	}
	st, err := s.aux()
	if err != nil {
		return HubTranscript{}, err
	}
	if timing != timingExact && timing != timingTurn && timing != timingSpread {
		return HubTranscript{}, validationError(nil, "a hub transcript's timing must be exact, turn or spread")
	}
	clean := make([]HubSegment, 0, len(segs))
	for _, sg := range segs {
		sg.Text = strings.TrimSpace(strings.ToValidUTF8(sg.Text, "\uFFFD"))
		if sg.Text == "" {
			continue
		}
		clean = append(clean, sg)
	}
	var lastErr error
	for attempt := 1; attempt <= s.casAttempts; attempt++ {
		found, raw, sha, err := st.AuxRead(ctx, string(did), hubSegmentsFile)
		if err != nil {
			return HubTranscript{}, err
		}
		rev := int64(0)
		if found && len(raw) > 0 {
			var cur HubTranscript
			if err := json.Unmarshal(raw, &cur); err == nil {
				rev = cur.Rev
			}
		}
		next := HubTranscript{Rev: rev + 1, Pass: HubPassFinal, Timing: timing, Segments: clean}
		encoded, err := json.Marshal(next)
		if err != nil {
			return HubTranscript{}, err
		}
		_, _, err = st.AuxWrite(ctx, string(did), hubSegmentsFile, append(encoded, '\n'), sha, !found)
		if err == nil {
			return next, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return HubTranscript{}, ctx.Err()
		}
		if strings.Contains(err.Error(), "conflict") || strings.Contains(err.Error(), "unavailable") {
			continue
		}
		return HubTranscript{}, err
	}
	if lastErr == nil {
		lastErr = errors.New("hub transcript CAS retries exhausted")
	}
	return HubTranscript{}, lastErr
}

// ReadHubTranscriptSegments returns the current persisted hub transcript
// segments as the neutral alias list. A missing file yields an empty list.
func (s *Service) ReadHubTranscriptSegments(ctx context.Context, id string) ([]HubSegment, error) {
	doc, err := s.ReadHubTranscript(ctx, id)
	if err != nil {
		return nil, err
	}
	return doc.Segments, nil
}
