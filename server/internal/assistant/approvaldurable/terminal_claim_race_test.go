package approvaldurable

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// TestTerminalClaimConcurrentOnlyOneWins pins the other half of the lock-check
// invariant: expiry, cancellation and owner resolution all pass through the
// same terminal claim, so concurrent callbacks cannot publish two outcomes.
func TestTerminalClaimConcurrentOnlyOneWins(t *testing.T) {
	card := &drQuarantineCard{
		ix:       proto.Interaction{ID: "ix_terminal_race"},
		prepared: &Prepared{},
		done:     make(chan proto.Resolution, 1),
		resolved: make(chan struct{}),
	}
	port := &drQuarantineResolvePort{card: card}

	const callers = 32
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if (ResolveFlow{}).EndPreparedIfBy(port, card, "expired", "", "the window ended", nil, "") {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("terminal claims won = %d, want exactly 1", got)
	}
	if !card.prepared.Terminal || !card.Claimed() {
		t.Fatal("winning claim did not mark the card terminal and claimed")
	}
}

// TestTerminalClaimGuardRejectsStaleCallback keeps a delayed timer from ending
// a card whose state changed while its callback was waiting.
func TestTerminalClaimGuardRejectsStaleCallback(t *testing.T) {
	card := &drQuarantineCard{
		ix:       proto.Interaction{ID: "ix_stale_timer"},
		prepared: &Prepared{},
		done:     make(chan proto.Resolution, 1),
		resolved: make(chan struct{}),
	}
	port := &drQuarantineResolvePort{card: card}
	if (ResolveFlow{}).EndPreparedIfBy(port, card, "expired", "", "stale timer",
		func(*Prepared) bool { return false }, "") {
		t.Fatal("a guard that rejected the current state won the terminal claim")
	}
	if card.prepared.Terminal || card.Claimed() {
		t.Fatal("rejected stale callback marked the card terminal")
	}
}
