package readonlyreport

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
)

const (
	// Token length stays 64 hex characters. Its 8-character prefix is the
	// process generation, letting a restarted node reject an old token as stale
	// instead of silently treating it as an unknown credential.
	tokenLen     = 64
	epochHexLen  = 8
	tokenEntropy = tokenLen - epochHexLen
)

// Status values returned by Check.
const (
	StatusMissing = "missing"
	StatusLive    = "live"
	StatusPending = "pending"
	StatusDead    = "dead"
)

type grant struct {
	pane, session string
	ready         chan struct{}
	binary        binaryIdentity
}

// Registry holds a node process's reporting grants. A resident process shares
// one Registry across its Node generations through connectionCarry; a
// restarted process starts a new Registry with a new token epoch, so old tokens
// are rejected as stale.
type Registry struct {
	mu     sync.Mutex
	epoch  string
	grants map[string]*grant
	shared bool
	held   []heldImage
}

// New returns a Registry owned by one standalone Node/process.
func New() *Registry {
	return &Registry{grants: map[string]*grant{}}
}

// NewShared returns a Registry carried across Node generations in one resident
// process.
func NewShared() *Registry {
	r := New()
	r.shared = true
	return r
}

// GrantView is an immutable view of one grant for the RPC path.
type GrantView struct {
	session string
	pane    string
	ready   <-chan struct{}
}

func (g GrantView) Session() string        { return g.session }
func (g GrantView) Pane() string           { return g.pane }
func (g GrantView) Ready() <-chan struct{} { return g.ready }

func (r *Registry) ensureEpochLocked() (string, error) {
	if r.epoch == "" {
		var b [epochHexLen / 2]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		r.epoch = hex.EncodeToString(b[:])
	}
	return r.epoch, nil
}

