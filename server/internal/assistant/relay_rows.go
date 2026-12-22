package assistant

import (
	"context"
	"errors"
	"slices"

	"github.com/nwverse/persona/server/internal/assistant/relayrows"
)

// flushRelayLocked writes only the named conversations' rows, releasing relays.mu over the I/O.
// ErrNotReady means the caller still owes a whole-state save.
func (s *Service) flushRelayLocked(ids ...string) error {
	b := &s.relays
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.runCtx()), relayWriteTimeout)
	defer cancel()
	err := b.rows.Unlocked(ctx, &b.mu, &b.st, &b.persisted, ids...)
	if err != nil && !errors.Is(err, relayrows.ErrNotReady) {
		s.observeStoreWriteErr(err)
		s.logf("save conversation relay rows: %v", err)
	}
	return err
}

// saveRelayRowsLocked is saveRelayBestEffortLocked for a change confined to these conversations.
func (s *Service) saveRelayRowsLocked(ids ...string) {
	bound := s.boundWriterLease()
	switch err := s.flushRelayLocked(ids...); {
	case errors.Is(err, relayrows.ErrNotReady):
		s.saveRelayBestEffortLocked()
	case err != nil:
		s.scheduleRelayRetryLocked(bound, err)
	}
}

// admitRelayRowsLocked queues a conversation_send and persists it without holding up other conversations.
func (s *Service) admitRelayRowsLocked(to, from string, durable bool, apply func(*relayState)) (int, error) {
	b := &s.relays
	bound := s.boundWriterLease()
	before := slices.Clone(b.st.Queue[to])
	apply(&b.st)
	after := slices.Clone(b.st.Queue[to])
	err := s.flushRelayLocked(to, from)
	if errors.Is(err, relayrows.ErrNotReady) {
		err = s.saveRelayLocked()
	}
	if err == nil {
		return len(after), nil // the lock was released: a drain may have taken it already
	}
	// Refuse only while what this send changed is still untouched; otherwise another writer owns it now.
	if durable && b.loaded && !b.draining[to] && relayrows.Refused(before, after, b.st.Queue[to]) {
		b.st.Queue[to] = mergeRelayQueueSlice(to, after, before, b.st.Queue[to], false, true)
		return 0, err
	}
	if durable && !b.loaded {
		return 0, err
	}
	s.scheduleRelayRetryLocked(bound, err)
	return len(after), nil
}
