//go:build !assistant_shard || assistant_cards_views

package integration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/views"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

const testMachine = "server"

type viewHub struct {
	mu            sync.Mutex
	hello         assistant.Hello
	sessions      map[string][]proto.Session
	events        []string
	notifications []assistant.Notification
}

func newViewHub() *viewHub {
	return &viewHub{
		hello:    assistant.Hello{Assistant: assistant.Placement{MachineID: testMachine}},
		sessions: map[string][]proto.Session{testMachine: nil},
	}
}

func (h *viewHub) Hello(context.Context) (assistant.Hello, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello, nil
}

func (h *viewHub) DeviceCall(_ context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch p.Method {
	case assistant.DeviceSessionsList:
		return json.Marshal(map[string]any{"sessions": h.sessions[p.Device]})
	case assistant.DeviceSessionGet:
		var request struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(p.Params, &request)
		for _, session := range h.sessions[p.Device] {
			if session.SessionID == request.SessionID {
				return json.Marshal(map[string]any{"ok": true, "session": session})
			}
		}
		return json.Marshal(map[string]any{"ok": false})
	}
	return json.RawMessage(`{}`), nil
}

func (h *viewHub) CredentialRevoked(context.Context, string) (bool, error) { return false, nil }

func (h *viewHub) AppCall(context.Context, assistant.AppCall) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (h *viewHub) NotifyRequest(_ context.Context, p assistant.NotifyRequest) (assistant.NotifyResult, error) {
	h.mu.Lock()
	h.notifications = append(h.notifications, p.Notification)
	h.mu.Unlock()
	return assistant.NotifyResult{OK: true}, nil
}

func (h *viewHub) Broadcast(_ context.Context, b assistant.Broadcast) {
	var event struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(b.Message, &event)
	h.mu.Lock()
	h.events = append(h.events, event.Type)
	h.mu.Unlock()
}

func (h *viewHub) Snapshot(context.Context, assistant.Snapshot) (assistant.SnapshotResult, error) {
	return assistant.SnapshotResult{OK: true}, nil
}

func (h *viewHub) InboxChanged(context.Context, assistantwire.InboxChanged) {}

func (h *viewHub) Tell(string, any) error { return nil }

func (h *viewHub) setSessions(machine string, sessions ...proto.Session) {
	h.mu.Lock()
	h.sessions[machine] = sessions
	h.mu.Unlock()
}

func (h *viewHub) setPersonaView(value bool) {
	h.mu.Lock()
	h.hello.PersonaView = value
	h.mu.Unlock()
}

func (h *viewHub) eventTypes() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.events, " ")
}

func (h *viewHub) pushed() []assistant.Notification {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]assistant.Notification(nil), h.notifications...)
}

// viewStore is the root fakeViewsStore's behavior over the platform's settings store.
type viewStore struct {
	platformtest.MemStore
	mu    sync.Mutex
	views map[string]db.AssistantViewRow
	feed  []db.FeedRow
}

func (s *viewStore) CreateAssistantView(_ context.Context, row db.AssistantViewRow, feed db.FeedRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.views == nil {
		s.views = map[string]db.AssistantViewRow{}
	}
	s.views[row.ID] = row
	s.feed = append(s.feed, feed)
	return nil
}

func (s *viewStore) AssistantView(_ context.Context, conversation, id string) (*db.AssistantViewRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.views[id]
	if !ok || row.Conversation != conversation {
		return nil, db.ErrAssistantViewNotFound
	}
	copy := row
	return &copy, nil
}

func (s *viewStore) AssistantViews(_ context.Context, conversation string) ([]db.AssistantViewRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []db.AssistantViewRow{}
	for _, row := range s.views {
		if row.Conversation == conversation {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func (s *viewStore) UpdateAssistantView(_ context.Context, conversation, id string, expected int64, raw json.RawMessage, at time.Time) (*db.AssistantViewRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.views[id]
	if !ok || row.Conversation != conversation {
		return nil, db.ErrAssistantViewNotFound
	}
	if row.Version != expected {
		return nil, db.ErrAssistantViewVersion
	}
	row.View = raw
	row.Version++
	row.UpdatedAt = at
	s.views[id] = row
	copy := row
	return &copy, nil
}

func (s *viewStore) Feed(_ context.Context, conversation string, since time.Time, limit int) ([]db.FeedRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []db.FeedRow{}
	for _, row := range s.feed {
		if row.Conversation == conversation && row.At.After(since) && len(rows) < limit {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

var _ views.ViewStore = (*viewStore)(nil)

func newViewService(t *testing.T) (*assistant.Service, *viewHub, *viewStore) {
	t.Helper()
	hub := newViewHub()
	hub.setSessions(testMachine,
		proto.Session{SessionID: "conversation-a", Assistant: true},
		proto.Session{SessionID: "conversation-b", Assistant: true},
		proto.Session{SessionID: "ordinary", Assistant: false},
	)
	store := &viewStore{}
	service := newService(t, hub, store)
	return service, hub, store
}

func newService(t *testing.T, hub assistant.Hub, store assistant.Store) *assistant.Service {
	t.Helper()
	service := assistant.New(assistant.Options{
		Hub:   hub,
		Store: func() assistant.Store { return store },
		Logf:  func(string, ...any) {},
	})
	t.Cleanup(service.Close)
	return service
}

func toolView(ctx context.Context, service *assistant.Service, machine, conversation, name string, args json.RawMessage) (string, error) {
	result := service.Tool(ctx, assistant.ToolCall{
		MachineID: machine, SessionID: conversation, Name: name, Arguments: args,
	})
	if result.IsError {
		text := ""
		if len(result.Content) > 0 {
			text = result.Content[0].Text
		}
		return text, errors.New(text)
	}
	if len(result.Content) == 0 {
		return "", nil
	}
	return result.Content[0].Text, nil
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := writeGolden(path, got); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (UPDATE_GOLDEN=1 writes it)", name, err)
	}
	if got != string(want) {
		t.Errorf("%s differs from %s\n--- got ---\n%s\n--- want ---\n%s", name, path, got, want)
	}
}

// writeGolden does not let a narrowly selected partition's incomplete render erase a real fixture.
func writeGolden(path, got string) error {
	if got == "" {
		if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
			return fmt.Errorf("%s: refusing to replace a nonempty golden with an empty render", path)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(got), 0o644)
}

func randomConversationID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err)
	}
	return "view-test-" + hex.EncodeToString(raw[:])
}
