// Package sourceproxy runs a loopback HTTP reverse proxy that attaches
// Persona's model-source attribution headers (X-Persona-*) for clients that
// cannot configure custom request headers directly (such as Antigravity CLI/ACP).
//
//persona:layer application
package sourceproxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http/httpproxy"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/osproc"
)

const (
	prefixPath          = "/p/"
	tokenBytes          = 20 // 40 lowercase hex characters (within 16-24 random bytes)
	shutdownTimeout     = 2 * time.Second
	readHeaderTimeout   = 30 * time.Second
	defaultMaxLeases    = 512
	defaultLeaseTTL     = 24 * time.Hour
	maxCachedTransports = 64
)

var errCrossOriginRedirect = errors.New("sourceproxy: cross-origin redirect blocked")

// proxyOptions configures optional Proxy transport, capacity, TTL, and clock overrides.
type proxyOptions struct {
	transport http.RoundTripper
	maxLeases int
	leaseTTL  time.Duration
	now       func() time.Time
}

type leaseKey struct {
	upstream string
	source   modelhttp.Source
	proxyKey string
}

type resolvedProxy struct {
	httpProxy  string
	httpsProxy string
	noProxy    string
}

func (r resolvedProxy) key() string {
	return r.httpProxy + "\x00" + r.httpsProxy + "\x00" + r.noProxy
}

func (r resolvedProxy) proxyFunc() func(*http.Request) (*url.URL, error) {
	cfg := &httpproxy.Config{
		HTTPProxy:  r.httpProxy,
		HTTPSProxy: r.httpsProxy,
		NoProxy:    r.noProxy,
		CGI:        os.Getenv("REQUEST_METHOD") != "",
	}
	fn := cfg.ProxyFunc()
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		return fn(req.URL)
	}
}

type lease struct {
	key         leaseKey
	token       string
	scope       string
	upstream    string
	upstreamURL *url.URL
	source      atomic.Pointer[modelhttp.Source]
	proxy       *httputil.ReverseProxy
	lastUsed    time.Time
	prev, next  *lease
}

// Proxy is a fail-closed loopback reverse proxy multiplexing per-(upstream, source)
// attribution leases behind opaque random path prefixes on 127.0.0.1:0.
type Proxy struct {
	ln        net.Listener
	srv       *http.Server
	addr      string
	transport http.RoundTripper
	maxLeases int
	leaseTTL  time.Duration
	now       func() time.Time

	mu            sync.Mutex
	closed        bool
	byKey         map[leaseKey]*lease
	byToken       map[string]*lease
	byScope       map[string]*lease
	head, tail    *lease
	transports    map[string]*http.Transport
	transportRefs map[string]int
}

// New binds a loopback listener on 127.0.0.1:0 and starts serving leases.
func New() (*Proxy, error) {
	return newWithOptions(proxyOptions{})
}

// NewWithTransport binds 127.0.0.1:0 and uses rt for upstream requests when non-nil.
func NewWithTransport(rt http.RoundTripper) (*Proxy, error) {
	return newWithOptions(proxyOptions{transport: rt})
}

func newWithOptions(opts proxyOptions) (*Proxy, error) {
	ln, err := osproc.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	maxLeases := opts.maxLeases
	if maxLeases <= 0 {
		maxLeases = defaultMaxLeases
	}
	leaseTTL := opts.leaseTTL
	if leaseTTL == 0 {
		leaseTTL = defaultLeaseTTL
	}
	nowFn := opts.now
	if nowFn == nil {
		nowFn = time.Now
	}
	p := &Proxy{
		ln:            ln,
		addr:          ln.Addr().String(),
		transport:     opts.transport,
		maxLeases:     maxLeases,
		leaseTTL:      leaseTTL,
		now:           nowFn,
		byKey:         make(map[leaseKey]*lease),
		byToken:       make(map[string]*lease),
		byScope:       make(map[string]*lease),
		transports:    make(map[string]*http.Transport),
		transportRefs: make(map[string]int),
	}
	p.srv = &http.Server{
		Handler:           http.HandlerFunc(p.serveHTTP),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	go func() {
		_ = p.srv.Serve(ln)
	}()
	return p, nil
}

// Addr returns the bound loopback host:port address.
func (p *Proxy) Addr() string {
	if p == nil {
		return ""
	}
	return p.addr
}

// LeaseCount reports the number of active leases currently held by p.
func (p *Proxy) LeaseCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byToken)
}

