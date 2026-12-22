package supervisequeue

import "sync"

// Unreachable is the conversations the server saw refuse every message it sends (#38697): a refusal for good whose
// code FoldsRefusalNotice names. A card skips such a conversation on its way up instead of waiting there, and goes to
// the owner when no conversation it could go to is left. Only what the server saw on its own sends puts a conversation
// here, never what a conversation or an Agent says about itself; being busy, slow, offline or silent does not either,
// nor a send that failed as gone: that class also covers a runtime missing on the computer, which a setup fixes, and a
// card whose conversation is gone already falls back (relay_drain.go). A message that goes in takes it out again
// (Clear). It is kept in memory: after a restart the first refused send notes it again.
//
// Its lock is a leaf: no method calls out while holding it, so it may be used under any other lock. The zero value is
// empty and ready to use.
type Unreachable struct {
	mu sync.Mutex
	by map[string]string // conversation → the code it refused a message with
}

// Note records that conversation conv refused a message with code, a refusal of every message.
func (u *Unreachable) Note(conv, code string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.by == nil {
		u.by = map[string]string{}
	}
	u.by[conv] = code
}

// Has says whether conversation conv takes no message, as far as the server saw.
func (u *Unreachable) Has(conv string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, ok := u.by[conv]
	return ok
}

// Clear records that conversation conv took a message: it is reachable again.
func (u *Unreachable) Clear(conv string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.by, conv)
}
