package hub

import (
	"cmp"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/hub/federation"
	"github.com/nwverse/persona/server/internal/hub/httpauth"
	"github.com/nwverse/persona/server/internal/hub/peercount"
	"github.com/nwverse/persona/server/internal/hub/publicshare"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/link"
)

// Authenticated peer streams carry node upgrades and member HTTP requests toward their destination.
const (
	hdrPeerTTL    = "X-Persona-Peer-Ttl"
	hdrPeerSource = "X-Persona-Peer-Source" // a forwarded app request: "<lan|public> <client address> <tls|plain>"
	hdrPeerNode   = "X-Persona-Peer-Node"   // a node stream: "<hub_id>/<machine id>", asked by hdrPeerFrom
	hdrPeerTunnel = "X-Persona-Peer-Tunnel" // a raw-TLS Persona Link tunnel: "<primary hub_id>", asked by hdrPeerFrom
	hdrPeerClient = "X-Persona-Peer-Client" // the observed client IP for a tunneled Persona Link connection
	hdrPeerFrom   = "X-Persona-Peer-From"
)

type meshTTLKey struct{}
type incomingPeerKey struct{}

// Only acceptPeerStream can put a connection on the peer listener.
type incomingPeerConn struct {
	net.Conn
	link *peerLink
}

// forwardedKey marks a request a member passed on: the source it judged (ingress.go reads it).
type forwardedKey struct{}

type forwardedSource struct {
	src source
	ip  netip.Addr
	tls bool
}

func forwardedOf(r *http.Request) (forwardedSource, bool) {
	f, ok := r.Context().Value(forwardedKey{}).(forwardedSource)
	return f, ok
}

// peerServer serves the streams other hubs open: each is one HTTP connection to this hub.
type peerServer struct{ ln *chanListener }

type chanListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "peer" }

func (h *Hub) startPeerServer(ctx context.Context) {
	ms := &h.mesh
	ms.mu.Lock()
	if ms.server != nil {
		ms.mu.Unlock()
		return
	}
	ps := &peerServer{ln: &chanListener{ch: make(chan net.Conn), done: make(chan struct{})}}
	srv := &http.Server{Handler: http.HandlerFunc(h.servePeerHTTP), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute,
		BaseContext: func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, incomingPeerKey{}, c.(incomingPeerConn).link)
		}}
	ms.server = ps
	ms.mu.Unlock()
	context.AfterFunc(ctx, func() { _ = srv.Close() })
	go srv.Serve(ps.ln)
}

// acceptPeerStream takes a stream the other hub opened: one connection to this hub's peer server.
func (h *Hub) acceptPeerStream(l *peerLink, id string) error {
	ms := &h.mesh
	ms.mu.Lock()
	ps := ms.server
	ms.mu.Unlock()
	if ps == nil {
		return errors.New("not serving other hubs")
	}
	if err := l.Mux.Open(id); err != nil {
		return err
	}
	mine, theirs := net.Pipe()
	l.Mux.Start(id, theirs)
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case ps.ln.ch <- incomingPeerConn{mine, l}:
		return nil
	case <-ps.ln.done:
	case <-l.Ctx.Done():
	case <-timer.C:
	}
	_ = mine.Close()
	return errors.New("not serving other hubs")
}

type peerCopyPool struct{ pool sync.Pool }

var peerCopyBuffers = peerCopyPool{pool: sync.Pool{New: func() any { return new([32 << 10]byte) }}}

func (p *peerCopyPool) Get() []byte  { return p.pool.Get().(*[32 << 10]byte)[:] }
func (p *peerCopyPool) Put(b []byte) { p.pool.Put((*[32 << 10]byte)(b)) }

// Proxy HTTP/1.1 over streams opened on this link.
func (h *Hub) setupPeerHTTP(l *peerLink) {
	l.Transport = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return l.DialStream(ctx)
		},
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	l.Proxy = &httputil.ReverseProxy{
		BufferPool: &peerCopyBuffers,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "http", "peer", "peer"
			compat.SetHeader(pr.Out.Header, hdrPeerTTL, strconv.Itoa(meshTTLOf(pr.In.Context())-1))
			pr.Out.Header.Del("X-Forwarded-For")
		},
		Transport:      l.Transport,
		FlushInterval:  -1,
		ModifyResponse: finishUpgrade,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			if strings.HasPrefix(r.URL.Path, publicshare.AgentSharePrefix) {
				publicshare.ShareHeaders(w)
				publicshare.ShareNotFound(w)
				return
			}
			if isPublicArtifactStateRoute(r.URL.Path) {
				h.artifactStateUnavailable(w, r) // the page retries; a 404 would say the page is gone
				return
			}
			if isPublicArtifactRoute(r.URL.Path) {
				artifactNotFound(w, r)
				return
			}
			if isArtifactAPIRoute(r.URL.Path) {
				h.artifactErr(w, r, http.StatusServiceUnavailable, "unavailable", "artifacts.unavailable")
				return
			}
			writeCode(w, http.StatusBadGateway, "hub_unreachable", i18n.T(h.requestLang(r), "hub-peer_http.forward_failed", i18n.Args{"err": err.Error()}), nil)
		},
	}
}

func (h *Hub) meshLoopError(w http.ResponseWriter, r *http.Request) {
	writeCode(w, http.StatusLoopDetected, "mesh_loop", i18n.T(h.requestLang(r), "hub-peer_http.loop"), nil)
}

func meshTTLOf(ctx context.Context) int {
	if n, ok := ctx.Value(meshTTLKey{}).(int); ok {
		return n
	}
	return meshTTL
}

