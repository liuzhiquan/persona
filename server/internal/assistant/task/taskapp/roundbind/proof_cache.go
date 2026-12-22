package roundbind

import (
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

const (
	openRowWeakTTL   = 2 * time.Minute
	openRowStrongTTL = 10 * time.Minute
)

type proofLookKey struct {
	machine, session, status string
	rev                      int64
	updatedAt, conn          time.Time
	gen                      uint64
}

type cachedRowProof struct {
	look proofLookKey
	at   time.Time
	end  string
}

type cachedResumedLook struct {
	resumedAt time.Time
	target    proofLookKey
}

func makeProofLook(c proto.Session, conn time.Time, gen uint64) proofLookKey {
	look := proofLookKey{machine: c.MachineID, session: c.SessionID, status: c.Status, rev: c.Rev, conn: conn, gen: gen}
	if c.Rev == 0 {
		look.updatedAt = c.UpdatedAt
	}
	return look
}

// ProofCache holds connection-generation-scoped transcript proof caches (closed, aborted, open-row
// TTL, and resumed-look dedup) for task turn recovery. Callers synchronize access under their turn
// ledger mutex.
type ProofCache struct {
	closed        map[[2]string]cachedRowProof
	aborted       map[[2]string]cachedRowProof
	openRow       map[[2]string]cachedRowProof
	resumedLooked map[string]cachedResumedLook
	connGen       map[string]uint64
}

// Gen returns the current proof connection generation for machine.
func (p *ProofCache) Gen(machine string) uint64 { return p.connGen[machine] }

// HasRows reports whether any per-session proof cache entry is present.
func (p *ProofCache) HasRows() bool { return len(p.closed)+len(p.aborted)+len(p.openRow) > 0 }

// OpenCached reports whether c has a fresh cached open-row proof for (conn, gen) at now, pruning an
// expired entry if found.
func (p *ProofCache) OpenCached(c proto.Session, conn time.Time, gen uint64, now time.Time) bool {
	ref := [2]string{c.MachineID, c.SessionID}
	look := makeProofLook(c, conn, gen)
	op, ok := p.openRow[ref]
	cached, expired := OpenRowCached(ok, op.look == look, look.rev == 0 && look.updatedAt.IsZero(), op.at, now, openRowWeakTTL, openRowStrongTTL)
	if expired {
		delete(p.openRow, ref)
	}
	return cached
}

// RowStatus returns whether c matches a cached closed or aborted proof for (conn, gen) and its end.
func (p *ProofCache) RowStatus(c proto.Session, conn time.Time, gen uint64) (closed, aborted bool, end string) {
	ref := [2]string{c.MachineID, c.SessionID}
	look := makeProofLook(c, conn, gen)
	return p.closed[ref].look == look, p.aborted[ref].look == look, p.closed[ref].end
}

// Aborted reports whether c matches a cached aborted proof for (conn, gen).
func (p *ProofCache) Aborted(c proto.Session, conn time.Time, gen uint64) bool {
	return p.aborted[[2]string{c.MachineID, c.SessionID}].look == makeProofLook(c, conn, gen)
}

// ResumedSeen reports whether todoID's resumedAt was already inspected for c at (conn, gen).
func (p *ProofCache) ResumedSeen(todoID string, resumedAt time.Time, c proto.Session, conn time.Time, gen uint64) bool {
	return p.resumedLooked[todoID] == (cachedResumedLook{resumedAt: resumedAt, target: makeProofLook(c, conn, gen)})
}

// SaveResumed records that todoID's resumedAt was inspected for c at (conn, gen).
func (p *ProofCache) SaveResumed(todoID string, resumedAt time.Time, c proto.Session, conn time.Time, gen uint64) {
	SetMapEntry(&p.resumedLooked, todoID, cachedResumedLook{resumedAt: resumedAt, target: makeProofLook(c, conn, gen)})
}

// NoteProof records a closed or aborted transcript proof for c at (conn, gen), clearing any
// conflicting cache entry for that session.
func (p *ProofCache) NoteProof(c proto.Session, conn time.Time, gen uint64, aborted bool, end string) {
	ref := [2]string{c.MachineID, c.SessionID}
	dst, other := &p.closed, &p.aborted
	if aborted {
		dst, other = &p.aborted, &p.closed
	}
	SetMapEntry(dst, ref, cachedRowProof{look: makeProofLook(c, conn, gen), end: end})
	delete(*other, ref)
	delete(p.openRow, ref)
}

// NoteOpen records an open-row proof for c at (conn, gen) timestamped at.
func (p *ProofCache) NoteOpen(c proto.Session, conn time.Time, gen uint64, at time.Time) {
	SetMapEntry(&p.openRow, [2]string{c.MachineID, c.SessionID}, cachedRowProof{look: makeProofLook(c, conn, gen), at: at})
}

// ClearClosed removes any closed proof for (machine, sid).
func (p *ProofCache) ClearClosed(machine, sid string) { delete(p.closed, [2]string{machine, sid}) }

// ClearRef removes closed, aborted, and open-row proofs for (machine, sid).
func (p *ProofCache) ClearRef(machine, sid string) {
	ref := [2]string{machine, sid}
	delete(p.closed, ref)
	delete(p.aborted, ref)
	delete(p.openRow, ref)
}

// DeleteTodo removes per-todo resumed-look state for todoID.
func (p *ProofCache) DeleteTodo(todoID string) { delete(p.resumedLooked, todoID) }

// InvalidateMachine bumps machine's connection generation and drops all cached proofs on machine.
func (p *ProofCache) InvalidateMachine(machine string) {
	SetMapEntry(&p.connGen, machine, p.connGen[machine]+1)
	for _, m := range []map[[2]string]cachedRowProof{p.closed, p.aborted, p.openRow} {
		for ref := range m {
			if ref[0] == machine {
				delete(m, ref)
			}
		}
	}
	for id, rl := range p.resumedLooked {
		if rl.target.machine == machine {
			delete(p.resumedLooked, id)
		}
	}
}

// Prune drops per-session cache entries not present in activeRefs (no-op if activeRefs is nil).
func (p *ProofCache) Prune(activeRefs map[[2]string]bool) {
	if activeRefs == nil {
		return
	}
	for _, m := range []map[[2]string]cachedRowProof{p.closed, p.aborted, p.openRow} {
		for ref := range m {
			if !activeRefs[ref] {
				delete(m, ref)
			}
		}
	}
}
