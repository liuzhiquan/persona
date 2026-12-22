// Test-only assembly for the owner-style suites that need the real knowledge engine and sent-as-user ledger, but no
// assistant inbox or Service. It is a narrow Host implementation, not a copy of the root fake hub.

package ownerstyle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/ai"
	"github.com/nwverse/persona/server/internal/assistant/knowledge"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/proto"
)

type ownerStyleMemLedgerStore struct {
	*platformtest.MemStore
	mu    sync.Mutex
	rows  []db.SentAsUser
	fail  bool
	delay time.Duration
	reads atomic.Int32
}

func (st *ownerStyleMemLedgerStore) SentAsUsersForArchive(ctx context.Context, conn string, since, until time.Time) ([]db.SentAsUser, error) {
	st.reads.Add(1)
	st.mu.Lock()
	delay, fail := st.delay, st.fail
	rows := append([]db.SentAsUser(nil), st.rows...)
	st.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if fail {
		return nil, errors.New("sent_as_user ledger unavailable")
	}
	var out []db.SentAsUser
	for _, row := range rows {
		if row.Connector == conn && !row.At.Before(since) && row.At.Before(until) {
			out = append(out, row)
		}
	}
	return out, nil
}

func (st *ownerStyleMemLedgerStore) addSent(rows ...db.SentAsUser) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.rows = append(st.rows, rows...)
}

type ownerStyleKBSource struct{ name string }

func (s ownerStyleKBSource) Name() string { return s.name }

func (s ownerStyleKBSource) Chats(context.Context, int) ([]kb.SourceChat, error) { return nil, nil }

func (s ownerStyleKBSource) Messages(context.Context, kb.SourceChat, string, int) ([]kb.SourceMessage, string, bool, error) {
	return nil, "", false, nil
}

func (s ownerStyleKBSource) Download(context.Context, string, string) error { return nil }

type styleService struct {
	style            *Component
	host             *styleHost
	repositoryConfig string
}

func (s *styleService) ownerstyle() *Component { return s.style }

type inboxHub struct {
	Service *styleService
	f       *fakeHub
	st      *styleInboxStore
}