// Only the authenticated peer listener accepts these forwarding headers.
func (h *Hub) servePeerHTTP(w http.ResponseWriter, r *http.Request) {
	for _, header := range [...]string{hdrPeerTTL, hdrPeerSource, hdrPeerNode, hdrPeerTunnel, hdrPeerClient, hdrPeerFrom, hdrPeerLocal, hdrPeerAuth} {
		if compat.HeaderConflict(r.Header, header) {
			writeErr(w, http.StatusBadRequest, errors.New("conflicting peer headers"))
			return
		}
	}
	incoming, _ := r.Context().Value(incomingPeerKey{}).(*peerLink)
	if incoming != nil && !h.activePeer(incoming) {
		writeErr(w, http.StatusForbidden, errLinkUnpaired)
		return
	}
	ttl, err := strconv.Atoi(compat.Header(r.Header, hdrPeerTTL))
	if err != nil || ttl <= 0 || ttl > meshTTL {
		h.meshLoopError(w, r)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), meshTTLKey{}, ttl))
	if target := compat.Header(r.Header, hdrPeerNode); target != "" {
		// Reject a node stream that has returned to its opener, including requests from legacy members.
		if compat.Header(r.Header, hdrPeerFrom) == h.hubID() {
			h.meshLoopError(w, r)
			return
		}
		hub, mid, _ := strings.Cut(target, "/")
		if hub != h.hubID() {
			if !h.meshForwardTo(w, r, hub) {
				writeCode(w, http.StatusServiceUnavailable, "hub_unreachable", i18n.T(h.requestLang(r), "hub-peer_http.unreachable"), nil)
			}
			return
		}
		h.serveNodeOpen(w, r, compat.Header(r.Header, hdrPeerFrom), mid)
		return
	}
	if target := compat.Header(r.Header, hdrPeerTunnel); target != "" {
		if compat.Header(r.Header, hdrPeerFrom) == h.hubID() {
			h.meshLoopError(w, r)
			return
		}
		if target != h.hubID() {
			if !h.meshForwardTo(w, r, target) {
				writeCode(w, http.StatusServiceUnavailable, "hub_unreachable", i18n.T(h.requestLang(r), "hub-peer_http.unreachable"), nil)
			}
			return
		}
		h.serveTunnelOpen(w, r, compat.Header(r.Header, hdrPeerFrom))
		return
	}
	fs, ok := parseForwardedSource(compat.Header(r.Header, hdrPeerSource))
	if !ok || !strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusBadRequest, errors.New("not a request another hub may pass on"))
		return
	}
	if !h.isCenter() {
		compat.DelHeader(r.Header, hdrPeerLocal)
		compat.DelHeader(r.Header, hdrPeerAuth)
		h.forwardToCenter(w, r) // on the way to the center
		return
	}
	api, _ := h.mesh.centerAPI.Load().(http.Handler)
	if api == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("not serving yet"))
		return
	}
	localHub := compat.Header(r.Header, hdrPeerLocal)
	compat.DelHeader(r.Header, hdrPeerSource)
	compat.DelHeader(r.Header, hdrPeerTTL)
	compat.DelHeader(r.Header, hdrPeerLocal)
	compat.DelHeader(r.Header, hdrPeerAuth)
	r.RemoteAddr = net.JoinHostPort(fs.ip.String(), "0")
	if fs.tls {
		r.TLS = &tls.ConnectionState{HandshakeComplete: true} // it reached the member over TLS
	}
	r = r.WithContext(context.WithValue(r.Context(), forwardedKey{}, fs))
	if localHub != "" && fs.src == sourceLAN && incoming != nil && localHub == incoming.HubID && r.Header.Get("Authorization") == "" {
		if rec := h.recordOf(localHub); rec != nil && rec.Center == h.hubID() {
			r = r.WithContext(context.WithValue(r.Context(), forwardedLocalKey{}, true))
		}
	}
	verdict := &peerAuthVerdict{}
	r = r.WithContext(context.WithValue(r.Context(), peerAuthVerdictKey{}, verdict))
	h.privateNetworkOnly(api).ServeHTTP(&peerAuthWriter{ResponseWriter: w, verdict: verdict}, r)
}

func parseForwardedSource(v string) (forwardedSource, bool) {
	f := strings.Fields(v)
	if len(f) != 3 || f[2] != "tls" && f[2] != "plain" {
		return forwardedSource{}, false
	}
	if f[0] != "lan" && f[0] != "public" {
		return forwardedSource{}, false
	}
	ip, err := netip.ParseAddr(f[1])
	if err != nil {
		return forwardedSource{}, false
	}
	src := sourceLAN
	if f[0] == "public" {
		src = sourcePublic
	}
	return forwardedSource{src: src, ip: ip, tls: f[2] == "tls"}, true
}

// meshForwardTo passes the request on toward hub `to`; false (nothing written) when there is no way there.
func (h *Hub) meshForwardTo(w http.ResponseWriter, r *http.Request, to string) bool {
	l := h.nextLink(to)
	if l == nil || l.Proxy == nil {
		return false
	}
	from, _ := r.Context().Value(incomingPeerKey{}).(*peerLink)
	if meshTTLOf(r.Context()) <= 1 || from != nil && from.HubID == l.HubID {
		h.meshLoopError(w, r)
		return true
	}
	// Go's HTTP/1 server would close the body as the answer starts, while the proxy may still read it:
	// docs/lessons/server.md, "A reverse proxy behind an HTTP/1 server enables full duplex".
	_ = http.NewResponseController(w).EnableFullDuplex()
	l.Proxy.ServeHTTP(w, r)
	return true
}

