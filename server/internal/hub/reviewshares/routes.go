package reviewshares

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/hub/publicshare"
)

// OwnerDeps binds the owner API to the hub's store, host and digest book. Store returns the review store, or nil when
// the hub database does not implement it. Caller authenticates the request and returns the owner credential id; it
// reports false for anything but a full owner credential.
type OwnerDeps = ownerDeps

type ownerDeps struct {
	Store   func() Store
	Host    Host
	Digests *Digests
	Caller  func(*http.Request) (credentialID string, ok bool)
}

// RegisterOwnerRoutes mounts the authenticated owner management API on the app API mux. The route patterns and the
// request timeout stay next to the handlers.
func RegisterOwnerRoutes(api *http.ServeMux, deps OwnerDeps) {
	wrap := func(fn func(Owner, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			credentialID, ok := deps.Caller(r)
			if !ok {
				apierr.WriteCode(w, http.StatusForbidden, "permission_denied", errors.New("full owner credentials required"))
				return
			}
			store := deps.Store()
			if store == nil {
				apierr.WriteCode(w, http.StatusServiceUnavailable, "unavailable", errors.New("review store unavailable"))
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			owner := NewOwner(store, deps.Host, deps.Digests, credentialID)
			fn(owner, w, r.WithContext(ctx))
		}
	}

	api.HandleFunc("POST /api/v1/review-shares", wrap(Owner.Create))
	api.HandleFunc("GET /api/v1/review-shares", wrap(Owner.List))
	api.HandleFunc("GET /api/v1/review-shares/{id}", wrap(Owner.Get))
	api.HandleFunc("GET /api/v1/review-shares/{id}/assets/{asset_id}", wrap(Owner.Asset))
	api.HandleFunc("PATCH /api/v1/review-shares/{id}", wrap(Owner.Update))
	api.HandleFunc("DELETE /api/v1/review-shares/{id}", wrap(Owner.Revoke))
	api.HandleFunc("POST /api/v1/review-shares/{id}/invites", wrap(Owner.CreateInvite))
	api.HandleFunc("GET /api/v1/review-shares/{id}/invites", wrap(Owner.ListInvites))
	api.HandleFunc("DELETE /api/v1/review-shares/{id}/invites/{invite_id}", wrap(Owner.RevokeInvite))
	api.HandleFunc("POST /api/v1/review-shares/{id}/digest", wrap(Owner.FlushDigest))
	api.HandleFunc("POST /api/v1/review-shares/{id}/seen", wrap(Owner.MarkSeen))
	api.HandleFunc("POST /api/v1/review-shares/{id}/comments", wrap(Owner.Comment))
	api.HandleFunc("PATCH /api/v1/review-shares/{id}/comments/{comment_id}/resolution", wrap(Owner.Resolve))
}

// RegisterPageRoutes mounts the public review pages. Unknown /r and /public-review paths keep the frozen not-found
// response; /r/ and /review-assets/ hand each request to site, which serves the built public-review assets.
func RegisterPageRoutes(mux *http.ServeMux, site http.HandlerFunc) {
	mux.HandleFunc("/r", func(w http.ResponseWriter, r *http.Request) {
		publicshare.Headers(w)
		http.NotFound(w, r)
	})
	mux.HandleFunc("/r/", site)
	mux.HandleFunc("/review-assets/", site)
	mux.HandleFunc("/public-review/", func(w http.ResponseWriter, r *http.Request) {
		publicshare.Headers(w)
		http.NotFound(w, r)
	})
}
