package hub

import (
	"net/http"
	"net/netip"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/httpauth"
)

// Administrator password/session auth and the open/closed admin route registration. The handlers and the argon2
// password core moved to hub/httpauth; this file keeps the exact route string literals in the root package (the
// route ownership guard parses root *.go) and the root method names the rest of the hub and white-box tests use.

// adminStore is the root view of the admin persistence surface (the httpauth.AdminStore alias shape).
type adminStore = httpauth.AdminStore

func (h *Hub) adminDB() (adminStore, bool) {
	s, ok := h.store.(adminStore)
	return s, ok && h.store != nil
}

func hashAdminPassword(password string) (string, error) { return httpauth.HashAdminPassword(password) }

func checkAdminPassword(encoded, password string) bool {
	return httpauth.CheckAdminPassword(encoded, password)
}

func adminPasswordProblem(password string) error { return httpauth.AdminPasswordProblem(password) }

// adminPasswordMin stays as the root constant the locale golden test references.
const adminPasswordMin = httpauth.AdminPasswordMin

func sha256Hex(s string) string { return httpauth.SHA256Hex(s) }
func randomToken() string       { return httpauth.RandomToken() }

const adminCookiePath = "/api/v1/admin/"

func (h *Hub) currentAdminSession(r *http.Request) (*db.AdminSession, error) {
	return h.adminCore().CurrentSession(r)
}

func (h *Hub) adminSession(w http.ResponseWriter, r *http.Request) (*db.AdminSession, bool) {
	return h.adminCore().Session(w, r)
}

func (h *Hub) startAdminSession(w http.ResponseWriter, r *http.Request, store adminStore) (*db.AdminSession, error) {
	return h.adminCore().StartSession(w, r, store)
}

func (h *Hub) adminSessionHours() int { return h.adminCore().SessionHours() }

func (h *Hub) adminStateView(r *http.Request, store adminStore, s *db.AdminSession) (adminStateView, error) {
	return h.adminCore().StateView(r, store, s)
}

type adminStateView = httpauth.StateView

func (h *Hub) adminSignedIn(w http.ResponseWriter, r *http.Request, store adminStore) {
	h.adminCore().SignedIn(w, r, store)
}

func (h *Hub) adminRetry(r *http.Request) time.Duration { return h.adminCore().RetryForTest(r) }
func (h *Hub) adminFailed(r *http.Request)              { h.adminCore().FailedForTest(r) }
func (h *Hub) adminLANSource(r *http.Request) bool      { return h.adminCore().LANSource(r) }

func (h *Hub) publicAdminLimits() SecurityConfig {
	v := httpauth.PublicLimits(h.httpSecurity())
	return SecurityConfig{
		TrustedCIDRs:          v.TrustedCIDRs,
		AllowPublicPlaintext:  v.AllowPublicPlaintext,
		PlaintextLoopbackOnly: v.PlaintextLoopbackOnly,
		PrivateNetworkOnly:    v.PrivateNetworkOnly,
		AuthFailures:          v.AuthFailures,
		AuthWindowSeconds:     v.AuthWindowSeconds,
		AuthBlockSeconds:      v.AuthBlockSeconds,
		AuthMaxSources:        v.AuthMaxSources,
	}
}

func (h *Hub) httpSecurity() httpauth.SecurityView {
	return httpauth.SecurityView{
		TrustedCIDRs:          h.cfg.Security.TrustedCIDRs,
		AllowPublicPlaintext:  h.cfg.Security.AllowPublicPlaintext,
		PlaintextLoopbackOnly: h.cfg.Security.PlaintextLoopbackOnly,
		PrivateNetworkOnly:    h.cfg.Security.PrivateNetworkOnly,
		AuthFailures:          h.cfg.Security.AuthFailures,
		AuthWindowSeconds:     h.cfg.Security.AuthWindowSeconds,
		AuthBlockSeconds:      h.cfg.Security.AuthBlockSeconds,
		AuthMaxSources:        h.cfg.Security.AuthMaxSources,
	}
}

func (h *Hub) adminRateLimited(w http.ResponseWriter, r *http.Request) bool {
	return h.adminCore().RateLimited(w, r)
}

// adminAuthRoutes registers the open (pre-sign-in) and closed (signed-in) admin routes with the exact literals.
// The component handlers resolve the store themselves (the original withStore wrapper is internal to them).
func (h *Hub) adminAuthRoutes(open, closed *http.ServeMux) {
	a := h.adminCore()
	open.HandleFunc("GET /api/v1/admin/state", a.HandleState)
	open.HandleFunc("POST /api/v1/admin/setup", a.HandleSetup)
	open.HandleFunc("POST /api/v1/admin/login", a.HandleLogin)
	open.HandleFunc("POST /api/v1/admin/logout", a.HandleLogout)
	h.setupCodeRoute(open)
	open.HandleFunc("POST /api/v1/admin/reload", a.HandleReload)
	closed.HandleFunc("POST /api/v1/admin/password", a.HandlePassword)
}

// Access-scope rules live in hub/httpauth/admin_access.go. The root keeps the adminScope adapter, the ifacePrefix
// white-box seam shape and the Hub methods the ~30 call sites and white-box tests use; the live books are the
// h.admin.core component. The fixture-free pure wrappers moved with their table tests into httpauth (phase 2a, #34788).

// ifacePrefix stays the root white-box seam shape with lowercase fields so existing test composites
// ({prefix: …, vpn: …}) compile unchanged; the adapter converts to httpauth.InterfacePrefix.
type ifacePrefix struct {
	prefix netip.Prefix
	vpn    bool
}

func inContainer() bool { return httpauth.InContainer() }

func forwardedIP(s string) netip.Addr { return httpauth.ForwardedIP(s) }

func scopeToHTTP(s adminScope) httpauth.AdminScope {
	return httpauth.AdminScope{Access: s.access, CIDRs: s.cidrs, Trusted: s.trusted, FromEnv: s.fromEnv}
}

func (h *Hub) adminContainer() bool {
	if h.admin.container != nil {
		return h.admin.container()
	}
	return httpauth.InContainer()
}

func (h *Hub) onAdminLAN(ip netip.Addr) bool {
	return h.adminCore().ScopeDecider().OnAdminLAN(ip)
}

func (h *Hub) addrInScope(scope adminScope, ip netip.Addr) bool {
	return h.adminCore().AddrInScope(scopeToHTTP(scope), ip)
}

func (h *Hub) noteGatewayRefused(ip netip.Addr) {
	h.adminCore().ScopeDecider().NoteGateway(ip)
}

func (h *Hub) adminInScope(r *http.Request) bool { return h.adminCore().InScope(r) }

func (h *Hub) addrsInScope(scope adminScope, r *http.Request) bool {
	return h.adminCore().ScopeDecider().AddrsInScope(scopeToHTTP(scope), r)
}

func (h *Hub) adminCanSetup(r *http.Request) bool { return h.adminCore().CanSetup(r) }

func (h *Hub) adminWouldAllow(r *http.Request, scope adminScope) bool {
	return h.adminCore().WouldAllow(r, scopeToHTTP(scope))
}