// Members serve health, administration, mesh links, and their own machine pairing endpoints.
func (h *Hub) servedByMember(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/v1/health", "/api/v1/ready", "/api/v1/health/deep", link.Path, link.StreamPath, peerPath, peerPairPath, "/api/v1/auth/pair-codes":
		return true
	case "/api/v1/auth/tokens":
		// A persona-link trading this hub's code for its credential (a code made for one of its link machines).
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if strings.HasPrefix(tok, "jp_") && h.store != nil {
			pt, err := h.store.PairTokenByHash(r.Context(), hashToken(tok))
			return err == nil && pt != nil && pt.MachineID != ""
		}
		return false
	}
	return strings.HasPrefix(r.URL.Path, "/api/v1/admin/")
}

// Pass the observed source to the primary and charge public authentication failures at ingress.
func (h *Hub) memberForward(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.isMember() || h.servedByMember(r) {
			next.ServeHTTP(w, r)
			return
		}
		if h.isWebBundleOwnerRoute(r) {
			refuseWebBundleOwner(w)
			return
		}
		if isShareClaimRoute(r) {
			h.sharing().ShareTransportError(w, r, http.StatusConflict, "member_hub")
			return
		}
		public := h.sourceOf(r) == sourcePublic
		kind := "lan"
		if public {
			kind = "public"
		}
		ip := remoteIP(r)
		if !ip.IsValid() {
			ip = netip.IPv4Unspecified()
		}
		tlsWord := "plain"
		if r.TLS != nil {
			tlsWord = "tls"
		}
		ctx, cancel := context.WithCancel(r.Context())
		ms := &h.mesh
		ms.mu.Lock()
		meshPut(&ms.proxied, &cancel, struct{}{})
		ms.mu.Unlock()
		defer func() {
			ms.mu.Lock()
			delete(ms.proxied, &cancel)
			ms.mu.Unlock()
			cancel()
		}()
		forward := r.WithContext(ctx)
		// Replace whole header entries before any proxy sees them. The proxy clones their values before writing.
		forward.Header = maps.Clone(r.Header)
		keepCredentials(forward.Header)
		compat.DelHeader(forward.Header, hdrPeerNode)
		compat.DelHeader(forward.Header, hdrPeerTunnel)
		compat.DelHeader(forward.Header, hdrPeerClient)
		compat.DelHeader(forward.Header, hdrPeerFrom)
		compat.DelHeader(forward.Header, hdrPeerLocal)
		compat.DelHeader(forward.Header, hdrPeerAuth)
		compat.SetHeader(forward.Header, hdrPeerSource, kind+" "+ip.Unmap().String()+" "+tlsWord)
		var to toClient
		if h.fromThisMachine(r) {
			// The primary can verify this member's mesh identity. The member keeps its own master token local.
			compat.SetHeader(forward.Header, hdrPeerLocal, h.hubID())
			forward.Header.Del("Authorization")
		} else {
			forward, to.protocol = httpauth.WSAuthForCenter(forward)
		}
		// What the center will read, after the member's own changes: only that decides how a blocked source is met.
		cred := httpauth.PresentedCredential(forward)
		ext := strings.HasPrefix(cred, extTokenPrefix)
		if public && h.refuseBlockedSource(w, r, cred, ext) {
			return
		}
		tok, _, _ := httpauth.Credential(r)
		accepted := func(p principal) {
			h.cachePeerAuth(tok, p)
			h.devtok.vouched.add(cred, time.Now(), p.ExpiresAt)
		}
		cw := &codeWriter{ResponseWriter: w, onPeerAuth: accepted}
		to.verdict = func(raw string) {
			if p, ok := decodePeerAuth(raw); ok {
				accepted(p)
			}
		}
		forward = forward.WithContext(context.WithValue(forward.Context(), toClientKey{}, to))
		// A published page's routes answer 401 to visitors with an ended sign-in: that is no device-token guess.
		if public && !isPublicArtifactRoute(r.URL.Path) {
			cw.onRefused = func() bool {
				h.devtok.vouched.drop(cred)
				return h.chargeRefusal(w, r, ext)
			}
		}
		if extID, leaf, ok := isVoiceExtensionPath(r.URL.Path); ok {
			h.serveMemberVoiceRoute(cw, r, forward, next, extID, leaf)
		} else if key, ok := isExtensionListRequest(r); ok {
			h.serveMemberExtensionList(cw, r, forward, key)
		} else {
			h.forwardToCenter(cw, forward)
		}
	})
}

// keepCredentials takes the headers that carry a credential out of the hop-by-hop list a client may give in
// Connection. httputil.ReverseProxy drops the headers Connection names, so the center would see a request without the
// credential the member read in it: a blocked source's guess would pass the member, the owner's token would not reach
// the center (#28863).
func keepCredentials(hd http.Header) {
	var kept []string
	dropped := false
	for _, v := range hd.Values("Connection") {
		for item := range strings.SplitSeq(v, ",") {
			name := strings.TrimSpace(item)
			switch {
			case name == "":
			case strings.EqualFold(name, "Authorization"), strings.EqualFold(name, "Sec-WebSocket-Protocol"),
				strings.EqualFold(name, extwire.HeaderManagerProof):
				dropped = true
			default:
				kept = append(kept, name)
			}
		}
	}
	switch {
	case !dropped:
	case len(kept) == 0:
		hd.Del("Connection")
	default:
		hd.Set("Connection", strings.Join(kept, ", "))
	}
}