// InboxItem is the persisted fixture shape the one quarantine subtest writes. Only the fields this Host reads are
// declared; the root's full inbox row is not copied.
type InboxItem struct {
	ID                 string          `json:"id"`
	Source             string          `json:"source"`
	Kind               string          `json:"kind"`
	Connector          *InboxConnector `json:"connector,omitempty"`
	VisibilityExcluded bool            `json:"visibility_excluded"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

type InboxConnector = assistantwire.InboxConnector

const KindGroup = "group"

type styleInboxStore struct{ host *styleHost }

func (st *styleInboxStore) PutInboxItem(_ context.Context, id string, raw json.RawMessage, _ time.Time, _ any) error {
	var item InboxItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return err
	}
	if !item.VisibilityExcluded {
		return nil
	}
	parts := strings.Split(id, ":")
	if len(parts) < 2 {
		return nil
	}
	st.host.mu.Lock()
	st.host.excluded[parts[1]] = true
	st.host.mu.Unlock()
	return nil
}

func (h *inboxHub) setConfig(fn func(*assistantwire.InboxConfig)) {
	h.Service.host.mu.Lock()
	defer h.Service.host.mu.Unlock()
	fn(&h.Service.host.inbox)
}

type styleHost struct {
	knowledge.Host
	base    *platformtest.FakeBase
	f       *fakeHub
	kb      *knowledge.Component
	service *styleService

	mu       sync.Mutex
	inbox    assistantwire.InboxConfig
	excluded map[string]bool
}

var _ Host = (*styleHost)(nil)
var _ knowledge.Host = (*styleHost)(nil)

func (h *styleHost) ConversationVisibilityExcluded(_ context.Context, target Target, _ []*kb.Chat, _ map[string]bool, _ *assistantwire.InboxVisibilityConfig) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.excluded[target.Conversation]
}

func (h *styleHost) InboxConfigFresh(context.Context) (assistantwire.InboxConfig, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := h.inbox
	return cfg, nil
}

func (h *styleHost) Knowledge() *knowledge.Component { return h.kb }

func (h *styleHost) Models() *models.Component { return nil }

func (h *styleHost) RepositoryConfig() string { return h.service.repositoryConfig }

func (h *styleHost) VisibilityProviderAllowed(*assistantwire.InboxVisibilityConfig, string) bool {
	return true
}

func (h *styleHost) Store() platform.Store { return h.base.Store() }

func (h *styleHost) Lang(ctx context.Context) i18n.Lang {
	return i18n.Lang(h.Hello(ctx).Locale).Or(i18n.Default)
}

func (h *styleHost) Location(context.Context) *time.Location { return time.UTC }

func (h *styleHost) Hello(context.Context) assistantwire.Hello { return h.f.hello }

func (h *styleHost) Call(ctx context.Context, device, method string, params, out any) error {
	return h.base.Call(ctx, device, method, params, out)
}

func (h *styleHost) AppCall(ctx context.Context, app, method string, params, out any) error {
	return h.base.AppCall(ctx, app, method, params, out)
}

func (h *styleHost) Session(ctx context.Context, machine, id string) (proto.Session, bool) {
	return h.base.Session(ctx, machine, id)
}

func (h *styleHost) Sessions(ctx context.Context, machine string) ([]proto.Session, error) {
	return h.base.Sessions(ctx, machine)
}

func (h *styleHost) Device(ctx context.Context, id string) (assistantwire.Device, bool) {
	return h.base.Device(ctx, id)
}

func (h *styleHost) DeviceList(ctx context.Context) []assistantwire.Device {
	return h.base.DeviceList(ctx)
}

func (h *styleHost) Publish(ctx context.Context) { h.base.Publish(ctx) }

func (h *styleHost) Event(ctx context.Context, ev map[string]any) { h.base.Event(ctx, ev) }

func (h *styleHost) Push(ctx context.Context, n assistantwire.Notification) { h.base.Push(ctx, n) }

func (h *styleHost) RunCtx() context.Context { return h.base.RunCtx() }

func (h *styleHost) Logf(format string, args ...any) { h.base.Logf(format, args...) }

func (h *styleHost) WebBase(ctx context.Context) string { return h.base.WebBase(ctx) }

func (h *styleHost) Route(pattern string) http.HandlerFunc { return h.base.Route(pattern) }

func (h *styleHost) Handle(pattern string, fn http.HandlerFunc) { h.base.Handle(pattern, fn) }

func (h *styleHost) SavedZone(context.Context) (*time.Location, bool) { return time.UTC, true }

func (h *styleHost) Owner(context.Context) string { return h.f.hello.Owner }

func (h *styleHost) OwnerLanguage() i18n.Lang {
	return i18n.Lang(h.f.hello.Locale).Or(i18n.Default)
}

func (h *styleHost) PurposeModel(string) *ai.Client { return nil }

func (h *styleHost) TopicsNow() bool { return false }

func (h *styleHost) RecordingHook(*kb.Engine) {}

func (h *styleHost) AttendResume(*kb.Engine) {}

func (h *styleHost) Connected() bool { return true }

func (h *styleHost) EventPublisher() knowledge.EventPublisher { return nil }

func (h *styleHost) RecordingWait(time.Duration) {}

func (h *styleHost) RecordingTextDaysNow() int { return 0 }

func (h *styleHost) RecordingAudioDaysNow() int { return 0 }

func (h *styleHost) MinutesDaysNow() int { return 0 }

func (h *styleHost) TranscriptionReadyCached() bool { return false }

func (h *styleHost) EveningClock() (int, int) { return 0, 0 }

func newOwnerStyleHub(t *testing.T) (*inboxHub, *kb.Engine, *ownerStyleMemLedgerStore) {
	t.Helper()
	f := newFakeHub()
	f.hello.KB = &assistantwire.KBSettings{}
	f.hello.Owner = "Alex"
	base := platformtest.NewBase(t)
	ledger := &ownerStyleMemLedgerStore{MemStore: base.MemStore()}
	base.SetStore(ledger)
	h := &styleHost{base: base, f: f, excluded: map[string]bool{}}
	h.kb = knowledge.New(h, knowledge.Options{Dir: t.TempDir()})
	c := New(h)
	c.Routes()
	svc := &styleService{style: c, host: h}
	h.service = svc
	e, err := h.kb.Get(t.Context())
	if err != nil {
		t.Fatalf("open the knowledge base: %v", err)
	}
	t.Cleanup(h.kb.End)
	return &inboxHub{Service: svc, f: f, st: &styleInboxStore{host: h}}, e, ledger
}

func newInboxHubKB(t *testing.T) (*inboxHub, *kb.Engine) {
	t.Helper()
	h, e, _ := newOwnerStyleHub(t)
	h.Service.host.base.SetStore(&platformtest.MemStore{})
	return h, e
}
