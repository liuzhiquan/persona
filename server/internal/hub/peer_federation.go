package hub

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/federation"
	"github.com/nwverse/persona/server/internal/hub/machineremove"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/mdns"
	"github.com/nwverse/persona/server/internal/wireids"
)

// Type aliases keep every root production and white-box call site compiling
// against the federation concrete types. The federation definitions stay
// unexported; these aliases introduce no app-exported-record.
type (
	peerLink        = federation.Link
	peerDialer      = federation.Dialer
	peerDialState   = federation.DialState
	linkTunnelState = federation.TunnelState
	tunnelConn      = federation.TunnelConn
	peerHello       = federation.Hello
	peerStreamOpen  = federation.StreamOpen
	peerInfo        = federation.Info
	peerCode        = federation.Code
	parsedPeerCode  = federation.ParsedCode
	meshRelayReq    = federation.RelayReq
	peerHTTPError   = federation.HTTPError
	peerTransport   = federation.Transport
	peerBackoff     = federation.Backoff
	peerOut         = federation.OutRecord
)

// Wire/behavior constants and sentinels. Values are the same singletons the
// moved code declares; root references bind to them.
const (
	rolePeer     = federation.RolePeer
	rolePeerPair = federation.RolePeerPair

	peerPath       = federation.PeerPath
	peerPairPath   = federation.PeerPairPath
	peerQueueLimit = federation.PeerQueueLimit

	peerCloseDuplicate = federation.PeerCloseDuplicate
	peerCloseUnpaired  = federation.PeerCloseUnpaired
	peerCloseSlow      = federation.PeerCloseSlow

	peerMethodHello  = federation.PeerMethodHello
	peerMethodUnpair = federation.PeerMethodUnpair
	peerMethodStream = federation.PeerMethodStream
	peerMethodRelay  = federation.PeerMethodRelay
)

var (
	errLinkStopping   = federation.ErrLinkStopping
	errLinkUnpaired   = federation.ErrLinkUnpaired
	errDuplicateLink  = federation.ErrDuplicateLink
	errHubUnreachable = federation.ErrHubUnreachable
	errNoTLS          = federation.ErrNoTLS
	errPeerPin        = federation.ErrPeerPin

	peerHelloMethod  = federation.PeerHelloMethod
	peerUnpairMethod = federation.PeerUnpairMethod
	peerStreamMethod = federation.PeerStreamMethod
	peerRelayMethod  = federation.PeerRelayMethod
)

// Function aliases for the pure cores root tests/helpers call. The generic
// raceEndpoints is instantiated at its call sites in root tests.
var (
	rankEndpoints       = federation.RankEndpoints
	samePairing         = federation.SamePairing
	endpointKindOf      = federation.EndpointKindOf
	parsePeerCode       = federation.ParsePeerCode
	peerWSURL           = federation.PeerWSURL
	peerCredName        = federation.PeerCredName
	linkTunnelHost      = federation.LinkTunnelHost
	linkTunnelAuthority = federation.LinkTunnelAuthority
	isLinkTunnelRequest = federation.IsLinkTunnelRequest
	joinTunnel          = federation.JoinTunnel
	relayCall           = federation.RelayCall
)

// federationPort adapts *Hub to federation.Host. The embedded *Hub promotes the
// methods whose signatures already match; private-type crossings are bridged.
type federationPort struct{ *Hub }

func (p federationPort) HubID() string                             { return p.Hub.hubID() }
func (p federationPort) HubName() string                           { return p.Hub.hubName() }
func (p federationPort) HubNameOf(id string) string                { return p.Hub.hubNameOf(id) }
func (p federationPort) ContextLang(ctx context.Context) i18n.Lang { return p.Hub.contextLang(ctx) }
func (p federationPort) EnterWS() bool                             { return p.Hub.enterWS() }
func (p federationPort) FleetRegroup()                             { p.Hub.fleetRegroup() }
func (p federationPort) ForgetToken(id string)                     { p.Hub.forgetToken(id) }
func (p federationPort) ForgetUnknownTokens(hs []string)           { p.Hub.forgetUnknownTokens(hs) }
func (p federationPort) LeftGroup()                                { p.Hub.leftGroup() }
func (p federationPort) CenterID() string                          { return p.Hub.centerID() }
func (p federationPort) HubLabel(id string) string                 { return p.Hub.hubLabel(id) }
func (p federationPort) Version() string                           { return p.Hub.version }
func (p federationPort) PublicCertificate() *tls.Certificate {
	p.Hub.public.mu.RLock()
	defer p.Hub.public.mu.RUnlock()
	return p.Hub.public.certificate
}
func (p federationPort) AllowPublicPlaintext() bool {
	return p.Hub.cfg != nil && p.Hub.cfg.Security.AllowPublicPlaintext
}
func (p federationPort) EndpointList() []federation.EndpointInfo {
	eps := p.Hub.endpointList()
	out := make([]federation.EndpointInfo, 0, len(eps))
	for _, e := range eps {
		out = append(out, federation.EndpointInfo{Scheme: e.Scheme, URL: e.URL})
	}
	return out
}
func (p federationPort) SourceIsPublic(r *http.Request) bool {
	return p.Hub.sourceOf(r) == sourcePublic
}
func (p federationPort) AuthSourceKey(r *http.Request) string { return authSourceKey(r) }

func (p federationPort) Store() federation.TokenStore {
	if s, ok := p.Hub.store.(federation.TokenStore); ok {
		return s
	}
	return nil
}
func (p federationPort) StoreDB() *db.DB {
	if pg, ok := p.Hub.store.(*db.DB); ok {
		return pg
	}
	return nil
}
func (p federationPort) PeerStore() federation.PeerStore     { return p.Hub.peerStore() }
func (p federationPort) CenterStore() federation.CenterStore { return p.Hub.centerStore() }