func randomTokenEntropy() (string, error) {
	var b [tokenEntropy / 2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func isHexToken(s string) bool {
	if len(s) != tokenLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// Issue adds an unbound grant and prunes bound grants proven dead in p.
func (r *Registry) Issue(binary string, p Presence) (string, error) {
	identity := identifyBinary(binary)
	entropy, err := randomTokenEntropy()
	if err != nil {
		return "", err
	}
	file, info := holdImage(binary)
	r.mu.Lock()
	defer r.mu.Unlock()
	epoch, err := r.ensureEpochLocked()
	if err != nil {
		if file != nil {
			_ = file.Close()
		}
		return "", err
	}
	if r.grants == nil {
		r.grants = map[string]*grant{}
	}
	r.pruneLocked(p)
	identity.info = r.keepLocked(file, info)
	token := epoch + entropy
	r.grants[token] = &grant{ready: make(chan struct{}), binary: identity}
	return token, nil
}

// Bind binds token to pane and session. waiting keeps the ready channel open
// until a waiting row is attached to its thread, preserving the terminal waiting
// start order. Binding revokes any other grant for the same pane or session.
func (r *Registry) Bind(token, pane, session string, waiting bool) bool {
	if token == "" || pane == "" || session == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.grants[token]
	if !ok {
		return false
	}
	for other, candidate := range r.grants {
		if other != token && (candidate.pane == pane || candidate.session == session) {
			r.revokeLocked(other)
		}
	}
	if g, ok = r.grants[token]; !ok {
		return false
	}
	g.pane, g.session = pane, session
	if g.ready != nil && !waiting {
		close(g.ready)
		g.ready = nil
	}
	return true
}

// RebindPane moves grants bound to pane/oldSession to newSession when a waiting
// row attaches to its real thread, keeping any other grant for the pane or new
// session from surviving.
func (r *Registry) RebindPane(pane, oldSession, newSession string) {
	if r == nil || pane == "" || oldSession == "" || newSession == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for token, g := range r.grants {
		if g.pane != pane || g.session != oldSession {
			continue
		}
		for other, candidate := range r.grants {
			if other != token && (candidate.pane == pane || candidate.session == newSession) {
				r.revokeLocked(other)
			}
		}
		if g, ok := r.grants[token]; ok {
			g.session = newSession
			if g.ready != nil {
				close(g.ready)
				g.ready = nil
			}
		}
	}
}

func (r *Registry) revokeLocked(token string) {
	if g, ok := r.grants[token]; ok {
		if g.ready != nil {
			close(g.ready)
		}
		delete(r.grants, token)
	}
}

func (r *Registry) Revoke(token string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.revokeLocked(token)
	r.mu.Unlock()
}

func (r *Registry) RevokePane(pane string) {
	if r == nil || pane == "" {
		return
	}
	r.mu.Lock()
	for token, g := range r.grants {
		if g.pane == pane {
			r.revokeLocked(token)
		}
	}
	r.mu.Unlock()
}

func (r *Registry) RevokeSession(session string) {
	if r == nil || session == "" {
		return
	}
	r.mu.Lock()
	for token, g := range r.grants {
		if g.session == session {
			r.revokeLocked(token)
		}
	}
	r.mu.Unlock()
}

// RevokeAll drops every grant, closes the issued binaries it holds and returns
// how many grants were removed.
func (r *Registry) RevokeAll() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	count := len(r.grants)
	for token := range r.grants {
		r.revokeLocked(token)
	}
	r.grants = nil
	r.releaseHeldLocked()
	return count
}

// RevokeAllOwned drops every grant for a standalone Node when its Serve ends.
// A shared resident registry survives Node replacement and is cleared only when
// the process exits.
func (r *Registry) RevokeAllOwned() int {
	if r == nil || r.shared {
		return 0
	}
	return r.RevokeAll()
}

// Prune drops bound grants whose session is no longer live once p is ready.
func (r *Registry) Prune(p Presence) {
	if r == nil || (p.hostReady == nil && !p.ready) {
		return
	}
	r.mu.Lock()
	r.pruneLocked(p)
	r.mu.Unlock()
}

func (r *Registry) pruneLocked(p Presence) {
	if p.hostReady == nil && !p.ready {
		return
	}
	for token, g := range r.grants {
		if g.pane == "" || g.session == "" || !p.ReadyFor(g.pane) {
			continue
		}
		if !SessionLive(g.session, g.pane, p) {
			r.revokeLocked(token)
		}
	}
}

// Check looks up token and verifies its bound session against p. A dead grant
// is revoked; an unbound grant is live for discovery and waits on ready for
// calls; a pending registry (state still loading or no host snapshot yet) is
// not revoked.
func (r *Registry) Check(token string, p Presence) (GrantView, string) {
	if r == nil {
		return GrantView{}, StatusMissing
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.grants[token]
	if !ok {
		return GrantView{}, StatusMissing
	}
	view := GrantView{session: g.session, pane: g.pane, ready: g.ready}
	if g.session == "" {
		return view, StatusLive
	}
	if !p.ReadyFor(g.pane) {
		return view, StatusPending
	}
	if !SessionLive(g.session, g.pane, p) {
		r.revokeLocked(token)
		return view, StatusDead
	}
	return view, StatusLive
}

// Has reports whether token is still granted (for tests and diagnostics).
func (r *Registry) Has(token string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.grants[token]
	return ok
}

// Len returns the number of active grants.
func (r *Registry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.grants)
}

// Grant returns a bound grant view for tests.
func (r *Registry) Grant(token string) (GrantView, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.grants[token]
	if !ok {
		return GrantView{}, false
	}
	return GrantView{session: g.session, pane: g.pane, ready: g.ready}, true
}

// Epoch returns the process token prefix (for tests and diagnostics).
func (r *Registry) Epoch() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	epoch, _ := r.ensureEpochLocked()
	return epoch
}

func (r *Registry) MissingMessage(token string) string {
	if r == nil {
		return "invalid read-only report grant"
	}
	r.mu.Lock()
	epoch, _ := r.ensureEpochLocked()
	r.mu.Unlock()
	return missingMessage(token, epoch)
}

func missingMessage(token, epoch string) string {
	if epoch != "" && isHexToken(token) && !strings.HasPrefix(token, epoch) {
		return StaleRestartMessage()
	}
	return "invalid read-only report grant"
}

// Access returns the grant view, status and refusal message for an RPC kind.
// Pending grants are allowed only for filtered tool discovery; calls wait for
// readiness and are not revoked while the Node catches up after a reconnect.
func (r *Registry) Access(token string, p Presence, kind string) (GrantView, string, string) {
	view, status := r.Check(token, p)
	switch status {
	case StatusMissing:
		return view, status, r.MissingMessage(token)
	case StatusDead:
		return view, status, StaleGrantMessage()
	case StatusPending:
		if kind != "mcp.tools" {
			return view, status, PendingGrantMessage()
		}
	}
	return view, status, ""
}

func StaleGrantMessage() string {
	return "Read-only report grant has ended because its session or pane is no longer active"
}

func StaleRestartMessage() string {
	return "Read-only report grant is stale after a node process restart; resume the session to issue a new grant"
}

func PendingGrantMessage() string {
	return "Read-only report session is not ready yet"
}

// PeerTrusted authenticates the local socket caller as the same-user personad
// mcp helper: argv must be exactly the `mcp` subcommand, and the program it
// runs must be the binary recorded at grant issuance or the node's current
// binary.
//
// On Linux (NodePeer) the program is the file the kernel is running for pid,
// compared by device and inode; no path is consulted. The Registry keeps the
// issued binary open, so its identity cannot pass to another file, and a helper
// still running a removed old version keeps matching it.
//
// On macOS the check is by path: the kernel-recorded executable path and
// argv[0] must each hold, by file identity, the issued or current binary
// (binaryIdentity.matches), a different file at the same path is rejected, and
// a deleted issued path still authenticates its already-running helper.
//
// On a node restart the registry has a new epoch: a helper matching the new
// current binary reaches Check and gets the stale restart message, while an
// old-version helper that matches neither the empty new issuance nor the
// current binary is refused at this peer boundary.
func (r *Registry) PeerTrusted(token string, pid int, currentBinary string, peer Peer) bool {
	if pid <= 1 || peer.argv == nil || (peer.image == nil && peer.execPath == nil) {
		return false
	}
	peerArgv, err := peer.argv(pid)
	if err != nil || len(peerArgv) != 2 || peerArgv[1] != "mcp" {
		return false
	}
	r.mu.Lock()
	g := r.grants[token]
	var issued binaryIdentity
	if g != nil {
		issued = g.binary
	}
	r.mu.Unlock()
	if peer.image != nil {
		// Read the caller's image first: its running file keeps its inode while
		// the current binary is looked up, so equal identities are one file.
		image, err := peer.image(pid)
		if err != nil {
			return false
		}
		return issued.sameImage(image) || identifyBinary(currentBinary).sameImage(image)
	}
	peerExec, err := peer.execPath(pid)
	if err != nil {
		return false
	}
	current := identifyBinary(currentBinary)
	matches := func(path string) bool {
		if path == "" {
			return false
		}
		return issued.matches(path) || current.matches(path)
	}
	// Both the kernel executable path and argv[0] must name an allowed node
	// binary; argv[0] alone can be spoofed by an unrelated executable.
	return matches(peerExec) && matches(peerArgv[0])
}
