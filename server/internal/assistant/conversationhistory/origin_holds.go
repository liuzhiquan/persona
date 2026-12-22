package conversationhistory

import "sync"

// OriginHolds counts the starts that note a conversation's origin before their computer is asked (a visitor's start:
// the note has to be there before the conversation's first callback), so a start that was never sent takes its note
// back and repeated refusals do not pile notes up in the book. A note is taken back only when no start that held its
// id has an answer that may mean its computer got the request, the note filled an empty place under the hold, and
// nothing has written that place since. Anything less keeps it: a note left behind costs one entry, a note taken from a
// conversation that did start would make a visitor's conversation the owner's.
//
// The zero value is ready. Its own lock is taken inside the book's, never around it.
type OriginHolds[T comparable] struct {
	mu   sync.Mutex
	held map[string]*originHold[T]
}

type originHold[T comparable] struct {
	starts int  // the starts holding the id now
	noted  *T   // the note the first write under the hold put where there was none; nil: none, or it was written again
	wrote  bool // a note was written under the hold
	kept   bool // a start's request may have reached its computer (Answered), or the book could not be read at an End
}

// Begin holds id for one start, before it notes the origin. Each Begin is ended by one End.
func (h *OriginHolds[T]) Begin(id string) {
	if id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		h.held = map[string]*originHold[T]{}
	}
	if h.held[id] == nil {
		h.held[id] = &originHold[T]{}
	}
	h.held[id].starts++
}

// Noted is told every note written for id, under the book's lock: n is what was written, and fresh says the book had
// none for id before. Only the first write under a hold can be the hold's own; a later one voids it, whoever wrote it.
func (h *OriginHolds[T]) Noted(id string, fresh bool, n T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	hold := h.held[id]
	if hold == nil {
		return
	}
	if hold.noted = nil; !hold.wrote && fresh {
		hold.noted = &n
	}
	hold.wrote = true
}

// Answered is told how the request of a start holding id ended, before its End: unsent says the answer proves its
// computer never got the request. Any other answer, a success too, means a conversation may run under id, so the note
// stays whatever the start does next. A start that fails before it asks has no answer.
func (h *OriginHolds[T]) Answered(id string, unsent bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if hold := h.held[id]; hold != nil && !unsent {
		hold.kept = true
	}
}

// End ends one start's hold on id, under the book's lock; readable is false while the book cannot be read, which
// keeps the note. When the last hold ends and the note may go, End deletes it from origins and reports true: the
// caller saves the book.
func (h *OriginHolds[T]) End(origins map[string]*T, id string, readable bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	hold := h.held[id]
	if hold == nil {
		return false
	}
	hold.kept = hold.kept || !readable
	if hold.starts--; hold.starts > 0 {
		return false
	}
	delete(h.held, id)
	now := origins[id]
	if hold.kept || hold.noted == nil || now == nil || *now != *hold.noted {
		return false
	}
	delete(origins, id)
	return true
}
