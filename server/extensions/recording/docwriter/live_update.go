package docwriter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/kbport"
)

// ErrLiveStale reports an UpdateLive callback that found the live document
// already changed or missing the entry it meant to update.
var ErrLiveStale = errors.New("live document changed")

// ReadLiveDoc returns recording id's persisted live log. A recording without
// live.json yields an empty document.
func (s *Service) ReadLiveDoc(ctx context.Context, id string) (Live, error) {
	did, err := domainID(id)
	if err != nil {
		return Live{}, ErrNotFound
	}
	rec, err := s.readRecord(ctx, did)
	if err != nil {
		return Live{}, err
	}
	if !rec.hasMeta {
		return Live{}, ErrNotFound
	}
	l, _, err := s.readLive(ctx, did)
	return l, err
}

// UpdateLive reads live.json, applies fn under a bounded SHA CAS loop and
// persists the document when fn reports a change. The callback must not keep
// pointers into the document after returning.
func (s *Service) UpdateLive(ctx context.Context, id string, fn func(*Live) (bool, error)) (Live, error) {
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
		next := l
		if next.Segments != nil {
			next.Segments = append([]LiveSegment(nil), l.Segments...)
		}
		if next.Asks != nil {
			next.Asks = append([]LiveAsk(nil), l.Asks...)
		}
		if next.Topics != nil {
			next.Topics = append([]LiveTopic(nil), l.Topics...)
		}
		if next.Highlights != nil {
			next.Highlights = append([]LiveHighlight(nil), l.Highlights...)
		}
		changed, err := fn(&next)
		if err != nil {
			return Live{}, err
		}
		if !changed {
			return l, nil
		}
		// Keep the stored bytes counter coherent with the lines it carries.
		size := 0
		for _, sg := range next.Segments {
			size += len(sg.Text)
		}
		next.Bytes = size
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

// SetAsks replaces recording id's live asks when they differ from the stored
// ones, bumping asks_rev. The returned document is the durable one.
func (s *Service) SetAsks(ctx context.Context, id string, asks []LiveAsk) (Live, error) {
	return s.UpdateLive(ctx, id, func(l *Live) (bool, error) {
		if sameAsks(l.Asks, asks) {
			return false, nil
		}
		if l.AsksRev < 0 {
			l.AsksRev = 0
		}
		l.AsksRev++
		l.Asks = append([]LiveAsk(nil), asks...)
		return true, nil
	})
}

func sameAsks(a, b []LiveAsk) bool {
	if len(a) != len(b) {
		return false
	}
	ra, _ := json.Marshal(a)
	rb, _ := json.Marshal(b)
	return string(ra) == string(rb)
}

// UpdateAsk changes one pending ask of recording id by id. ErrLiveStale is
// returned when the ask was removed or is no longer pending.
func (s *Service) UpdateAsk(ctx context.Context, id, askID string, fn func(*LiveAsk) error) (Live, error) {
	return s.UpdateLive(ctx, id, func(l *Live) (bool, error) {
		for i := range l.Asks {
			if !strings.EqualFold(l.Asks[i].ID, askID) {
				continue
			}
			if l.Asks[i].State != "pending" {
				return false, ErrLiveStale
			}
			before, _ := json.Marshal(l.Asks[i])
			if err := fn(&l.Asks[i]); err != nil {
				return false, err
			}
			after, _ := json.Marshal(l.Asks[i])
			if string(before) == string(after) {
				return false, nil
			}
			l.AsksRev++
			return true, nil
		}
		return false, ErrLiveStale
	})
}

// AppendAnAsk appends a new ask (or replaces the failed one with the same id)
// under CAS and bumps asks_rev.
func (s *Service) ReplaceAsk(ctx context.Context, id string, ask LiveAsk) (Live, error) {
	return s.UpdateLive(ctx, id, func(l *Live) (bool, error) {
		out := make([]LiveAsk, 0, len(l.Asks)+1)
		for _, existing := range l.Asks {
			if strings.EqualFold(existing.ID, ask.ID) {
				continue
			}
			out = append(out, existing)
		}
		if len(out) >= 100 {
			return false, fmt.Errorf("%w: asks full", ErrInvalidRequest)
		}
		l.AsksRev++
		out = append(out, ask)
		l.Asks = out
		return true, nil
	})
}