// TransportCount reports the number of shared upstream transports currently cached by p.
func (p *Proxy) TransportCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.transports)
}

// Acquire returns a reusable loopback base URL and opaque worker scope for
// (upstream, source). It fails closed (ok == false) when upstream is not
// permitted by modelhttp.SourceAllowed or when source has no role.
func (p *Proxy) Acquire(upstream string, source modelhttp.Source) (proxyURL, scope string, ok bool) {
	return p.AcquireWithProxyEnv(upstream, source, nil)
}

// AcquireWithProxyEnv is Acquire with optional outbound proxy environment
// overrides (HTTP_PROXY/HTTPS_PROXY/ALL_PROXY/NO_PROXY) for dialing upstream.
func (p *Proxy) AcquireWithProxyEnv(upstream string, source modelhttp.Source, proxyEnv map[string]string) (proxyURL, scope string, ok bool) {
	if p == nil || source.Role == "" {
		return "", "", false
	}
	upstream = strings.TrimSpace(upstream)
	if !modelhttp.SourceAllowed(upstream) {
		return "", "", false
	}
	u, err := url.Parse(upstream)
	if err != nil || u.Opaque != "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", false
	}
	safe := source.Safe()
	resolved := resolveProxyEnv(proxyEnv)
	key := leaseKey{
		upstream: u.String(),
		source:   safe,
		proxyKey: resolved.key(),
	}

	var closeTrs []*http.Transport
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", "", false
	}
	now := p.now()
	closeTrs = p.evictExpiredLocked(now)
	if existing, exists := p.byKey[key]; exists {
		existing.lastUsed = now
		p.moveToFrontLocked(existing)
		urlStr, sc := p.leaseURL(existing.token), existing.scope
		p.mu.Unlock()
		closeIdleTransports(closeTrs)
		return urlStr, sc, true
	}

	token, err := randomToken()
	if err != nil {
		p.mu.Unlock()
		closeIdleTransports(closeTrs)
		return "", "", false
	}
	for len(p.byToken) >= p.maxLeases && p.tail != nil {
		if tr := p.removeLeaseLocked(p.tail); tr != nil {
			closeTrs = append(closeTrs, tr)
		}
	}
	rt := p.roundTripperLocked(key.proxyKey, resolved)
	l := p.newLease(key, token, u, safe, rt, now)
	p.byKey[key] = l
	p.byToken[token] = l
	p.byScope[l.scope] = l
	p.transportRefs[key.proxyKey]++
	p.pushFrontLocked(l)
	urlStr, sc := p.leaseURL(token), l.scope
	p.mu.Unlock()

	closeIdleTransports(closeTrs)
	return urlStr, sc, true
}

// RebindSession updates the Session ID bound to an existing lease identified by
// scope without changing its token or worker scope, so follow-up turns reuse
// the same loopback URL and ACP worker pool while forwarding the final session ID.
func (p *Proxy) RebindSession(scope, sessionID string) bool {
	if p == nil || scope == "" || sessionID == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	l := p.byScope[scope]
	if l == nil {
		return false
	}
	cur := *l.source.Load()
	if cur.Session == sessionID {
		l.lastUsed = p.now()
		p.moveToFrontLocked(l)
		return true
	}
	updated := cur
	updated.Session = sessionID
	updated = updated.Safe()
	newKey := l.key
	newKey.source = updated
	if p.byKey[l.key] == l {
		delete(p.byKey, l.key)
	}
	l.key = newKey
	l.source.Store(&updated)
	p.byKey[newKey] = l
	l.lastUsed = p.now()
	p.moveToFrontLocked(l)
	return true
}

