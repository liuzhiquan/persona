package hub

import (
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/hub/httpauth"
	"github.com/nwverse/persona/server/internal/hub/publicshare"
	"github.com/nwverse/persona/server/internal/hub/reviewshares"
	"github.com/nwverse/persona/server/internal/shareproof"
)

type reviewShareStore interface {
	publicshare.Store
	reviewshares.Store
	ListReviewSnapshotsScoped(ctx context.Context, sourceMachine, sourceSession string, scope db.ReviewSnapshotListScope) ([]db.ReviewSnapshot, error)
}

var _ reviewShareStore = (*db.DB)(nil)

func (h *Hub) reviewStore() reviewShareStore {
	s, _ := h.store.(reviewShareStore)
	return s
}

func (h *Hub) reviewOwnerDeps() reviewshares.OwnerDeps {
	return reviewshares.OwnerDeps{
		Store:   func() reviewshares.Store { return h.reviewStore() },
		Host:    reviewHost{h},
		Digests: &h.review.digests,
		Caller: func(r *http.Request) (string, bool) {
			p := principalOf(r.Context())
			if p.Role != roleFull || p.PairHash != "" || p.Extension != "" {
				return "", false
			}
			return p.ID, true
		},
	}
}

type reviewRuntimeState struct {
	ingress       shareIngress
	access        publicshare.Access
	inviteKeyOnce sync.Once
	inviteKey     []byte
	digests       reviewshares.Digests
}

// reviewInviteKey derives a persistent 32-byte HMAC key for per-reviewer signed invite links.
func (h *Hub) reviewInviteKey() []byte {
	h.review.inviteKeyOnce.Do(func() {
		if h.cfg != nil && h.cfg.dir != "" {
			if k, err := h.secretBox().Derive("persona review invite v1", 32); err == nil && len(k) == 32 {
				h.review.inviteKey = k
				return
			}
		}
		var seed []byte
		if h.cfg != nil && h.cfg.Token != "" {
			seed = []byte(h.cfg.Token)
		} else {
			seed = make([]byte, 32)
			_, _ = rand.Read(seed)
		}
		if k, err := hkdf.Key(sha256.New, seed, nil, "persona review invite v1", 32); err == nil && len(k) == 32 {
			h.review.inviteKey = k
			return
		}
		k := make([]byte, 32)
		_, _ = rand.Read(k)
		h.review.inviteKey = k
	})
	return h.review.inviteKey
}

func (host reviewHost) PublicURL(rawToken string) string {
	h := host.hub
	if origin := h.sharing().SharingOrigin(); origin != "" {
		return origin + publicshare.PagePrefix + rawToken
	}
	if h.cfg != nil && strings.TrimSpace(h.cfg.PublicURL) != "" {
		return strings.TrimRight(strings.TrimSpace(h.cfg.PublicURL), "/") + publicshare.PagePrefix + rawToken
	}
	return publicshare.PagePrefix + rawToken
}

func (h *Hub) handlePublicReviewAPI(w http.ResponseWriter, r *http.Request) {
	h.review.access.Serve(w, r, h.reviewStore(), reviewHost{h})
}

func (h *Hub) serveReviewSite(w http.ResponseWriter, r *http.Request) {
	var dir string
	if h.cfg != nil {
		dir = h.cfg.dir
	}
	publicshare.ServeSite(w, r, dir, webDist, func() bool {
		origin, dedicated := h.sharing().SharingDispatchTarget()
		return dedicated && origin != "" && publicshare.MatchesOriginHost(r, origin)
	})
}

type reviewHost struct{ hub *Hub }

func (host reviewHost) Admit(w http.ResponseWriter, r *http.Request, tokenHash string, now time.Time) (string, func(), bool) {
	peer, authenticated := host.hub.sharingPeer(r, now)
	sourceKey := shareSourceKey(peer)
	ipHash := host.hub.review.access.IPHash(sourceKey, host.hub.hubID)
	if authenticated {
		w.Header().Set(shareproof.Acknowledgement, shareproof.Accepted)
	}
	release, admitted := host.hub.review.ingress.enter(sourceKey, tokenHash, now)
	return ipHash, release, admitted
}

func (host reviewHost) InviteKey() []byte { return host.hub.reviewInviteKey() }
func (reviewHost) CheckPasscode(encoded, password string) bool {
	return httpauth.CheckAdminPassword(encoded, password)
}
func (host reviewHost) WakeDigest() { host.hub.review.digests.Wake() }

func (reviewHost) HashPasscode(password string) (string, error) {
	return httpauth.HashAdminPassword(password)
}

func (host reviewHost) BeginDigest(ctx context.Context) (func(), bool) {
	if quiesceHeld(ctx) {
		return func() {}, true
	}
	if !host.hub.quiesce.begin() {
		return nil, false
	}
	return host.hub.quiesce.end, true
}

func (host reviewHost) Notify(request extwire.NotifyRequest) (string, bool, error) {
	request.Body = fitBody(request, "")
	result, err := host.hub.deliverNotify(request, "", "", "")
	return request.Body, result.Sent, err
}

func (host reviewHost) Manager(ctx context.Context, machine, session string) string {
	target := host.hub.defaultOwner(ctx)
	if machine != "" && session != "" {
		if owned := host.hub.sessionOwner(machine, session); owned != "" {
			target = owned
		}
	}
	if target == "" || host.hub.busConnOf(target) == nil {
		return ""
	}
	return target
}

func (host reviewHost) Inbox(ctx context.Context, target string, round assistantwire.InboxRound) error {
	_, err := callAssistant(ctx, host.hub.asstOf(target), assistantwire.InboxCollectedMethod, round)
	return err
}

func (host reviewHost) QuietMessage(ctx context.Context, target, session string, message assistantwire.QuietMessageRequest) {
	payload, err := json.Marshal(message)
	if err != nil {
		return
	}
	_, _ = callAssistant(ctx, host.hub.asstOf(target), assistantwire.HTTPMethod, assistantwire.HTTPRequest{
		Method: http.MethodPost,
		Path:   "/api/v1/assistant/conversations/" + url.PathEscape(session) + "/quiet-messages",
		Header: map[string][]string{
			"Content-Type":           {"application/json"},
			assistantwire.RoleHeader: {roleFull},
		},
		Body: payload,
	})
}

func (host reviewHost) Logf(format string, args ...any) { host.hub.logf(format, args...) }
