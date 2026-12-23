package approvaldurable

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// endByIDPort implements only the fleet lock/card lookup that EndPreparedByID
// uses. The embedded port supplies the rest and must remain untouched on the
// losing-claim path.
type endByIDPort struct {
	ResolvePort
	mu             sync.Mutex
	card           ClarifyCard
	recordEndCalls atomic.Int32
}

func (p *endByIDPort) FleetLock()   { p.mu.Lock() }
func (p *endByIDPort) FleetUnlock() { p.mu.Unlock() }
func (p *endByIDPort) CardByID(id string) ClarifyCard {
	if p.card == nil || (*p.card.IxPtr()).ID != id {
		return nil
	}
	return p.card
}
func (p *endByIDPort) CardCurrent(card ClarifyCard) bool { return card == p.card }
func (p *endByIDPort) RecordEndBy(string, string, string, *proto.Resolution) {
	p.recordEndCalls.Add(1)
}

// TestEndPreparedByIDKeepsPreparedPresenceWhenClaimLost is the P1 regression:
// a lifecycle cancellation racing an owner resolution loses the terminal
// arbitration, but the card is still prepared. EndPreparedByID must report
// that presence so the root skips its non-prepared cancellation/removal path.
func TestEndPreparedByIDKeepsPreparedPresenceWhenClaimLost(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal bool
	}{
		{"owner claim in flight", false},
		{"owner terminal already published", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := &drQuarantineCard{
				ix:       proto.Interaction{ID: "ix_prepared_claim"},
				prepared: &Prepared{Terminal: tc.terminal},
				claimed:  true,
				done:     make(chan proto.Resolution, 1),
				resolved: make(chan struct{}),
			}
			port := &endByIDPort{card: card}
			const callers = 16
			var wg sync.WaitGroup
			for i := 0; i < callers; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if !(ResolveFlow{}).EndPreparedByID(port, card.ix.ID, "cancelled", "caller gone", "") {
						t.Error("EndPreparedByID reported no prepared card after losing the claim")
					}
				}()
			}
			wg.Wait()
			if got := port.recordEndCalls.Load(); got != 0 {
				t.Fatalf("losing lifecycle call recorded %d extra ends; winner owns publication", got)
			}
		})
	}
}

// TestReplayJournalLegacyZeroCreatedAtUsesCutoff pins the old-record replay
// boundary: a zero CreatedAt and empty fingerprint select the update-time
// cutoff match even when WaitingUntil is set; the stored card's normal
// timestamp must not be compared against that zero value.
func TestReplayJournalLegacyZeroCreatedAtUsesCutoff(t *testing.T) {
	created := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	updated := created.Add(time.Minute)
	waitingUntil := created.Add(24 * time.Hour)
	storedCall := proto.Interaction{
		ID: "ix_legacy_replay", MachineID: "mac", SessionID: "s1", CreatedAt: created, Detachable: true,
	}
	// The reconnecting hook carries a fresh display timestamp, so the primary
	// occurrence lookup misses and the legacy cutoff fallback is used.
	ix := storedCall
	ix.CreatedAt = updated.Add(time.Second)
	legacy := JournalEntry{
		ID: ix.ID, MachineID: ix.MachineID, SessionID: ix.SessionID,
		UpdatedAt: updated, WaitingUntil: waitingUntil,
	}
	for _, tc := range []struct {
		name   string
		stored proto.Interaction
		want   bool
	}{
		{"stored call at the cutoff", storedCall, true},
		{"newer occurrence fails closed", func() proto.Interaction {
			newer := storedCall
			newer.CreatedAt = updated.Add(time.Second)
			return newer
		}(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flow := &JournalFlow{}
			flow.Journal.loaded = true
			flow.Journal.list = []JournalEntry{legacy}
			port := &legacyReplayPort{stored: tc.stored}
			entry, found, err := flow.ReplayJournal(port, context.Background(), ix)
			if err != nil {
				t.Fatal(err)
			}
			if found != tc.want {
				t.Fatalf("ReplayJournal found = %v, want %v (entry %+v)", found, tc.want, entry)
			}
			if found && entry.WaitingUntil.IsZero() {
				t.Fatal("the matched legacy entry lost its waiting deadline")
			}
		})
	}
}

type legacyReplayPort struct {
	DetachedReplayPort
	stored proto.Interaction
}

func (p *legacyReplayPort) ReplayStoredOccurrence(context.Context, proto.Interaction) (proto.Interaction, bool, bool, error) {
	return p.stored, true, true, nil
}
