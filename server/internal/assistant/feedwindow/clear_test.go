package feedwindow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

// clearStore is the part of the durable store a clear-floor read uses. The embedded Store is nil: the test proves the
// read path never reaches another store method, and MarkFeedSent counts any reconciliation write it must not make.
type clearStore struct {
	conv        *db.LogicalConversation
	err         error
	logicalRead int
	feedWrites  int
}

func (s *clearStore) LogicalConversation(_ context.Context, _, _ string) (*db.LogicalConversation, error) {
	s.logicalRead++
	return s.conv, s.err
}

// MarkFeedSent counts a reconciliation write the read path must never make.
func (s *clearStore) MarkFeedSent(context.Context, string, string, time.Time, json.RawMessage) ([]db.FeedRow, error) {
	s.feedWrites++
	return nil, nil
}

// The clear floor is durable state, not component state: a new store handle (the next read or a restart) resolves
// the same boundary, and resolving it only reads the logical conversation. Paged reads before and after the floor
// keep using it, so clipping cannot expose the cleared range or change what survives a restart.
func TestClearFloorSurvivesAStatelessRestart(t *testing.T) {
	ctx := t.Context()
	floor := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	stored := &db.LogicalConversation{ClearFloorAt: &floor}
	open := func() *clearStore { return &clearStore{conv: stored} }

	first := open()
	at, err := ClearFloorAt(ctx, first, "mac", "chat")
	if err != nil || at == nil || !at.Equal(floor) {
		t.Fatalf("first read floor = %v, err %v; want %v", at, err, floor)
	}
	restarted := open()
	at, err = ClearFloorAt(ctx, restarted, "mac", "chat")
	if err != nil || at == nil || !at.Equal(floor) {
		t.Fatalf("read after restart floor = %v, err %v; want %v", at, err, floor)
	}
	if first.logicalRead != 1 || restarted.logicalRead != 1 || first.feedWrites+restarted.feedWrites != 0 {
		t.Fatalf("store reads %d/%d, feed writes %d; want one logical read each and no writes",
			first.logicalRead, restarted.logicalRead, first.feedWrites+restarted.feedWrites)
	}

	since, now := floor.Add(-time.Hour), floor.Add(time.Hour)
	after, ok := Start("chat", since, now, at, false)
	if !ok {
		t.Fatal("a read after the clear floor was refused")
	}
	if position, _ := after.After(); !position.Equal(floor) {
		t.Fatalf("after-floor page starts at %v, want %v", position, floor)
	}
	before, ok := Start("chat", since, now, at, true)
	if !ok || !before.Until().Equal(floor) {
		t.Fatalf("before-floor page: ok %v, until %v; want true and %v", ok, before.Until(), floor)
	}
}

// A store without logical conversations, a conversation row without a floor and a missing row all mean the same
// thing: no boundary and no error. A real store error still reaches the route as unavailable.
func TestClearFloorAbsentAndFailed(t *testing.T) {
	ctx := t.Context()
	if at, err := ClearFloorAt(ctx, nil, "mac", "chat"); err != nil || at != nil {
		t.Fatalf("nil store: %v, %v; want no floor", at, err)
	}
	for _, conv := range []*db.LogicalConversation{nil, {}} {
		at, err := ClearFloorAt(ctx, &clearStore{conv: conv}, "mac", "chat")
		if err != nil || at != nil {
			t.Fatalf("conversation %+v: floor %v, err %v; want none", conv, at, err)
		}
	}
	want := errors.New("store unavailable")
	if _, err := ClearFloorAt(ctx, &clearStore{err: want}, "mac", "chat"); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}