func (p federationPort) Group() federation.Group {
	g := p.Hub.group()
	return federation.Group{Center: g.Center, Term: g.Term}
}
func (p federationPort) InstallGroup(cur, next federation.Group, why string) {
	p.Hub.installGroup(meshGroup{Center: cur.Center, Term: cur.Term}, meshGroup{Center: next.Center, Term: next.Term}, why)
}
func (p federationPort) ProposeGroupLocked(cur, g federation.Group, promote bool) (federation.Group, error) {
	got, err := p.Hub.proposeGroupLocked(meshGroup{Center: cur.Center, Term: cur.Term}, meshGroup{Center: g.Center, Term: g.Term}, promote)
	return federation.Group{Center: got.Center, Term: got.Term}, err
}
func (p federationPort) DRSelfFenced() bool       { return p.Hub.drSelfFenced() }
func (p federationPort) DRCenterInstance() string { return p.Hub.drCenterInstance() }
func (p federationPort) RememberDRCenterInstance(id, inst string) {
	p.Hub.admin.dr.RememberInstance(id, inst)
}
func (p federationPort) CheckDRPeerHello(peerHubID string, hello federation.Hello) error {
	return p.Hub.checkDRPeerHello(peerHubID, hello)
}
func (p federationPort) ApplyDRPeerHello(l *federation.Link) error {
	return p.Hub.applyDRPeerHello(l)
}
func (p federationPort) PersistGroup(ctx context.Context, qr func(context.Context, string, ...any) pgx.Row, self string, g federation.Group, promote bool) (federation.Group, error) {
	got, err := persistGroup(ctx, qr, self, meshGroup{Center: g.Center, Term: g.Term}, promote)
	return federation.Group{Center: got.Center, Term: got.Term}, err
}

func (p federationPort) View() federation.View { return p.Hub.mesh.view.Load() }
func (p federationPort) MeshRecord(from *federation.Link, rec *federation.Record) {
	p.Hub.meshRecord(from, (*hubRecord)(rec))
}
func (p federationPort) RecordOf(id string) *federation.Record {
	return (*federation.Record)(p.Hub.recordOf(id))
}

func (p federationPort) PrincipalOf(ctx context.Context) federation.Principal {
	pr := principalOf(ctx)
	return federation.Principal{ID: pr.ID, Name: pr.Name, Role: pr.Role, Kind: pr.Kind, PairHash: pr.PairHash, Machine: pr.Machine}
}

func (p federationPort) NewPairCode(ctx context.Context, machine string) (any, error) {
	return p.Hub.newPairCode(ctx, machine)
}
func (p federationPort) MachineRemove(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return machineremove.Serve(ctx, removePort{p.Hub}, from, params)
}
func (p federationPort) MachineRevoke(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return machineremove.ServeRevoke(ctx, revokePort{p.Hub}, wireids.HubID(from), params)
}
func (p federationPort) MachineUnrevoke(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return machineremove.ServeUnrevoke(ctx, revokePort{p.Hub}, wireids.HubID(from), params)
}

func (p federationPort) DecodeJSONBody(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	return decodeJSONBody(w, r, v, limit)
}
func (p federationPort) WriteBodyErr(w http.ResponseWriter, err, bad error) {
	writeBodyErr(w, err, bad)
}

func (p federationPort) MarkTunnelGraceful() { p.Hub.tunnel.Graceful.Store(true) }
func (p federationPort) SetTunnelHandler(h http.Handler) {
	p.Hub.tunnel.Handler.Store(&h)
}
func (p federationPort) HasMeshMembers() bool { return p.Hub.meshHasMembersOriginal() }

// meshHandleLocked builds the pure pointer view over h.mesh's real fields.
// Every field is an address of the root meshState field, so root and
// federation share one source of truth. Caller must hold h.mesh.mu (or be in
// single-goroutine construction).
func (h *Hub) meshHandleLocked() *federation.Mesh {
	ms := &h.mesh
	return &federation.Mesh{
		Mu:             &ms.mu,
		GroupMu:        &ms.groupMu,
		Running:        &ms.running,
		Ctx:            &ms.ctx,
		Epoch:          &ms.epoch,
		CommittedPeers: &ms.committedPeers,
		PeerReadRetry:  &ms.peerReadRetry,
		LinkSerial:     &ms.linkSerial,
		Links:          &ms.links,
		Records:        &ms.records,
		SeenAt:         &ms.seenAt,
		Peers:          &ms.peers,
		Dialers:        &ms.dialers,
		SeenWake:       &ms.seenWake,
		SeenPending:    &ms.seenPending,
		Dirty:          &ms.dirty,
		PendingLocal:   (*federation.Group)(&ms.pendingLocal),
		DialErr:        &ms.dialErr,
		Ping:           &ms.ping,
		Proxied:        &ms.proxied,
	}
}

// peerComponent constructs the federation Peer exactly once. The Mesh view
// points at h.mesh fields directly, so there is no scalar copy, no refresh and
// no TryLock; construction only takes field addresses and needs no lock.
func (h *Hub) peerComponent() *federation.Peer {
	h.peerFedOnce.Do(func() {
		h.peerFed = federation.NewPeer(federationPort{h}, h.meshHandleLocked(), &h.tunnel, federation.DecodeMachineCfg[MachineConfig])
	})
	return h.peerFed
}

var _ federation.Host = federationPort{}

// Uppercase Host forwards for Hub methods that remain lowercase in root.
func (p federationPort) IsCenter() bool                        { return p.Hub.isCenter() }
func (p federationPort) IsMember() bool                        { return p.Hub.isMember() }
func (p federationPort) MeshTouch()                            { p.Hub.meshTouch() }
func (p federationPort) MeshRebuild()                          { p.Hub.meshRebuild() }
func (p federationPort) MeshPublish(f bool)                    { p.Hub.meshPublish(f) }
func (p federationPort) MeshPersist(f bool)                    { p.Hub.meshPersist(f) }
func (p federationPort) IsDeviceRevoked(id string) bool        { return p.Hub.isDeviceRevoked(id) }
func (p federationPort) RevokePeerAuth(l []db.ExportedToken)   { p.Hub.revokePeerAuth(l) }
func (p federationPort) Revoked(id string)                     { p.Hub.revoked(id) }
func (p federationPort) PlainEndpoints() []string              { return p.Hub.plainEndpoints() }
func (p federationPort) PlainPeersOn() bool                    { return p.Hub.plainPeersOn() }
func (p federationPort) PlainPeerRequest(r *http.Request) bool { return p.Hub.plainPeerRequest(r) }
func (p federationPort) PlainPeerDial(ctx context.Context, d *net.Dialer, n, a string) (net.Conn, error) {
	return p.Hub.plainPeerDial(ctx, d, n, a)
}
func (p federationPort) PeerDialable(eps []string) []string { return p.Hub.peerDialable(eps) }
func (p federationPort) SecurityError(w http.ResponseWriter, r *http.Request, st int, code string, f int) {
	p.Hub.securityError(w, r, st, code, f)
}
func (p federationPort) SealKey(s string) (string, error) { return p.Hub.sealKey(s) }
func (p federationPort) OpenKey(s string) (string, error) { return p.Hub.openKey(s) }
func (p federationPort) TLSPin() (int, string)            { return p.Hub.tlsPin() }
func (p federationPort) TLSPins() (int, string, string)   { return p.Hub.tlsPins() }
func (p federationPort) UserLang() i18n.Lang              { return p.Hub.userLang() }
func (p federationPort) Logf(format string, args ...any)  { p.Hub.logf(format, args...) }

