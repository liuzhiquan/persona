package docwriter

import (
	"context"
	"time"
)

// ReadMeta reads recording id's meta.json.
func (s *Service) ReadMeta(ctx context.Context, id string) (*Meta, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, ErrNotFound
	}
	m, _, exists, err := s.loadMeta(ctx, did)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	return m, nil
}

// ReadSegments reads recording id's persisted transcript segments.
func (s *Service) ReadSegments(ctx context.Context, id string) ([]Segment, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, ErrNotFound
	}
	return s.loadSegments(ctx, did)
}

// NameSourceOf reports where meta's display name comes from ("" when it is
// named only by its start or day fallback).
func NameSourceOf(m *Meta) string {
	if m == nil {
		return ""
	}
	return nameSource(m)
}

// RecordingName derives the display name for meta in zone.
func RecordingName(m *Meta, zone *time.Location) string {
	if m == nil {
		return ""
	}
	return recordingName(m, zone)
}
