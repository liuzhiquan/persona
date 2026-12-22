package artifactapp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

type fakeBusStore struct {
	BusStore
	mu       sync.Mutex
	current  db.ArtifactStateItem
	found    bool
	getErr   error
	setErr   error
	setCalls int
}

func (s *fakeBusStore) GetArtifactState(context.Context, string, string, string, string, string) (db.ArtifactStateItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current, s.found, s.getErr
}

func (s *fakeBusStore) SetArtifactState(_ context.Context, _, _, _ string, in db.ArtifactStateWrite) (db.ArtifactStateItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setCalls++
	if s.setErr != nil {
		return db.ArtifactStateItem{}, s.setErr
	}
	s.current = db.ArtifactStateItem{Key: in.Key, Scope: in.Scope, Value: in.Value, Revision: 8}
	s.found = true
	return s.current, nil
}

func (s *fakeBusStore) setCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setCalls
}

func pendingLen(p *Pending) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ops)
}

func TestStatePreflightConflictDoesNotStageDraft(t *testing.T) {
	store := &fakeBusStore{current: db.ArtifactStateItem{Revision: 7}, found: true}
	var pending Pending
	app := New(store, &pending)
	now := time.Now().UTC()
	wrongRevision := int64(6)
	art := db.PublishedArtifact{ArtifactID: "art", Title: "Page"}
	params := assistantwire.ArtifactStateSetParams{
		Scope: assistantwire.ArtifactStateScopePublicRead, Key: "guest", Value: []byte(`{"ok":true}`), IfMatch: &wrongRevision,
	}
	if _, err := app.SetState(context.Background(), now, 10, "issuer", "owner", "manager", art, params, db.ArtifactStateLimits{}); err == nil {
		t.Fatal("stale If-Match succeeded")
	}
	if got := pendingLen(&pending); got != 0 {
		t.Fatalf("conflict staged %d operations", got)
	}
	if got := store.setCallCount(); got != 0 {
		t.Fatalf("conflict reached writes %d times", got)
	}

	matchingRevision := int64(7)
	params.IfMatch = &matchingRevision
	res, err := app.SetState(context.Background(), now, 10, "issuer", "owner", "manager", art, params, db.ArtifactStateLimits{})
	if err != nil {
		t.Fatalf("matching If-Match: %v", err)
	}
	if got := pendingLen(&pending); got != 1 {
		t.Fatalf("matching preflight staged %d operations", got)
	}
	if got := store.setCallCount(); got != 0 {
		t.Fatalf("pending confirmation wrote immediately %d times", got)
	}

	interaction := "interaction"
	if err := pending.Bind(now, "issuer", "manager", string(res.PendingID), interaction, "question", "Confirm", "Decline"); err != nil {
		t.Fatal(err)
	}
	op, ok := pending.Take(now, "issuer", interaction, string(res.PendingID))
	if !ok {
		t.Fatal("confirmed operation was not consumed")
	}
	event, err := app.Apply(context.Background(), now, "issuer", "owner", db.ArtifactStateLimits{}, op)
	if err != nil || event.Status != assistantwire.ArtifactStateSettledApplied {
		t.Fatalf("apply = (%+v, %v)", event, err)
	}
	if got := store.setCallCount(); got != 1 {
		t.Fatalf("confirmed apply wrote %d times", got)
	}
}

func TestApplyFailureReturnsOriginalErrorAndSettlementCode(t *testing.T) {
	writeErr := errors.New("state write unavailable")
	store := &fakeBusStore{setErr: writeErr}
	var pending Pending
	app := New(store, &pending)
	op := &Operation{
		pendingID: "pending", issuer: "issuer", artifactID: "art",
		op: assistantwire.ArtifactStateOpSet, scope: db.ArtifactStatePublicRead,
		key: "guest", value: []byte(`1`),
	}
	event, err := app.Apply(context.Background(), time.Now().UTC(), "issuer", "owner", db.ArtifactStateLimits{}, op)
	if !errors.Is(err, writeErr) {
		t.Fatalf("Apply error = %v, want original write error", err)
	}
	if event.Status != assistantwire.ArtifactStateSettledFailed || event.ErrorCode != "unavailable" {
		t.Fatalf("failure event = %+v", event)
	}
}