// blockedCheckLimits: how many credentials it has not seen accepted a blocked source may still have the center check
// (refuseBlockedSource), 6 a minute and then none for a minute.
func blockedCheckLimits(s SecurityConfig) SecurityConfig {
	s.AuthFailures, s.AuthWindowSeconds, s.AuthBlockSeconds = 6, 60, 60
	return s
}

// sourceRetry is how long a public source is blocked for; an extension's token is also blocked by the extensions'
// own failures, which block nothing else (http.go authRateLimited).
func (h *Hub) sourceRetry(key string, now time.Time, ext bool) time.Duration {
	retry := h.devtok.failures.retry(key, now, h.cfg.Security)
	if ext {
		retry = max(retry, h.devtok.extFailures.retry(key, now, h.cfg.Security))
	}
	return retry
}

// refuseBlockedSource answers 429 to a blocked public source (true: answered). Nothing without a credential is worth
// the center's time. A credential the center accepted through this member lately (vouched) goes on as often as it
// comes: a valid token next to whatever tripped the block is served, as the center serves its own (http.go
// authFailure). Any other credential the center checks a few times a minute at most (blockedCheckLimits), so a
// blocked address cannot have the center look credentials up without end.
func (h *Hub) refuseBlockedSource(w http.ResponseWriter, r *http.Request, cred string, ext bool) bool {
	key, now := authSourceKey(r), time.Now()
	retry := h.sourceRetry(key, now, ext)
	switch {
	case retry <= 0:
		return false
	case cred == "":
	case h.devtok.vouched.has(cred, now):
		return false
	default:
		limits := blockedCheckLimits(h.cfg.Security)
		if h.devtok.blockedChecks.retry(key, now, limits) <= 0 {
			h.devtok.blockedChecks.fail(key, now, limits)
			return false
		}
	}
	retryAfter(w, retry)
	h.securityError(w, r, http.StatusTooManyRequests, "rate_limited", 0)
	return true
}

// chargeRefusal: the center refused the credential a public request presented (peerAuthRefused). A source blocked
// already is answered 429 in the center's stead, as the center answers its own (authFailure), and true says the
// center's answer is dropped; otherwise the failure counts against the source, an extension's in the extensions'
// bucket.
func (h *Hub) chargeRefusal(w http.ResponseWriter, r *http.Request, ext bool) bool {
	key, now := authSourceKey(r), time.Now()
	if retry := h.sourceRetry(key, now, ext); retry > 0 {
		for _, name := range [...]string{"Content-Length", "Content-Encoding", "Content-Type", "Content-Range", "Etag", "Last-Modified", "Trailer"} {
			w.Header().Del(name) // the center's body is not the one written
		}
		retryAfter(w, retry)
		h.securityError(w, r, http.StatusTooManyRequests, "rate_limited", 0)
		return true
	}
	failed := &h.devtok.failures
	if ext {
		failed = &h.devtok.extFailures
	}
	failed.fail(key, now, h.cfg.Security)
	return false
}

// toClient marks a request memberForward passes on for a client of this hub (not one an intermediate hub relays):
// protocol is the WebSocket subprotocol httpauth.WSAuthForCenter kept for the browser, which the 101 must name, and verdict
// takes the center's hdrPeerAuth on the 101 before it comes off (finishUpgrade).
type toClient struct {
	protocol string
	verdict  func(raw string)
}

type toClientKey struct{}

// finishUpgrade completes a 101 on its way to a client of this hub. ReverseProxy writes an upgrade's answer without
// WriteHeader, so codeWriter never sees it: the peer-only verdict comes off here, and the subprotocol httpauth.WSAuthForCenter
// kept for the browser is named when the center named none.
func finishUpgrade(res *http.Response) error {
	if res.StatusCode != http.StatusSwitchingProtocols || res.Request == nil {
		return nil
	}
	to, ok := res.Request.Context().Value(toClientKey{}).(toClient)
	if !ok {
		return nil // an intermediate hop: the hub that forwarded it for its client still reads the verdict
	}
	if raw := res.Header.Get(hdrPeerAuth); raw != "" && to.verdict != nil {
		to.verdict(raw)
	}
	res.Header.Del(hdrPeerAuth)
	if to.protocol != "" && res.Header.Get("Sec-WebSocket-Protocol") == "" {
		res.Header.Set("Sec-WebSocket-Protocol", to.protocol)
	}
	return nil
}

// forwardToCenter passes a request on toward the center, or answers 503 center_unreachable.
func (h *Hub) forwardToCenter(w http.ResponseWriter, r *http.Request) {
	c := h.centerID()
	if h.meshForwardTo(w, r, c) {
		return
	}
	if strings.HasPrefix(r.URL.Path, publicshare.AgentSharePrefix) {
		publicshare.ShareHeaders(w)
		publicshare.ShareNotFound(w)
		return
	}
	if isPublicArtifactStateRoute(r.URL.Path) {
		h.artifactStateUnavailable(w, r)
		return
	}
	if isPublicArtifactRoute(r.URL.Path) {
		artifactNotFound(w, r)
		return
	}
	if isArtifactAPIRoute(r.URL.Path) {
		h.artifactErr(w, r, http.StatusServiceUnavailable, "unavailable", "artifacts.unavailable")
		return
	}
	name := cmp.Or(h.hubNameOf(c), shortID(c))
	writeCode(w, http.StatusServiceUnavailable, "center_unreachable", i18n.T(h.requestLang(r), "hub-peer_http.center_unreachable", i18n.Args{"name": name}),
		map[string]any{"center": map[string]any{"hub_id": c, "name": name}})
}