func (p federationPort) MeshHandleArtifactsBus(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return p.Hub.meshHandleArtifactsBus(ctx, from, params)
}
func (p federationPort) MeshHandleArtifactsCardRaise(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return p.Hub.meshHandleArtifactsCardRaise(ctx, from, params)
}
func (p federationPort) MeshHandleArtifactsCardResolve(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return p.Hub.meshHandleArtifactsCardResolve(ctx, from, params)
}
func (p federationPort) MeshHandleArtifactsDraftSettled(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return p.Hub.meshHandleArtifactsDraftSettled(ctx, from, params)
}
func (p federationPort) MeshHandleArtifactsStateSettled(ctx context.Context, from string, params json.RawMessage) (any, error) {
	return p.Hub.meshHandleArtifactsStateSettled(ctx, from, params)
}

func (p federationPort) SetupPeerHTTP(l *federation.Link) { p.Hub.setupPeerHTTP(l) }

func (p federationPort) WSDone() { p.Hub.wsHandlers.Done() }

// PeerMesh satisfies federation.linkMeshHolder for root-constructed test links.
func (h *Hub) PeerMesh() *federation.Mesh { return h.peerComponent().Mesh }

const peerCodeLife = federation.PeerCodeLife

// raceEndpoints is the generic endpoint racer re-exposed for root white-box tests.
func raceEndpoints[T any](ctx context.Context, eps []string, try func(context.Context, string) (T, error), drop func(T)) (T, string, error) {
	return federation.RaceEndpoints(ctx, eps, try, drop)
}

const (
	maxLinkTunnelsPerMember = federation.MaxLinkTunnelsPerMember
	maxLinkTunnelsPerIP     = federation.MaxLinkTunnelsPerIP
	maxLinkTunnelsTotal     = federation.MaxLinkTunnelsTotal
)

// Scalar mesh-state write-throughs so the federation handle and root
// meshState stay identical for lifecycle/election transitions.
func (p federationPort) StopHandoverRetry() { p.Hub.mesh.stopHandoverRetry() }

func (p federationPort) WithPublicProxy(ctx context.Context) context.Context {
	return context.WithValue(ctx, publicProxyKey{}, true)
}

// Thin root facades for the converged peer core. Each delegates to the lazily
// constructed federation Peer; signatures stay identical so production and
// white-box call sites compile unchanged.

func (h *Hub) meshCall(ctx context.Context, to, method string, params any, out any) error {
	return h.peerComponent().MeshCall(ctx, to, method, params, out)
}
func (h *Hub) meshRelay(ctx context.Context, from *peerLink, req meshRelayReq) (any, error) {
	return h.peerComponent().MeshRelay(ctx, from, req)
}
func (h *Hub) meshLocalCall(ctx context.Context, from, method string, params []byte) (any, error) {
	return h.peerComponent().MeshLocalCall(ctx, from, method, params)
}
func (h *Hub) recordOf(id string) *hubRecord { return h.peerComponent().RecordOf(id) }
func (h *Hub) sendRevocations(to []string)   { h.peerComponent().SendRevocations(to) }
func (h *Hub) linkTunnelURL() string         { return h.peerComponent().LinkTunnelURL() }

func (h *Hub) startDialer(hubID string) { h.peerComponent().StartDialer(hubID) }
func (h *Hub) confirmPeer(ctx context.Context, hubID string) {
	h.peerComponent().ConfirmPeer(ctx, hubID)
}
func (h *Hub) startPairedDialer(p db.Peer) { h.peerComponent().StartPairedDialer(p) }
func (h *Hub) stopDialer(hubID string)     { h.peerComponent().StopDialer(hubID) }
func (h *Hub) storedPeer(ctx context.Context, id string) (db.Peer, bool, error) {
	return h.peerComponent().StoredPeer(ctx, id)
}

func (h *Hub) servePeer(w http.ResponseWriter, r *http.Request) {
	h.peerComponent().ServePeer(w, r)
}
func (h *Hub) servePeerPair(w http.ResponseWriter, r *http.Request) {
	h.peerComponent().ServePeerPair(w, r)
}
func (h *Hub) joinPeer(ctx context.Context, raw string) (*db.Peer, error) {
	return h.peerComponent().JoinPeer(ctx, raw)
}
func (h *Hub) newPeerCode(ctx context.Context) (*peerCode, error) {
	return h.peerComponent().NewPeerCode(ctx)
}
func (h *Hub) unpairPeer(ctx context.Context, hubID string, tell bool) (bool, error) {
	return h.peerComponent().UnpairPeer(ctx, hubID, tell)
}
func (h *Hub) peerUnpaired(hubID string) { h.peerComponent().PeerUnpaired(hubID) }
func (h *Hub) peerForCredential(id string) string {
	return h.peerComponent().PeerForCredential(id)
}
func (h *Hub) peerPairPrincipal(ctx context.Context, tok string) (principal, bool) {
	p, ok := h.peerComponent().PeerPairPrincipal(ctx, tok)
	if !ok {
		return principal{}, false
	}
	return principal{ID: p.ID, Name: p.Name, Role: p.Role, Kind: p.Kind, PairHash: p.PairHash, Machine: p.Machine}, true
}
func (h *Hub) pairedWith(hubID string) (db.Peer, bool) { return h.peerComponent().PairedWith(hubID) }

func (h *Hub) runPeerLink(parent context.Context, conn *websocket.Conn, hubID, dialer, address, tokenID string) error {
	return h.peerComponent().RunPeerLink(parent, conn, hubID, dialer, address, tokenID)
}
func (h *Hub) registerLink(l *peerLink) error    { return h.peerComponent().RegisterLink(l) }
func (h *Hub) unregisterLink(l *peerLink)        { h.peerComponent().UnregisterLink(l) }
func (h *Hub) peerLinkTo(hubID string) *peerLink { return h.peerComponent().PeerLinkTo(hubID) }
func (h *Hub) nextLink(hubID string) *peerLink   { return h.peerComponent().NextLink(hubID) }
func (h *Hub) activePeer(l *peerLink) bool       { return h.peerComponent().ActivePeer(l) }
func (h *Hub) activePeerLocked(l *peerLink) bool { return h.peerComponent().ActivePeerLocked(l) }
func (h *Hub) peerCredentialLocked(id, credential string) bool {
	return h.peerComponent().PeerCredentialLocked(id, credential)
}
func (h *Hub) unpairFromLink(l *peerLink) (func(), error) {
	return h.peerComponent().UnpairFromLink(l)
}
func (h *Hub) receivePeerRecord(l *peerLink, raw []byte) {
	h.peerComponent().ReceivePeerRecord(l, raw)
}

