package assistant

// A queued edit belongs to the conversation, not to the process that was
// answering when it arrived. In particular, reconnects keep the same book.
type modeEdit struct {
	mode, effort string
	failed       bool
}

// PendingModes reads an immutable snapshot, including during a control ACK.
func (s *Sessions) PendingModes(id string) (mode, effort string, failed bool) {
	v, _ := s.edits.Load(id)
	e, _ := v.(modeEdit)
	return e.mode, e.effort, e.failed
}

// RememberModes replaces the pending snapshot under the session write reservation.
func (s *Sessions) RememberModes(id, mode, effort string, failed bool) {
	if mode == "" && effort == "" {
		s.edits.Delete(id)
		return
	}
	s.edits.Store(id, modeEdit{mode, effort, failed})
}
