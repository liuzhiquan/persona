package memorybridge

import "context"

// sessionGate serializes only one conversation's feedback batches. Unlike
// fixed stripes it never makes an unrelated conversation wait behind a slow
// provider, and acquisition stops when the request or manager run context ends.
type sessionGate struct {
	token chan struct{}
	refs  int
}

func (s *Service) acquireSession(ctx context.Context, conversationID string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.gatesMu.Lock()
	gate := s.gates[conversationID]
	if gate == nil {
		gate = &sessionGate{token: make(chan struct{}, 1)}
		s.gates[conversationID] = gate
	}
	gate.refs++
	s.gatesMu.Unlock()

	select {
	case gate.token <- struct{}{}:
		return func() {
			<-gate.token
			s.releaseSession(conversationID, gate)
		}, nil
	case <-ctx.Done():
		s.releaseSession(conversationID, gate)
		return nil, ctx.Err()
	}
}

func (s *Service) releaseSession(conversationID string, gate *sessionGate) {
	s.gatesMu.Lock()
	defer s.gatesMu.Unlock()
	gate.refs--
	if gate.refs == 0 && s.gates[conversationID] == gate {
		delete(s.gates, conversationID)
	}
}