func (h *Hub) stopPeerLinks() { h.peerComponent().StopPeerLinks() }
func (h *Hub) closePeerLinksOf(tokenID string) int {
	return h.peerComponent().ClosePeerLinksOf(tokenID)
}
func (h *Hub) dropPeerGeneration(ctx context.Context, expected db.Peer) (bool, error) {
	return h.peerComponent().DropPeerGeneration(ctx, expected)
}
func (h *Hub) savePeer(ctx context.Context, p db.Peer, group meshGroup) error {
	return h.peerComponent().SavePeer(ctx, p, federation.Group{Center: group.Center, Term: group.Term})
}
func (h *Hub) peerSaved(p db.Peer)   { h.peerComponent().PeerSaved(p) }
func (h *Hub) publishPeer(p db.Peer) { h.peerComponent().PublishPeer(p) }

func (h *Hub) peerClient(fp string) *http.Client { return h.peerComponent().PeerClient(fp) }
func (h *Hub) dialPeer(ctx context.Context, fp, token string, eps []string) (*websocket.Conn, string, error) {
	return h.peerComponent().DialPeer(ctx, fp, token, eps)
}
func (h *Hub) peerEndpoints(hubID string) []string { return h.peerComponent().PeerEndpoints(hubID) }

func (h *Hub) startLinkTunnelServer(ctx context.Context) {
	h.peerComponent().StartLinkTunnelServer(ctx)
}
func (h *Hub) closeLinkTunnelListener() { h.peerComponent().CloseLinkTunnelListener() }
func (h *Hub) shutdownLinkTunnel(ctx context.Context) {
	h.peerComponent().ShutdownLinkTunnel(ctx)
}
func (h *Hub) linkTunnelHandler() http.Handler { return h.peerComponent().LinkTunnelHandler() }
func (h *Hub) matchPrimaryTunnelTarget(r *http.Request) (string, bool) {
	return h.peerComponent().MatchPrimaryTunnelTarget(r)
}
func (h *Hub) acquirePrimaryTunnelSlot(member string) (func(), bool) {
	return h.peerComponent().AcquirePrimaryTunnelSlot(member)
}
func (h *Hub) acquireEntryTunnelSlot(sourceKey string) (func(), int, bool) {
	return h.peerComponent().AcquireEntryTunnelSlot(sourceKey)
}
func (h *Hub) openLinkTunnel(ctx context.Context, center string, clientIP netip.Addr) (*nodePipe, int, error) {
	return h.peerComponent().OpenLinkTunnel(ctx, center, clientIP)
}
func (h *Hub) serveTunnelOpen(w http.ResponseWriter, r *http.Request, from string) {
	h.peerComponent().ServeTunnelOpen(w, r, from)
}
func (h *Hub) serveLinkTunnelConnect(w http.ResponseWriter, r *http.Request) {
	h.peerComponent().ServeLinkTunnelConnect(w, r)
}
func (h *Hub) linkTunnelDispatcher(next http.Handler) http.Handler {
	return h.peerComponent().LinkTunnelDispatcher(next)
}

// AcceptPeerStream satisfies federation.Host via the root implementation in
// peer_http.go.
func (p federationPort) AcceptPeerStream(l *federation.Link, id string) error {
	return p.Hub.acceptPeerStream(l, id)
}

func (h *Hub) hasMeshMembers() bool { return h.peerComponent().HasMeshMembers() }

// meshHasMembersOriginal is the pre-move join logic used by the Host adapter;
// it must not route back through the federation component.
func (h *Hub) meshHasMembersOriginal() bool {
	if !h.isCenter() {
		return false
	}
	self := h.hubID()
	h.mesh.mu.Lock()
	paired := len(h.mesh.peers) > 0
	h.mesh.mu.Unlock()
	if paired {
		return true
	}
	v := h.meshView()
	if v == nil {
		return false
	}
	for id, vh := range v.hubs {
		if id != self && vh != nil && vh.rec != nil && vh.rec.Center == self {
			return true
		}
	}
	return false
}

func (h *Hub) setTunnelBaseHandler(handler http.Handler) {
	h.tunnel.Handler.Store(&handler)
}

// revocationResendEvery keeps the mutable test override in the root while the
// federation ticker reads the same interval through the Host.
var revocationResendEvery = 5 * time.Minute

// forgetToken drops a credential's cached lookups in the root device-token
// cache. It is a root-owned operation; the federation Host adapter calls this
// directly so it must not route back through the federation component.
func (h *Hub) forgetToken(id string) {
	t := &h.devtok
	t.mu.Lock()
	for k, c := range t.cache {
		if c.p != nil && c.p.ID == id {
			delete(t.cache, k)
		}
	}
	t.mu.Unlock()
}

// HubID exports the id for federation link back-references in tests.
func (h *Hub) HubID() string { return h.hubID() }

func (h *Hub) peerRequest(ctx context.Context, l *peerLink, method string, params []byte) (any, error) {
	return h.peerComponent().PeerRequest(ctx, l, method, params)
}

// peerStore is where the mesh keeps its peers and pairing codes (internal/db/peers.go on Postgres; tests have their
// own). It is not part of Store so the many test stores need not implement it: a hub whose store lacks it cannot pair.
type peerStore interface {
	Peers(ctx context.Context) ([]db.Peer, error)
	SavePeer(ctx context.Context, p db.Peer) error
	UpdatePeerSeen(ctx context.Context, hubID, name string, endpoints []string) error
	DeletePeer(ctx context.Context, hubID string) (bool, error)
	CreatePeerCode(ctx context.Context, hash string, expiresAt time.Time) error
	PeerCodeValid(ctx context.Context, hash string) (bool, error)
	RedeemPeerCode(ctx context.Context, codeHash string, p db.Peer, cred db.DeviceToken, credHash string) (bool, error)
	PrunePeerCodes(ctx context.Context, before time.Time) error
}

func (h *Hub) peerStore() peerStore {
	ps, _ := h.store.(peerStore)
	return ps
}