func isArtifactAPIRoute(path string) bool {
	return path == "/api/v1/artifacts" ||
		strings.HasPrefix(path, "/api/v1/artifacts/") ||
		path == "/api/v1/artifact-drafts" ||
		strings.HasPrefix(path, "/api/v1/artifact-drafts/")
}

func isPublicArtifactRoute(path string) bool {
	return strings.HasPrefix(path, publicArtifactSitePrefix) ||
		strings.HasPrefix(path, publicArtifactPreviewPrefix)
}

// isPublicArtifactStateRoute is a one-line forwarder to artifactrules.IsPublicStateRoute.
func isPublicArtifactStateRoute(path string) bool { return artifactrules.IsPublicStateRoute(path) }

// codeWriter remembers the final status written (and lets WebSocket upgrades through), stripping the peer-only auth
// verdict header before any response reaches a client.
type codeWriter struct {
	http.ResponseWriter
	code       int
	onPeerAuth func(principal)
	// onRefused runs on a final answer whose verdict is peerAuthRefused (a 401, or 403 extension_token_local_only);
	// true: it answered instead, and the center's answer is dropped.
	onRefused func() bool
	answered  bool
}

func (c *codeWriter) WriteHeader(code int) {
	if c.answered {
		return
	}
	if code < http.StatusOK && code != http.StatusSwitchingProtocols { // informational: the final answer follows
		c.Header().Del(hdrPeerAuth)
		c.ResponseWriter.WriteHeader(code)
		return
	}
	refused := false
	if raw := c.Header().Get(hdrPeerAuth); raw != "" {
		c.Header().Del(hdrPeerAuth)
		if raw == peerAuthRefused {
			refused = true
		} else if c.onPeerAuth != nil {
			if p, ok := decodePeerAuth(raw); ok {
				c.onPeerAuth(p)
			}
		}
	}
	if c.code == 0 {
		c.code = code
		if refused && code >= http.StatusBadRequest && c.onRefused != nil && c.onRefused() {
			c.answered = true
			return
		}
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *codeWriter) Write(b []byte) (int, error) {
	if c.code == 0 {
		c.WriteHeader(http.StatusOK)
	}
	if c.answered {
		return len(b), nil
	}
	return c.ResponseWriter.Write(b)
}

func (c *codeWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// ResponseController follows Unwrap to flush the underlying stream.
func (c *codeWriter) Flush() { _ = http.NewResponseController(c.ResponseWriter).Flush() }

// dropProxiedApps cuts every request this hub is passing on (the center changed).
func (h *Hub) dropProxiedApps() {
	ms := &h.mesh
	ms.mu.Lock()
	proxied := ms.proxied
	ms.proxied = nil
	ms.mu.Unlock()
	for cancel := range proxied {
		(*cancel)()
	}
}

// The admin page's peers API (docs/archive/operations/plan-hub-mesh.md 2.7): registerPeerAdmin registers the routes
// on the admin mux, behind the admin login.

// peerItem is one paired hub as the admin page lists it.
type peerItem struct {
	HubID           string     `json:"hub_id"`
	Name            string     `json:"name"`
	State           string     `json:"state"` // connected | connecting | offline | refused
	Address         string     `json:"address,omitempty"`
	RTTMS           *int       `json:"rtt_ms,omitempty"`
	Since           *time.Time `json:"since,omitempty"`
	Error           string     `json:"error,omitempty"`
	Machines        int        `json:"machines"`                   // the computers in its hub.json (a member's go through it to the center)
	MachinesRelayed int        `json:"machines_relayed,omitempty"` // of Machines, separate relayed (derived) computers on this hub
	MachinesDirect  int        `json:"machines_direct,omitempty"`  // of Machines, already reached directly on this hub (folded by machine_uid)
	Role            string     `json:"role"`                       // center | member (plan-hub-center.md 6)
}

type discoveredHub struct {
	HubID     string    `json:"hub_id"`
	Name      string    `json:"name"`
	Addresses []string  `json:"addresses"`
	TLSPort   int       `json:"tls_port,omitempty"`
	FP        string    `json:"fp"`
	Version   string    `json:"version,omitempty"`
	Seen      time.Time `json:"-"`
}

func (h *Hub) registerPeerAdmin(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/peers", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"peers": h.peerItems(), "discovered": h.discoveredHubs()})
	})
	mux.HandleFunc("POST /api/v1/admin/peers/code", func(w http.ResponseWriter, r *http.Request) {
		code, err := h.newPeerCode(r.Context())
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, errNoTLS) {
				status = http.StatusConflict
			}
			writeErr(w, status, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, code)
	})
	mux.HandleFunc("POST /api/v1/admin/peers", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Code string `json:"code"`
		}
		if err := decodeJSONBody(w, r, &req, 16<<10); err != nil || strings.TrimSpace(req.Code) == "" {
			writeBodyErr(w, err, errors.New("code is required"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		p, err := h.joinPeer(ctx, req.Code)
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, errNoTLS) {
				status = http.StatusConflict
			}
			writeErr(w, status, err)
			return
		}
		// The link comes up within moments: answer with it when it does.
		deadline := time.Now().Add(5 * time.Second)
		for h.peerLinkTo(p.HubID) == nil && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
			case <-h.meshWait():
			case <-time.After(200 * time.Millisecond):
			}
		}
		for _, it := range h.peerItems() {
			if it.HubID == p.HubID {
				writeJSON(w, it)
				return
			}
		}
		writeJSON(w, peerItem{HubID: p.HubID, Name: p.Name, State: "connecting"})
	})
	mux.HandleFunc("POST /api/v1/admin/peers/probe", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Address string `json:"address"`
		}
		if err := decodeJSONBody(w, r, &req, 4<<10); err != nil || strings.TrimSpace(req.Address) == "" {
			writeBodyErr(w, err, errors.New("address is required"))
			return
		}
		info, err := federation.ProbeHub(r.Context(), req.Address)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, info)
	})
	mux.HandleFunc("DELETE /api/v1/admin/peers/{hub_id}", func(w http.ResponseWriter, r *http.Request) {
		ok, err := h.unpairPeer(r.Context(), r.PathValue("hub_id"), true)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			writeErr(w, http.StatusNotFound, errors.New("not paired with that hub"))
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/v1/admin/routes", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, h.meshRoutes())
	})
	mux.HandleFunc("GET /api/v1/admin/mesh", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, h.meshSummary())
	})
	// Set as center (plan-hub-center.md 2): {"confirm": true} when the center now in place cannot be reached.
	mux.HandleFunc("POST /api/v1/admin/peers/{hub_id}/center", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Confirm bool `json:"confirm"`
		}
		// No body means confirm=false; a malformed or oversized one is refused rather than read as that.
		if err := decodeJSONBody(w, r, &req, 4<<10); err != nil && !errors.Is(err, io.EOF) {
			writeBodyErr(w, err, err)
			return
		}
		target := r.PathValue("hub_id")
		if target != h.hubID() && !h.inGroup(target) {
			writeErrCode(w, http.StatusNotFound, "not_in_group", i18n.Err("hub-peer_admin.not_in_group"))
			return
		}
		if _, err := h.setCenter(r.Context(), target, req.Confirm); err != nil {
			if errors.Is(err, errMeshElection) {
				writeErrCode(w, http.StatusInternalServerError, "election_failed", err)
				return
			}
			code := "unreachable"
			if errors.Is(err, errCenterOffline) {
				code = "confirm_required"
			}
			writeErrCode(w, http.StatusConflict, code, err)
			return
		}
		writeJSON(w, h.meshSummary())
	})
}