// ReleaseScope revokes the lease identified by scope, if present.
func (p *Proxy) ReleaseScope(scope string) {
	if p == nil || scope == "" {
		return
	}
	p.mu.Lock()
	var tr *http.Transport
	if !p.closed {
		if l := p.byScope[scope]; l != nil {
			tr = p.removeLeaseLocked(l)
		}
	}
	p.mu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// ReleaseSession revokes all leases whose attributed Session matches sessionID.
func (p *Proxy) ReleaseSession(sessionID string) {
	if sessionID != "" {
		p.ReleaseSessions([]string{sessionID})
	}
}

// ReleaseSessions revokes all leases whose attributed Session matches any id in sessions.
func (p *Proxy) ReleaseSessions(sessions []string) {
	if p == nil || len(sessions) == 0 {
		return
	}
	var drop map[string]struct{}
	if len(sessions) > 1 {
		drop = make(map[string]struct{}, len(sessions))
		for _, s := range sessions {
			if s != "" {
				drop[s] = struct{}{}
			}
		}
		if len(drop) == 0 {
			return
		}
	} else if sessions[0] == "" {
		return
	}

	var closeTrs []*http.Transport
	p.mu.Lock()
	if !p.closed && len(p.byToken) > 0 {
		var toRemove []*lease
		for _, l := range p.byToken {
			sid := l.source.Load().Session
			if sid == "" {
				continue
			}
			match := false
			if drop != nil {
				_, match = drop[sid]
			} else {
				match = sid == sessions[0]
			}
			if match {
				toRemove = append(toRemove, l)
			}
		}
		for _, l := range toRemove {
			if tr := p.removeLeaseLocked(l); tr != nil {
				closeTrs = append(closeTrs, tr)
			}
		}
	}
	p.mu.Unlock()
	closeIdleTransports(closeTrs)
}

func (p *Proxy) leaseURL(token string) string {
	return "http://" + p.addr + prefixPath + token
}

func (p *Proxy) roundTripperLocked(proxyKey string, resolved resolvedProxy) http.RoundTripper {
	if p.transport != nil {
		return p.transport
	}
	if tr, ok := p.transports[proxyKey]; ok && tr != nil {
		return tr
	}
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = resolved.proxyFunc()
	p.transports[proxyKey] = tr
	return tr
}

func (p *Proxy) pushFrontLocked(l *lease) {
	l.prev = nil
	l.next = p.head
	if p.head != nil {
		p.head.prev = l
	} else {
		p.tail = l
	}
	p.head = l
}

func (p *Proxy) unlinkLocked(l *lease) {
	if l.prev != nil {
		l.prev.next = l.next
	} else if p.head == l {
		p.head = l.next
	}
	if l.next != nil {
		l.next.prev = l.prev
	} else if p.tail == l {
		p.tail = l.prev
	}
	l.prev = nil
	l.next = nil
}

func (p *Proxy) moveToFrontLocked(l *lease) {
	if p.head == l {
		return
	}
	p.unlinkLocked(l)
	p.pushFrontLocked(l)
}

func (p *Proxy) removeLeaseLocked(l *lease) *http.Transport {
	p.unlinkLocked(l)
	if p.byKey[l.key] == l {
		delete(p.byKey, l.key)
	}
	delete(p.byToken, l.token)
	delete(p.byScope, l.scope)
	pk := l.key.proxyKey
	if refs := p.transportRefs[pk] - 1; refs > 0 {
		p.transportRefs[pk] = refs
		return nil
	}
	delete(p.transportRefs, pk)
	if len(p.transports) > maxCachedTransports {
		if tr := p.transports[pk]; tr != nil {
			delete(p.transports, pk)
			return tr
		}
	}
	return nil
}

func (p *Proxy) evictExpiredLocked(now time.Time) []*http.Transport {
	if p.leaseTTL <= 0 {
		return nil
	}
	var closeTrs []*http.Transport
	for p.tail != nil && now.Sub(p.tail.lastUsed) > p.leaseTTL {
		if tr := p.removeLeaseLocked(p.tail); tr != nil {
			closeTrs = append(closeTrs, tr)
		}
	}
	return closeTrs
}

func closeIdleTransports(trs []*http.Transport) {
	for _, tr := range trs {
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}
}

func (p *Proxy) newLease(key leaseKey, token string, target *url.URL, safe modelhttp.Source, rt http.RoundTripper, now time.Time) *lease {
	targetCopy := *target
	upstreamOrigin := originOf(&targetCopy)
	upstreamStr := targetCopy.String()

	l := &lease{
		key:         key,
		token:       token,
		scope:       "src:" + token[:16],
		upstream:    upstreamStr,
		upstreamURL: &targetCopy,
		lastUsed:    now,
	}
	srcCopy := safe
	l.source.Store(&srcCopy)

	prefix := prefixPath + token
	basePath := strings.TrimRight(targetCopy.Path, "/")
	rp := &httputil.ReverseProxy{
		FlushInterval: -1,
		Transport:     rt,
		Rewrite: func(pr *httputil.ProxyRequest) {
			cleanRest, rawRest, ok := sanitizeSubpath(prefix, pr.In.URL.Path, pr.In.URL.RawPath, pr.In.RequestURI)
			if !ok {
				cleanRest, rawRest = "", ""
			}
			outPath := basePath + cleanRest
			if outPath == "" {
				outPath = "/"
			}
			pr.Out.URL.Scheme = targetCopy.Scheme
			pr.Out.URL.Host = targetCopy.Host
			pr.Out.URL.Path = outPath
			if rawRest != "" {
				pr.Out.URL.RawPath = basePath + rawRest
			} else {
				pr.Out.URL.RawPath = ""
			}
			pr.Out.URL.RawQuery = mergeQuery(targetCopy.RawQuery, pr.In.URL.RawQuery)
			pr.Out.Host = targetCopy.Host
			modelhttp.ClearSource(pr.Out.Header)
			if cur := l.source.Load(); cur != nil {
				cur.ApplyForURL(pr.Out.Header, upstreamStr)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				loc := strings.TrimSpace(resp.Header.Get("Location"))
				if loc != "" {
					resolved, err := resp.Request.URL.Parse(loc)
					if err != nil || originOf(resolved) != upstreamOrigin || resolved.User != nil {
						modelhttp.ClearSource(resp.Header)
						modelhttp.ClearSource(resp.Request.Header)
						return errCrossOriginRedirect
					}
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, errCrossOriginRedirect) {
				http.Error(w, "cross-origin redirect blocked", http.StatusBadGateway)
				return
			}
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		},
	}
	l.proxy = rp
	return l
}

func (p *Proxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, prefixPath)
	if !ok || rest == "" {
		http.NotFound(w, r)
		return
	}
	token := rest
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		token = rest[:slash]
	}

	var closeTr *http.Transport
	p.mu.Lock()
	var l *lease
	if !p.closed {
		l = p.byToken[token]
		if l != nil {
			now := p.now()
			if p.leaseTTL > 0 && now.Sub(l.lastUsed) > p.leaseTTL {
				closeTr = p.removeLeaseLocked(l)
				l = nil
			} else {
				l.lastUsed = now
				p.moveToFrontLocked(l)
			}
		}
	}
	p.mu.Unlock()
	if closeTr != nil {
		closeTr.CloseIdleConnections()
	}
	if l == nil {
		http.NotFound(w, r)
		return
	}
	prefix := prefixPath + token
	if _, _, valid := sanitizeSubpath(prefix, r.URL.Path, r.URL.RawPath, r.RequestURI); !valid {
		http.Error(w, "invalid request path", http.StatusBadRequest)
		return
	}
	l.proxy.ServeHTTP(w, r)
}