// centerStore keeps the group's center (mesh_group.go), the credentials handed to the center and the connectors this
// hub dials (service.go): internal/db/center.go, migration 0191. Optional like peerStore.
type centerStore interface {
	MeshGroup(ctx context.Context, self string) (center string, term int64, ok bool, err error)
	SaveMeshGroup(ctx context.Context, self, center string, term int64) error
	AppTokens(ctx context.Context) ([]db.ExportedToken, error)
	ImportDeviceTokens(ctx context.Context, list []db.ExportedToken) (int, error)
	RevokedAppTokens(ctx context.Context) ([]db.ExportedToken, error)
	ApplyRevokedTokens(ctx context.Context, list []db.ExportedToken) ([]string, error)
	ConnectorCredential(ctx context.Context, machine string) (*db.ConnectorCredential, error)
	SaveConnectorCredential(ctx context.Context, c db.ConnectorCredential) error
	DeleteConnectorCredential(ctx context.Context, machine string) (bool, error)
}

// Asserted here because centerStore() finds out at run time: a method gone astray would turn the whole of it off.
var _ centerStore = (*db.DB)(nil)

func (h *Hub) centerStore() centerStore {
	cs, _ := h.store.(centerStore)
	return cs
}

// meshGroup is the federation Group wire type alias: the pending/committed
// election value is shared by pointer between the root and federation cores.
type meshGroup = federation.Group

// meshGroupNewer reports whether g is a newer election than old. A higher term
// wins; ties break by the smaller center ID.
func meshGroupNewer(g, old meshGroup) bool {
	return g.Center != "" && (g.Term > old.Term || g.Term == old.Term && (old.Center == "" || g.Center < old.Center))
}

var errCenterOffline = i18n.Err("hub-mesh_group.center_offline")
var errMeshElection = federation.ErrMeshElection

// loadGroup reads the group's center from the database (a hub that never had one is its own, term 0).
func (h *Hub) loadGroup(ctx context.Context) {
	ms := &h.mesh
	ms.groupMu.Lock()
	defer ms.groupMu.Unlock()
	self := h.hubID()
	g := meshGroup{Center: self}
	if cs := h.centerStore(); cs != nil {
		center, term, ok, err := cs.MeshGroup(ctx, self)
		if err != nil {
			ms.mu.Lock()
			ms.groupUnread = true
			ms.mu.Unlock()
			h.logf("mesh: load the group's center: %v", err)
			return
		}
		if ok && center != "" {
			g = meshGroup{Center: center, Term: term}
		}
	}
	ms.mu.Lock()
	recovered := ms.groupUnread
	ms.group, ms.groupUnread = g, false
	ms.mu.Unlock()
	if recovered {
		h.groupChanged("", g.Center)
	} else if g.Center != self {
		h.logf("mesh: a member of the group whose center is %s (term %d)", shortID(g.Center), g.Term)
	}
}

func (h *Hub) group() meshGroup {
	ms := &h.mesh
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.running && ms.groupUnread {
		return meshGroup{}
	}
	g := ms.group
	if !ms.running || g.Center == "" {
		g.Center = h.hubID()
	}
	return g
}

func (h *Hub) centerID() string { return h.group().Center }

func (h *Hub) isCenter() bool { return h.centerID() == h.hubID() }

func (h *Hub) isMember() bool { return !h.isCenter() }

// Adopt a newer remote election and remember a failed durable write for the next refresh.
func (h *Hub) adoptGroup(center string, term int64, why string) bool {
	return h.adoptPeerGroup(nil, meshGroup{Center: center, Term: term}, why)
}

func (h *Hub) adoptPeerGroup(from *peerLink, proposal meshGroup, why string) bool {
	return h.adoptPeerGroupInstance(from, proposal, "", why)
}

func (h *Hub) adoptPeerGroupInstance(from *peerLink, proposal meshGroup, proposalInstance, why string) bool {
	peerID := ""
	if from != nil {
		peerID = from.HubID
	}
	if fence := federation.EvaluateDRFence(h.hubID(), h.drInstance(), h.group(), h.drSelfFenced(), peerID, proposal.Center, proposal.Term, proposalInstance); fence.Action() == federation.DRFenceSelfFence {
		h.enterDRSelfFence(context.Background(), fence.LocalTerm(), fence.ObservedTerm(), fence.ObservedFrom(), fence.Reason())
		return false
	}
	if h.drSelfFenced() {
		return false
	}
	ms := &h.mesh
	ms.groupMu.Lock()
	defer ms.groupMu.Unlock()
	if from != nil && !h.activePeer(from) {
		return false
	}
	_, changed, err := h.changeGroupLocked(proposal.Center, proposal.Term, false, why)
	if err != nil {
		if meshGroupNewer(proposal, ms.pendingGroup) {
			ms.pendingGroup = proposal
			ms.pendingPeer, ms.pendingCredential = "", ""
			if from != nil {
				ms.pendingPeer, ms.pendingCredential = from.HubID, from.Credential
			}
		}
		h.logf("mesh: adopt group: %v", err)
	}
	return changed
}

// setGroup selects a term greater than every term this hub has seen.
func (h *Hub) setGroup(center string, atLeast int64, why string) (meshGroup, error) {
	ms := &h.mesh
	ms.groupMu.Lock()
	defer ms.groupMu.Unlock()
	g, _, err := h.changeGroupLocked(center, atLeast, true, why)
	return g, err
}

func (h *Hub) selectPairedGroupLocked(center string, term int64, why string) (meshGroup, error) {
	cur := h.group()
	g, _, err := h.changeGroupLocked(center, term, true, why)
	if err != nil {
		h.mesh.pendingLocal = meshGroup{Center: center, Term: term}
		if g.Center == center && g.Term > cur.Term {
			// The last peer is already gone. Serve locally while persistence retries.
			h.mesh.pendingLocal = g
			h.installGroup(cur, g, why)
		}
		h.logf("mesh: set group: %v", err)
	}
	return g, err
}

func (h *Hub) proposeGroupLocked(cur, g meshGroup, promote bool) (meshGroup, error) {
	if h.drSelfFenced() {
		return cur, federation.ErrDRSelfFenced
	}
	ms := &h.mesh
	if cur.Center == "" {
		return cur, errors.New("mesh: group has not been loaded")
	}
	if g.Center == "" || !promote && !meshGroupNewer(g, cur) {
		return cur, nil
	}
	if promote {
		ms.mu.Lock()
		g.Term = max(g.Term, cur.Term, ms.pendingGroup.Term)
		for _, r := range ms.records {
			g.Term = max(g.Term, r.Term)
		}
		ms.mu.Unlock()
		if g.Term == math.MaxInt64 {
			return cur, errors.New("mesh: group term exhausted")
		}
		g.Term++
	}
	return g, nil
}