// meshHubItem is a hub of the group as the admin page lists it.
type meshHubItem struct {
	HubID  string `json:"hub_id"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	Online bool   `json:"online"`
	Self   bool   `json:"self,omitempty"`
	Paired bool   `json:"paired,omitempty"` // paired with this hub directly
}

// meshSummary is GET /api/v1/admin/mesh: this hub's role, the center, the term, and every hub of the group.
func (h *Hub) meshSummary() map[string]any {
	g, self, role := h.group(), h.hubID(), "center"
	if g.Center != self {
		role = "member"
	}
	center := map[string]any{"hub_id": g.Center, "name": h.hubNameOf(g.Center), "online": g.Center == self || h.meshView().reachable(g.Center)}
	hubs := []meshHubItem{}
	for _, mh := range h.meshHubs() {
		it := meshHubItem{HubID: mh.HubID, Name: mh.Name, Role: "member", Online: mh.Online, Self: mh.Self}
		if mh.Center {
			it.Role = "center"
		}
		_, it.Paired = h.pairedWith(mh.HubID)
		hubs = append(hubs, it)
	}
	return map[string]any{"role": role, "center": center, "term": g.Term, "hubs": hubs}
}

// inGroup: hub is paired with this one, or can be reached (through another hub of the group).
func (h *Hub) inGroup(hub string) bool {
	_, ok := h.pairedWith(hub)
	return ok || h.meshView().reachable(hub)
}

// peerCLIRoutes serve the peers API to `personad hub pair --peer` and `personad hub peer …` on the hub's machine, under
// /api/v1/admin/cli/: the master token, over loopback (like the admin UI's reload), no admin session.
func (h *Hub) peerCLIRoutes(open *http.ServeMux) {
	peers := http.NewServeMux()
	h.registerPeerAdmin(peers)
	httpauth.RegisterDRRoutes(peers, h.drHandlerDeps)
	httpauth.RegisterTLSRoutes(peers, h.tlsHandlerDeps)
	httpauth.RegisterNodeRevokeCLIRoutes(peers, h.machineRevokeDeps)
	open.Handle("/api/v1/admin/cli/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !remoteIP(r).IsLoopback() || tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(h.cfg.Token)) != 1 {
			writeErrCode(w, http.StatusForbidden, "forbidden", errors.New("the peers command line needs the master token over loopback"))
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.Replace(r.URL.Path, "/api/v1/admin/cli/", "/api/v1/admin/", 1)
		r2.URL.RawPath = ""
		jsonRouteErrors(peers).ServeHTTP(w, r2)
	}))
}

func (h *Hub) peerItems() []peerItem {
	v, idx := h.meshView(), peercount.NewIndex()
	for _, m := range h.machinesNow() {
		if !h.machineLeaving(m.cfg.ID) {
			m.mu.Lock()
			idx.Record(m.derived, m.paths)
			m.mu.Unlock()
		}
	}
	ms := &h.mesh
	ms.mu.Lock()
	out := make([]peerItem, 0, len(ms.peers))
	for id, p := range ms.peers {
		it := peerItem{HubID: id, Name: p.Name, State: "connecting", Role: "member"}
		if v != nil && v.hubs[id] != nil && v.hubs[id].rec.Name != "" {
			it.Name = v.hubs[id].rec.Name
		}
		if l := ms.links[id]; l != nil && l.Ctx.Err() == nil {
			since := l.Since
			it.State, it.Address, it.Since = "connected", l.Address, &since
			if rtt := l.RTTMS(); rtt > 0 {
				it.RTTMS = &rtt
			}
		} else if st, ok := ms.dialErr[id]; ok && st.Error != "" {
			it.State, it.Error = "offline", st.Error
			if st.Refused {
				it.State = "refused"
			}
		}
		if id == ms.group.Center {
			it.Role = "center"
		}
		if r := ms.records[id]; r != nil {
			it.Machines = len(r.Machines)
			it.MachinesRelayed, it.MachinesDirect = idx.Count(id, len(r.Machines), func(i int) string { return r.Machines[i].ID })
		}
		out = append(out, it)
	}
	ms.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || out[i].Name == out[j].Name && out[i].HubID < out[j].HubID
	})
	return out
}

// meshRoutes is GET /api/v1/admin/routes: how every hub of the group is reached, and every computer with its paths.
func (h *Hub) meshRoutes() map[string]any {
	v := h.meshView()
	type hubRoute struct {
		HubID     string `json:"hub_id"`
		Name      string `json:"name"`
		Reachable bool   `json:"reachable"`
		Hops      int    `json:"hops"`
		RTTMS     *int   `json:"rtt_ms,omitempty"`
		Next      string `json:"next,omitempty"`
		Self      bool   `json:"self,omitempty"`
		Center    bool   `json:"center,omitempty"`
	}
	type machineRoute struct {
		ID    string     `json:"id"`
		UID   string     `json:"machine_uid,omitempty"`
		Name  string     `json:"name"`
		Paths []pathInfo `json:"paths"`
	}
	out := map[string]any{"hubs": []hubRoute{}, "machines": []machineRoute{}}
	if v == nil {
		return out
	}
	center := h.centerID()
	var hubs []hubRoute
	for id, vh := range v.hubs {
		hr := hubRoute{HubID: id, Name: vh.rec.Name, Reachable: vh.reachable, Hops: vh.hops, Next: vh.next, Self: id == v.self, Center: id == center}
		if vh.rtt >= 0 {
			rtt := vh.rtt
			hr.RTTMS = &rtt
		}
		hubs = append(hubs, hr)
	}
	sort.Slice(hubs, func(i, j int) bool {
		return hubs[i].Hops < hubs[j].Hops || hubs[i].Hops == hubs[j].Hops && hubs[i].HubID < hubs[j].HubID
	})
	machines := []machineRoute{}
	for _, m := range h.machineList() {
		mm := h.localMachine(m.ID)
		if mm == nil {
			continue
		}
		machines = append(machines, machineRoute{ID: m.ID, UID: m.MachineUID, Name: m.Name, Paths: h.pathInfos(mm)})
	}
	out["hubs"], out["machines"] = hubs, machines
	return out
}

// Plaintext hub links (docs/server/mesh.md "Plaintext links", #4514): off unless hub.json lists mesh.plaintext.allow. Then pairing
// and the link may also go over http:// and ws://, in and out, but only with the addresses listed; everything else
// still needs TLS. Nothing on such a link is encrypted or pinned: the peer credential, the apps' requests a member
// passes on (with their credentials) and node streams can be read and changed on the way. The credentials each hub
// issued the other are all that is checked.

var errPlainNotAllowed = federation.ErrPlainNotAllowed

// plainRules is mesh.plaintext.allow parsed. Each entry is one of:
//   - "*": every address;
//   - a network or an address ("192.0.2.0/24", "2001:db8::/32", "192.0.2.7");
//   - an IPv4 address with trailing wildcard octets ("192.0.2.*", "198.51.*.*"), the same as its network;
//   - a host name ("hub.example.com") or a name wildcard ("*.example.com": any name under it, not the name itself).
//
// Addresses apply both ways; names only to dialing, since an incoming connection has an address and no name (and a
// reverse lookup says whatever its owner wants).
type plainRules struct {
	prefixes []netip.Prefix
	names    []string // lower case; "*.example.com" or "hub.example.com"
	any      bool
}

func (r plainRules) on() bool { return r.any || len(r.prefixes) > 0 || len(r.names) > 0 }

func parsePlainRules(list []string) (plainRules, error) {
	var r plainRules
	for _, raw := range list {
		s := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case s == "":
		case s == "*":
			r.any = true
		case strings.Contains(s, "*") && !strings.HasPrefix(s, "*."):
			p, err := octetWildcard(s)
			if err != nil {
				return plainRules{}, err
			}
			r.prefixes = append(r.prefixes, p)
		default:
			if ps, err := parseCIDRs([]string{s}); err == nil {
				r.prefixes = append(r.prefixes, ps...)
			} else if validHostPattern(s) {
				r.names = append(r.names, strings.TrimSuffix(s, "."))
			} else {
				return plainRules{}, fmt.Errorf("not a network, an address or a host name: %q", raw)
			}
		}
	}
	return r, nil
}

// octetWildcard: "192.0.2.*" is 192.0.2.0/24, "198.51.*.*" 198.51.0.0/16; a * only after the fixed octets.
func octetWildcard(s string) (netip.Prefix, error) {
	parts := strings.Split(s, ".")
	bad := fmt.Errorf("a wildcard address is like 192.0.2.* (trailing * octets only): %q", s)
	if len(parts) != 4 {
		return netip.Prefix{}, bad
	}
	var b [4]byte
	fixed := 0
	for i, p := range parts {
		if p == "*" {
			continue
		}
		if fixed != i {
			return netip.Prefix{}, bad
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 || p != strconv.Itoa(n) {
			return netip.Prefix{}, bad
		}
		b[i] = byte(n)
		fixed++
	}
	return netip.PrefixFrom(netip.AddrFrom4(b), fixed*8), nil
}

// validHostPattern: a DNS name, optionally starting with "*." (and at least two labels after it).
func validHostPattern(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if rest, ok := strings.CutPrefix(s, "*."); ok {
		if !strings.Contains(rest, ".") {
			return false // "*.com" would be most of the internet
		}
		s = rest
	}
	if s == "" || len(s) > 253 {
		return false
	}
	if last := s[strings.LastIndexByte(s, '.')+1:]; strings.Trim(last, "0123456789") == "" {
		return false // "192.0.2" is a mistyped address, not a name
	}
	for _, l := range strings.Split(s, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// matchName: host (a name, not an address) matches one of the name patterns.
func (r plainRules) matchName(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, n := range r.names {
		if rest, ok := strings.CutPrefix(n, "*"); ok {
			if strings.HasSuffix(host, rest) && len(host) > len(rest) {
				return true
			}
		} else if host == n {
			return true
		}
	}
	return false
}

// plainPeerRules are mesh.plaintext.allow; none (plaintext off) when any entry does not parse, so a typo never
// opens more than was meant.
func (h *Hub) plainPeerRules() plainRules {
	if len(h.cfg.Mesh.Plaintext.Allow) == 0 {
		return plainRules{}
	}
	r, err := parsePlainRules(h.cfg.Mesh.Plaintext.Allow)
	if err != nil {
		return plainRules{}
	}
	return r
}

// plainPeersOn: plaintext links are allowed with something.
func (h *Hub) plainPeersOn() bool { return h.plainPeerRules().on() }

// checkPlainPeers logs, once at start, what mesh.plaintext does.
func (h *Hub) checkPlainPeers() {
	if len(h.cfg.Mesh.Plaintext.Allow) == 0 {
		return
	}
	r, err := parsePlainRules(h.cfg.Mesh.Plaintext.Allow)
	if err != nil {
		h.logf("mesh.plaintext.allow: %v; links to other hubs stay TLS only until it is fixed", err)
		return
	}
	if r.any {
		h.logf("WARNING: mesh.plaintext.allow has \"*\": links with other hubs anywhere, the internet included, may go without TLS (unencrypted, unpinned)")
		return
	}
	h.logf("WARNING: mesh.plaintext.allow is set; links with other hubs at %s may go without TLS (unencrypted, unpinned)",
		strings.Join(h.cfg.Mesh.Plaintext.Allow, ", "))
}

// plainPeerAllowed: ip is in mesh.plaintext.allow. A container's gateway never is: it relays connections from
// anywhere (admin_gateway.go), so allowing it would allow everyone.
func (h *Hub) plainPeerAllowed(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || h.adminGateway(ip) {
		return false
	}
	r := h.plainPeerRules()
	if r.any {
		return true
	}
	for _, p := range r.prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// plainPeerRequest: a plaintext request for pairing or a link (and nothing else) from an allowed address.
func (h *Hub) plainPeerRequest(r *http.Request) bool {
	if r.TLS != nil || (r.URL.Path != peerPath && r.URL.Path != peerPairPath) {
		return false
	}
	if _, passed := forwardedOf(r); passed { // a member's link stream: never a pairing or a link of its own
		return false
	}
	return h.plainPeerAllowed(remoteIP(r))
}

func isPlainEndpoint(e string) bool { return strings.HasPrefix(e, "http://") }

// plainBase is raw as an http:// base URL (scheme and host only), if it is one.
func plainBase(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" ||
		u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return "http://" + u.Host, true
}

// plainEndpoints are the http:// addresses other hubs may use to reach this one without TLS: mesh.plaintext.advertise
// and, with no TLS listener, this hub's own plaintext addresses. None while plaintext links are off.
func (h *Hub) plainEndpoints() []string {
	if !h.plainPeersOn() {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		if b, ok := plainBase(raw); ok && !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	for _, raw := range h.cfg.Mesh.Plaintext.Advertise {
		add(raw)
	}
	for _, e := range h.endpointList() {
		if e.Scheme == "http" {
			add(e.URL)
		}
	}
	return out
}

// peerDialable drops the http:// candidates this hub may not dial: all of them while plaintext links are off, and
// those at an address not allowed (a name not matching a name rule is checked once it is resolved, plainPeerDial).
func (h *Hub) peerDialable(eps []string) []string {
	on := h.plainPeersOn()
	var out []string
	for _, e := range eps {
		if isPlainEndpoint(e) {
			if !on {
				continue
			}
			if u, err := url.Parse(e); err != nil {
				continue
			} else if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !h.plainPeerAllowed(ip) {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// plainPeerDial connects to a peer's http:// address, to an allowed one only. A name matching a name rule may go to
// whatever it resolves to (that rule trusts the name, and so the DNS answer); any other name is resolved here and
// only its allowed addresses are used.
func (h *Hub) plainPeerDial(ctx context.Context, d *net.Dialer, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	byName := false
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		if !h.plainPeersOn() {
			return nil, errPlainNotAllowed
		}
		byName = h.plainPeerRules().matchName(host)
		if ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
			return nil, err
		}
	}
	var errs []error
	for _, ip := range ips {
		if !byName && !h.plainPeerAllowed(ip) {
			continue
		}
		c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().WithZone("").String(), port))
		if err == nil {
			return c, nil
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return nil, errPlainNotAllowed
	}
	return nil, errors.Join(errs...)
}

// httpsOnly keeps the https candidates: what apps are shown (hello's mesh) never includes a plaintext address.
func httpsOnly(eps []string) []string {
	out := []string{}
	for _, e := range eps {
		if strings.HasPrefix(e, "https://") {
			out = append(out, e)
		}
	}
	return out
}