// Close shuts down the loopback server and releases all cached transports.
func (p *Proxy) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	transports := make([]*http.Transport, 0, len(p.transports))
	for _, tr := range p.transports {
		if tr != nil {
			transports = append(transports, tr)
		}
	}
	p.byKey = nil
	p.byToken = nil
	p.byScope = nil
	p.head = nil
	p.tail = nil
	p.transports = nil
	p.transportRefs = nil
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err := p.srv.Shutdown(ctx)
	if err != nil {
		_ = p.srv.Close()
	}
	closeIdleTransports(transports)
	return err
}

// sanitizeSubpath validates and cleans the request path following prefix
// ("/p/<token>"), rejecting dot-dot traversal, encoded dot-dot/slash/backslash,
// and backslashes so requests can never escape the upstream basePath.
func sanitizeSubpath(prefix, reqPath, rawPath, reqURI string) (cleanRest, keepRawRest string, ok bool) {
	if !strings.HasPrefix(reqPath, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(reqPath, prefix)
	if rest != "" && !strings.HasPrefix(rest, "/") {
		return "", "", false
	}
	if hasUnsafeDecodedSubpath(rest) {
		return "", "", false
	}
	rawRest := ""
	if rawPath != "" {
		if !strings.HasPrefix(rawPath, prefix) {
			return "", "", false
		}
		rawRest = strings.TrimPrefix(rawPath, prefix)
		if rawRest != "" && !strings.HasPrefix(rawRest, "/") {
			return "", "", false
		}
		if hasUnsafeRawSubpath(rawRest) {
			return "", "", false
		}
	}
	if reqURI != "" {
		uriPath, _, _ := strings.Cut(reqURI, "?")
		if idx := strings.Index(uriPath, "://"); idx >= 0 {
			afterScheme := uriPath[idx+3:]
			if slash := strings.IndexByte(afterScheme, '/'); slash >= 0 {
				uriPath = afterScheme[slash:]
			} else {
				uriPath = ""
			}
		}
		if !strings.HasPrefix(uriPath, prefix) {
			return "", "", false
		}
		uriRest := strings.TrimPrefix(uriPath, prefix)
		if uriRest != "" && !strings.HasPrefix(uriRest, "/") {
			return "", "", false
		}
		if hasUnsafeRawSubpath(uriRest) {
			return "", "", false
		}
	}
	if rest == "" {
		return "", "", true
	}
	cleaned := path.Clean(rest)
	if !strings.HasPrefix(cleaned, "/") || cleaned == "/.." || strings.HasPrefix(cleaned, "/../") {
		return "", "", false
	}
	if rest != "/" && strings.HasSuffix(rest, "/") && cleaned != "/" {
		cleaned += "/"
	}
	if rawRest != "" && cleaned == rest {
		keepRawRest = rawRest
	}
	return cleaned, keepRawRest, true
}

func hasUnsafeDecodedSubpath(rest string) bool {
	if strings.ContainsAny(rest, "\\\x00") {
		return true
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasUnsafeRawSubpath(rawRest string) bool {
	if strings.ContainsAny(rawRest, "\\\x00") {
		return true
	}
	lower := strings.ToLower(rawRest)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%00") ||
		strings.Contains(lower, "%2e%2e") || strings.Contains(lower, ".%2e") || strings.Contains(lower, "%2e.") {
		return true
	}
	for _, seg := range strings.Split(rawRest, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// MergeNoProxy ensures 127.0.0.1, localhost, and ::1 appear in a comma-separated
// NO_PROXY list without duplicating existing entries.
func MergeNoProxy(existing string) string {
	return mergeNoProxyValues(existing, "127.0.0.1", "localhost", "::1")
}

func mergeNoProxyValues(lists ...string) string {
	var parts []string
	seen := make(map[string]struct{}, 8)
	for _, list := range lists {
		for _, raw := range strings.Split(list, ",") {
			item := strings.TrimSpace(raw)
			if item == "" {
				continue
			}
			key := strings.ToLower(item)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			parts = append(parts, item)
		}
	}
	return strings.Join(parts, ",")
}

// ApplyNoProxyEnv merges existing and host NO_PROXY/no_proxy entries with
// 127.0.0.1, localhost, and ::1 in a KEY=VALUE environment slice.
func ApplyNoProxyEnv(env []string) []string {
	merged := mergeNoProxyValues(
		os.Getenv("NO_PROXY"),
		os.Getenv("no_proxy"),
		lastEnvValue(env, "NO_PROXY"),
		lastEnvValue(env, "no_proxy"),
		"127.0.0.1", "localhost", "::1",
	)
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (k == "NO_PROXY" || k == "no_proxy") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "NO_PROXY="+merged, "no_proxy="+merged)
}

// ApplyNoProxyMap merges host and env NO_PROXY/no_proxy entries with
// 127.0.0.1, localhost, and ::1 in env.
func ApplyNoProxyMap(env map[string]string) {
	if env == nil {
		return
	}
	merged := mergeNoProxyValues(
		os.Getenv("NO_PROXY"),
		os.Getenv("no_proxy"),
		env["NO_PROXY"],
		env["no_proxy"],
		"127.0.0.1", "localhost", "::1",
	)
	env["NO_PROXY"] = merged
	env["no_proxy"] = merged
}

// ApplyEnv rewrites GOOGLE_GEMINI_BASE_URL in env to a loopback lease on p when
// allowed by modelhttp.SourceAllowed, and merges loopback bypasses into
// NO_PROXY/no_proxy. When not allowed, env is returned untouched.
func ApplyEnv(p *Proxy, env []string, source modelhttp.Source) (out []string, scope string, applied bool) {
	upstream := strings.TrimSpace(lastEnvValue(env, "GOOGLE_GEMINI_BASE_URL"))
	if p == nil || upstream == "" || source.Role == "" || !modelhttp.SourceAllowed(upstream) {
		return env, "", false
	}
	proxyURL, leaseScope, ok := p.AcquireWithProxyEnv(upstream, source, proxyEnvFromSlice(env))
	if !ok {
		return env, "", false
	}
	replaced := make([]string, 0, len(env)+3)
	for _, kv := range env {
		k, _, hasEq := strings.Cut(kv, "=")
		if hasEq && k == "GOOGLE_GEMINI_BASE_URL" {
			continue
		}
		replaced = append(replaced, kv)
	}
	replaced = append(replaced, "GOOGLE_GEMINI_BASE_URL="+proxyURL)
	return ApplyNoProxyEnv(replaced), leaseScope, true
}

// ApplyMap clones env and rewrites GOOGLE_GEMINI_BASE_URL to a loopback lease
// on p when allowed by modelhttp.SourceAllowed, merging host and env loopback
// bypasses into NO_PROXY/no_proxy. When not allowed, env is returned untouched.
func ApplyMap(p *Proxy, env map[string]string, source modelhttp.Source) (out map[string]string, scope string, applied bool) {
	if p == nil || len(env) == 0 || source.Role == "" {
		return env, "", false
	}
	upstream := strings.TrimSpace(env["GOOGLE_GEMINI_BASE_URL"])
	if upstream == "" || !modelhttp.SourceAllowed(upstream) {
		return env, "", false
	}
	proxyURL, leaseScope, ok := p.AcquireWithProxyEnv(upstream, source, env)
	if !ok {
		return env, "", false
	}
	cloned := maps.Clone(env)
	cloned["GOOGLE_GEMINI_BASE_URL"] = proxyURL
	ApplyNoProxyMap(cloned)
	return cloned, leaseScope, true
}

func randomToken() (string, error) {
	buf := make([]byte, tokenBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func originOf(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		return scheme + "://" + host
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

func mergeQuery(baseQ, reqQ string) string {
	switch {
	case baseQ == "":
		return reqQ
	case reqQ == "":
		return baseQ
	default:
		return baseQ + "&" + reqQ
	}
}

func lastEnvValue(env []string, key string) string {
	val := ""
	prefix := key + "="
	for _, kv := range env {
		if rest, ok := strings.CutPrefix(kv, prefix); ok {
			val = rest
		}
	}
	return val
}

var proxyEnvKeys = []string{
	"HTTP_PROXY", "http_proxy",
	"HTTPS_PROXY", "https_proxy",
	"ALL_PROXY", "all_proxy",
	"NO_PROXY", "no_proxy",
}

func proxyEnvFromSlice(env []string) map[string]string {
	var out map[string]string
	for _, k := range proxyEnvKeys {
		if v := strings.TrimSpace(lastEnvValue(env, k)); v != "" {
			if out == nil {
				out = make(map[string]string, 4)
			}
			out[k] = v
		}
	}
	return out
}

func resolveProxyEnv(env map[string]string) resolvedProxy {
	pick := func(upper, lower string) string {
		if v := strings.TrimSpace(env[upper]); v != "" {
			return v
		}
		if v := strings.TrimSpace(env[lower]); v != "" {
			return v
		}
		if v := strings.TrimSpace(os.Getenv(upper)); v != "" {
			return v
		}
		return strings.TrimSpace(os.Getenv(lower))
	}
	httpProxy := pick("HTTP_PROXY", "http_proxy")
	httpsProxy := pick("HTTPS_PROXY", "https_proxy")
	allProxy := pick("ALL_PROXY", "all_proxy")
	if httpProxy == "" {
		httpProxy = allProxy
	}
	if httpsProxy == "" {
		httpsProxy = allProxy
	}
	noProxy := mergeNoProxyValues(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"), env["NO_PROXY"], env["no_proxy"])
	return resolvedProxy{
		httpProxy:  httpProxy,
		httpsProxy: httpsProxy,
		noProxy:    noProxy,
	}
}