func (h *Hub) changeGroupLocked(center string, term int64, promote bool, why string) (meshGroup, bool, error) {
	ms := &h.mesh
	cur := h.group()
	g, err := h.proposeGroupLocked(cur, meshGroup{Center: center, Term: term}, promote)
	if err != nil || g == cur {
		return cur, false, err
	}
	durable, err := h.persistElection(g, promote)
	if err != nil {
		return g, false, err
	}
	ms.pendingLocal = meshGroup{}
	h.installGroup(cur, durable, why)
	return durable, true, nil
}

func (h *Hub) persistElection(g meshGroup, promote bool) (meshGroup, error) {
	cs := h.centerStore()
	if cs == nil {
		return g, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if pg, ok := cs.(*db.DB); ok {
		return persistGroup(ctx, pg.QueryRow, h.hubID(), g, promote)
	}
	return g, cs.SaveMeshGroup(ctx, h.hubID(), g.Center, g.Term)
}

func (h *Hub) installGroup(cur, next meshGroup, why string) {
	ms := &h.mesh
	ms.mu.Lock()
	ms.group = next
	ms.mu.Unlock()
	if cur != next {
		h.logf("mesh: the center is now %s, term %d (%s)", h.hubLabel(next.Center), next.Term, why)
		h.groupChanged(cur.Center, next.Center)
	}
}

// Concurrent writers of one identity merge by term, then by bytewise center ID.
func persistGroup(ctx context.Context, queryRow func(context.Context, string, ...any) pgx.Row, self string, proposed meshGroup, promote bool) (meshGroup, error) {
	for {
		var winner meshGroup
		err := queryRow(ctx, `INSERT INTO mesh_group (hub_id, center, term) VALUES ($1, $2, $3)
			ON CONFLICT (hub_id) DO UPDATE SET
				center = CASE WHEN EXCLUDED.term > mesh_group.term THEN EXCLUDED.center
					WHEN EXCLUDED.term < mesh_group.term THEN mesh_group.center
					ELSE LEAST(EXCLUDED.center COLLATE "C", mesh_group.center COLLATE "C") END,
				term = GREATEST(EXCLUDED.term, mesh_group.term), updated_at = now()
			RETURNING center, term`, self, proposed.Center, proposed.Term).Scan(&winner.Center, &winner.Term)
		if err != nil || !promote || winner == proposed {
			return winner, err
		}
		if winner.Term == math.MaxInt64 {
			return winner, errors.New("mesh: group term exhausted")
		}
		proposed.Term = winner.Term + 1
	}
}

// Switch local responsibilities and redirect clients to the new center.
func (h *Hub) groupChanged(oldCenter, newCenter string) {
	defer h.assistantUpdated() // a member's assistant stands by
	self := h.hubID()
	switch {
	case oldCenter == self && newCenter != self:
		h.logf("mesh: this hub is a member now: its apps go to the center, its computers too")
		h.dropAppConnections("this hub joined a group: the center serves the apps now")
		h.fleetRegroup()
	case oldCenter != self && newCenter == self:
		h.logf("mesh: this hub is the center now")
		h.dropAppConnections("this hub is the center now")
		h.fleetRegroup()
	case oldCenter != newCenter:
		h.dropAppConnections("the group has another center") // passing on to the old one: reconnect to the new one
	}
	h.mesh.mu.Lock()
	h.mesh.handedTo = meshGroup{}
	h.mesh.stopHandoverRetry()
	h.mesh.peerAuth = nil
	h.mesh.mu.Unlock()
	h.meshPublish(true)
	h.meshRebuild()
	h.sendLinkEndpoints()
}

// Reconnect both local and proxied clients after a center change.
func (h *Hub) dropAppConnections(why string) {
	h.dropProxiedApps()
	h.mu.Lock()
	gone := slices.Collect(maps.Keys(h.clients))
	h.mu.Unlock()
	for _, c := range gone {
		if c.conn != nil {
			go c.conn.Close(websocket.StatusServiceRestart, why)
		}
	}
}

// Promoting a new center while the current center is unreachable requires confirmation.
func (h *Hub) setCenter(ctx context.Context, target string, confirm bool) (meshGroup, error) {
	if h.drSelfFenced() {
		return h.group(), federation.ErrDRSelfFenced
	}
	g := h.group()
	if target == "" {
		target = h.hubID()
	}
	if target == g.Center {
		return g, nil
	}
	v := h.meshView()
	if target != h.hubID() && !v.reachable(target) {
		return g, i18n.Err("hub-mesh_group.target_unreachable", i18n.Args{"id": shortID(target)})
	}
	if g.Center != h.hubID() && !v.reachable(g.Center) && !confirm {
		return g, errCenterOffline
	}
	next, err := h.setGroup(target, g.Term, "set as center in the admin page")
	if err != nil {
		return h.group(), fmt.Errorf("%w: %w", errMeshElection, err)
	}
	return next, nil
}

func (h *Hub) leftGroup() {
	if h.drSelfFenced() {
		return
	}
	ms := &h.mesh
	ms.groupMu.Lock()
	defer ms.groupMu.Unlock()
	ms.mu.Lock()
	alone := len(ms.peers) == 0
	ms.mu.Unlock()
	if !alone {
		return
	}
	cur, remote := h.group(), ms.pendingGroup
	term := max(remote.Term, ms.pendingLocal.Term)
	ms.pendingGroup = meshGroup{}
	if cur.Center != h.hubID() || meshGroupNewer(remote, cur) {
		_, _ = h.selectPairedGroupLocked(h.hubID(), term, "no other hub is paired")
	} else if ms.pendingLocal.Center != h.hubID() {
		ms.pendingLocal = meshGroup{}
	}
}

func (h *Hub) retryGroup() {
	ms := &h.mesh
	ms.groupMu.Lock()
	defer ms.groupMu.Unlock()
	if h.drSelfFenced() {
		return
	}
	if local := ms.pendingLocal; local.Center != "" {
		cur := h.group()
		if cur.Center == "" {
			return
		}
		if cur != local {
			_, _ = h.selectPairedGroupLocked(local.Center, local.Term, "retrying pairing election")
			return
		}
		durable, err := h.persistElection(cur, cur.Center == h.hubID())
		if err != nil {
			return
		}
		ms.pendingLocal = meshGroup{}
		h.installGroup(cur, durable, "retrying pairing election")
	}
	g := ms.pendingGroup
	if g.Center == "" {
		return
	}
	if ms.pendingPeer != "" {
		p, ok := h.pairedWith(ms.pendingPeer)
		if !ok || p.CredentialID != ms.pendingCredential {
			ms.pendingGroup = meshGroup{}
			return
		}
	}
	if _, _, err := h.changeGroupLocked(g.Center, g.Term, false, "retrying a remote election"); err == nil {
		ms.pendingGroup = meshGroup{}
	}
}

// meshSettle: how long a hub that starts with peers waits for a link before driving its computers.
const meshSettle = 10 * time.Second

var credsHandoverRetryEvery = 30 * time.Second

func (ms *meshState) stopHandoverRetry() {
	if ms.handoverRetry != nil {
		ms.handoverRetry.Stop()
		ms.handoverRetry = nil
	}
}

// Hand a member's device credentials to each reachable center once per term.
func (h *Hub) handOverCredentials() {
	if h.drQuarantined() {
		return
	}
	cs := h.centerStore()
	if cs == nil {
		return
	}
	ms := &h.mesh
	ms.mu.Lock()
	g, parent := ms.group, ms.ctx
	if !ms.running || parent == nil || parent.Err() != nil || g.Center == "" ||
		g.Center == h.hubID() || !ms.view.Load().reachable(g.Center) || ms.handedTo == g {
		ms.mu.Unlock()
		return
	}
	ms.handedTo = g
	ms.stopHandoverRetry()
	ms.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(parent, 20*time.Second)
		defer cancel()
		list, err := cs.AppTokens(ctx)
		if err == nil && len(list) > 0 {
			var res struct {
				Added int `json:"added"`
			}
			err = h.meshCall(ctx, g.Center, "creds.import", map[string]any{"tokens": list}, &res)
			if err == nil {
				h.logf("mesh: handed %d device credentials to the center (%d new there)", len(list), res.Added)
			}
		}
		if err != nil {
			h.logf("mesh: hand the device credentials to the center: %v", err)
			ms.mu.Lock()
			if ms.handedTo == g {
				ms.handedTo = meshGroup{}
				if ms.running && parent.Err() == nil {
					ms.handoverRetry = time.AfterFunc(credsHandoverRetryEvery, h.handOverCredentials)
				}
			}
			ms.mu.Unlock()
		}
	}()
}

// Advertise both discovery names with the same identity. Pairing still requires a code.
const meshService = "_persona-hub._tcp"

func (h *Hub) runDiscovery(ctx context.Context) {
	// The TLS port and pin are known once startPublic ran; a hub without TLS cannot be paired, so it only listens.
	port, fp := h.tlsPin()
	var txt map[string]string
	if port > 0 && fp != "" && !loopbackOnly(h.cfg.Public.TLSListen) {
		txt = map[string]string{"hub_id": h.hubID(), "name": clip(h.hubName(), 60), "tls": strconv.Itoa(port), "fp": fp, "v": clip(h.version, 60)}
	}
	discovery := &compatibleDiscovery{publish: h.discovered}
	browse := func(service, label string) {
		var announcement *mdns.Service
		if txt != nil {
			id := txt["hub_id"]
			announcement = &mdns.Service{Instance: id, Type: service, Host: "persona-" + shortID(id), Port: port, TXT: txt}
		}
		cache := meshBrowseCache{publish: func(e mdns.Entry) {
			discovery.found(service + "/" + strings.ToLower(e.Instance))(e)
		}}
		defer cache.close()
		err := mdns.Run(ctx, mdns.Options{Advertise: announcement, Browse: service, Found: cache.found,
			Logf: func(format string, args ...any) { h.logf("mdns: "+format, args...) }})
		if err != nil && ctx.Err() == nil {
			h.logf("mesh: %s discovery off: %v", label, err)
		}
	}
	go browse(compat.DiscoveryService, "compatibility")
	browse(meshService, "LAN")
}

// The browser owns DNS TTLs. The admin list has a shorter ten-minute lease
// and needs the previous identity when an instance clears or changes its TXT.
type meshBrowseCache struct {
	mu        sync.Mutex
	instances map[string]*meshAdvertisement
	publish   func(mdns.Entry)
}

type meshAdvertisement struct {
	id    string
	timer *time.Timer
}

func (c *meshBrowseCache) found(e mdns.Entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(e.Instance)
	id := e.TXT["hub_id"]
	life := time.Until(e.Seen.Add(10 * time.Minute))
	if old := c.instances[key]; old != nil {
		old.timer.Stop()
		if id != old.id || e.TTL == 0 || life <= 0 {
			c.withdraw(key, old.id)
		}
	}
	if id == "" || e.TTL == 0 || life <= 0 {
		return
	}
	ad := &meshAdvertisement{id: id}
	ad.timer = time.AfterFunc(life, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.instances[key] == ad {
			c.withdraw(key, id)
		}
	})
	meshPut(&c.instances, key, ad)
	c.publish(e)
}

func (c *meshBrowseCache) withdraw(key, id string) {
	delete(c.instances, key)
	c.publish(mdns.Entry{Instance: key, TXT: map[string]string{"hub_id": id}})
}

func (c *meshBrowseCache) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, ad := range c.instances {
		ad.timer.Stop()
		c.withdraw(key, ad.id)
	}
}

// A loopback-only listener cannot accept the connections its LAN advertisement would invite.
func loopbackOnly(listen string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(listen))
	ip, _ := netip.ParseAddr(host)
	return err == nil && (strings.EqualFold(host, "localhost") || ip.Unmap().IsLoopback())
}

// discovered keeps (or, on a goodbye, drops) a hub heard on the LAN.
func (h *Hub) discovered(e mdns.Entry) {
	id := e.TXT["hub_id"]
	if id == "" || id == h.hubID() {
		return
	}
	ms := &h.mesh
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if e.TTL == 0 {
		delete(ms.discovered, id)
		return
	}
	if _, known := ms.discovered[id]; !known && len(ms.discovered) >= 64 {
		return // a LAN full of them: the ones already listed are enough
	}
	port := e.Port
	if p, err := strconv.Atoi(e.TXT["tls"]); err == nil && p > 0 && p <= 65535 {
		port = p
	}
	if port < 1 || port > 65535 {
		delete(ms.discovered, id)
		return
	}
	d := discoveredHub{HubID: id, Name: e.TXT["name"], TLSPort: port, FP: e.TXT["fp"], Version: e.TXT["v"], Seen: e.Seen}
	for _, a := range e.Addrs {
		if a.Is6() && a.Zone() != "" {
			continue // a link-local address only works with its interface: no use to the admin page
		}
		d.Addresses = append(d.Addresses, "https://"+net.JoinHostPort(a.Unmap().String(), strconv.Itoa(port)))
	}
	sort.Slice(d.Addresses, func(i, j int) bool { return endpointKindOf(d.Addresses[i]) < endpointKindOf(d.Addresses[j]) })
	meshPut(&ms.discovered, id, d)
}

// discoveredHubs is what the admin page lists as found on the LAN: not this hub, not the paired ones, heard lately.
func (h *Hub) discoveredHubs() []discoveredHub {
	ms := &h.mesh
	ms.mu.Lock()
	defer ms.mu.Unlock()
	out := []discoveredHub{}
	for id, d := range ms.discovered {
		// The browser refreshes unchanged records silently and emits a goodbye on expiry.
		if _, paired := ms.peers[id]; paired {
			continue
		}
		d.Addresses = nonNilSlice(d.Addresses)
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || out[i].Name == out[j].Name && out[i].HubID < out[j].HubID
	})
	return out
}

// peerRoutes are the mesh's routes on the API: the link and pairing between hubs.
func (h *Hub) peerRoutes(api *http.ServeMux) {
	api.HandleFunc("GET "+peerPath, h.servePeer)
	api.HandleFunc("POST "+peerPairPath, h.servePeerPair)
}

// The topology record graph lives in the federation package so the shared mesh
// handle and the root view are the same type. Root keeps the historical names
// as aliases; JSON tags and field order are unchanged.
type (
	hubRecord   = federation.Record
	recNeighbor = federation.Neighbor
	recMachine  = federation.RecMachine
)

func recordLists(r *hubRecord, hubID string) (recNeighbor, bool) {
	for _, n := range r.Neighbors {
		if n.HubID == hubID {
			return n, true
		}
	}
	return recNeighbor{}, false
}

type meshView struct {
	self string
	hubs map[string]*viewHub
}

type viewHub struct {
	rec       *hubRecord
	reachable bool
	visit     int    // index in the route search queue
	hops      int    // mesh links from here (0: this hub)
	rtt       int    // ms over those links; -1 when a link's is unknown
	next      string // the direct peer the way there starts with ("" for this hub)
}

func (v *meshView) online(id string) *viewHub {
	if v != nil {
		if hub := v.hubs[id]; hub != nil && hub.reachable {
			return hub
		}
	}
	return nil
}

func (v *meshView) reachable(id string) bool { return v.online(id) != nil }

func (v *meshView) next(id string) string {
	if hub := v.online(id); hub != nil && id != v.self {
		return hub.next
	}
	return ""
}

func (v *meshView) rttTo(id string) int {
	if hub := v.online(id); hub != nil {
		return hub.rtt
	}
	return -1
}

// computeView works out from the records (self's own among them) how every hub can be reached.
func computeView(own *hubRecord, recs map[string]*hubRecord) *meshView {
	count := len(recs)
	if recs[own.HubID] == nil {
		count++
	}
	v := &meshView{self: own.HubID, hubs: make(map[string]*viewHub, count)}
	hubs := make([]viewHub, 1, count)
	hubs[0] = viewHub{rec: own, reachable: true}
	root := &hubs[0]
	v.hubs[v.self] = root
	for id, r := range recs {
		if id != v.self && r != nil {
			hubs = append(hubs, viewHub{rec: r, hops: -1, rtt: -1})
			v.hubs[id] = &hubs[len(hubs)-1]
		}
	}
	v.routes(root)
	return v
}

type meshPath struct {
	rtt  int
	next string
}

func (p meshPath) better(rtt int, next string) bool {
	return p.rtt < rtt || p.rtt == rtt && p.next < next
}

// Search in hop order, retaining the cheapest prefix for unknown tails and the best measured prefix for known tails.
func (v *meshView) routes(root *viewHub) {
	type visit struct {
		hub      *viewHub
		cheapest meshPath
	}
	var small [8]visit
	queue := small[:1]
	if len(v.hubs) > len(small) {
		queue = make([]visit, 1, len(v.hubs))
	}
	queue[0].hub = root
	// On high-degree hubs, scanning the reverse edge for each neighbor is quadratic.
	var indexed map[*viewHub]map[string]int
	lookup := func(hub *viewHub, id string) (int, bool) {
		if len(hub.rec.Neighbors) <= 8 {
			n, found := recordLists(hub.rec, id)
			return n.RTTMS, found
		}
		if indexed == nil {
			indexed = make(map[*viewHub]map[string]int)
		}
		edges := indexed[hub]
		if edges == nil {
			edges = make(map[string]int, len(hub.rec.Neighbors))
			for _, n := range slices.Backward(hub.rec.Neighbors) {
				edges[n.HubID] = n.RTTMS // the first advertisement wins
			}
			indexed[hub] = edges
		}
		rtt, found := edges[id]
		return rtt, found
	}
	for head := 0; head < len(queue); head++ {
		cur, prefix := queue[head].hub, queue[head].cheapest
		for _, edge := range cur.rec.Neighbors {
			to := v.hubs[edge.HubID]
			if to == nil || to.reachable && to.hops <= cur.hops {
				continue
			}
			reverse, ok := lookup(to, cur.rec.HubID)
			if !ok {
				continue
			}
			forward, _ := lookup(cur, edge.HubID)
			lo, hi := min(forward, reverse), max(forward, reverse)
			weight := max(hi, 0) // one measurement suffices
			if lo > 0 {
				weight = lo + (hi-lo)/2
			}
			extend := func(rtt int, next string) meshPath {
				if cur == root {
					next = edge.HubID
				}
				return meshPath{min(rtt, math.MaxInt-weight) + weight, next}
			}
			path := extend(prefix.rtt, prefix.next)
			if !to.reachable {
				to.reachable, to.hops, to.visit = true, cur.hops+1, len(queue)
				queue = append(queue, visit{to, path})
			} else if old := queue[to.visit].cheapest; path.better(old.rtt, old.next) {
				queue[to.visit].cheapest = path
			}
			if cur.rtt >= 0 && weight > 0 {
				known := extend(cur.rtt, cur.next)
				if to.rtt < 0 || known.better(to.rtt, to.next) {
					to.rtt, to.next = known.rtt, known.next
				}
			}
		}
		if cur.rtt < 0 {
			cur.next = prefix.next
		}
	}
}

func (v *meshView) onlineIDs(yield func(string) bool) {
	if v != nil {
		for id, hub := range v.hubs {
			if hub.reachable && !yield(id) {
				return
			}
		}
	}
}

func (v *meshView) reachableIDs() []string { return slices.Sorted(v.onlineIDs) }

func shortID(hubID string) string {
	return hubID[:min(len(hubID), 6)]
}

// peer_node.go also formats the wire hop budget with this helper.
func itoa(n int) string { return strconv.Itoa(n) }

// Exported View boundary methods for the federation Host adapter.
func (v *meshView) Reachable(id string) bool { return v.reachable(id) }
func (v *meshView) Next(id string) string    { return v.next(id) }
