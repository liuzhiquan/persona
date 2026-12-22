package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nwverse/persona/server/internal/assistant/task/taskapp"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/rpc"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// The node discovers MCP tools while assistant.send is still starting its process. Run that callback outside fakeHub's mutex, since MCP calls read the hub too.
type startingPrivacyHub struct {
	Hub
	onStart func(DeviceCall) error
}

func (h *startingPrivacyHub) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	if p.Method == DeviceAssistantSend {
		if err := h.onStart(p); err != nil {
			return nil, err
		}
	}
	return h.Hub.DeviceCall(ctx, p)
}

func assertStartingAssistantTools(t *testing.T, s *Service, machine, session string, allowed bool) {
	t.Helper()
	names := privacyTools(t, s, machine, session, true)
	// Non-S2 assistant-only probes; computer_run is S2 and excluded in the Ordinary scene (#23568).
	for _, name := range []string{"kb_search", "lark_chats", "agents_list"} {
		if slices.Contains(names, name) != allowed {
			t.Fatalf("%s/%s: %s allowed=%v, tools=%v", machine, session, name, allowed, names)
		}
	}
	if got := privacyCall(t, s, machine, session, "lark_chats", true); got.IsError == allowed {
		t.Fatalf("%s/%s: allowed=%v, call=%+v", machine, session, allowed, got)
	}
}

func assertAssistantDiscoveryOnly(t *testing.T, s *Service, machine string) {
	t.Helper()
	if !slices.Contains(privacyTools(t, s, machine, "", true), "kb_search") {
		t.Fatal("runtime host cannot rediscover assistant tools")
	}
	if got := privacyCall(t, s, machine, "", "lark_chats", true); !got.IsError {
		t.Fatalf("sessionless discovery granted execution: %+v", got)
	}
}

func TestAssistantStartAuthorizesRuntimeDiscovery(t *testing.T) {
	for _, origin := range []string{OriginUser, OriginInbox} {
		t.Run(origin, func(t *testing.T) {
			s, devices, f, extensions := privacyService(t)
			store := &memStore{}
			s.setStore(func() Store { return store })
			f.setSessions("other")
			assertStartingAssistantTools(t, s, "other", "", false)
			started := 0
			setHub(s, &startingPrivacyHub{Hub: f, onStart: func(p DeviceCall) error {
				started++
				if p.Device != "other" {
					t.Fatalf("started on %s", p.Device)
				}
				// Claude can discover tools without a session ID; Codex initially uses a temporary process ID. Neither has a persisted origin at this point.
				assertStartingAssistantTools(t, s, "other", "", true)
				assertStartingAssistantTools(t, s, "other", "proc-starting", true)
				assertStartingAssistantTools(t, s, "work", "proc-starting", false)
				return nil
			}})
			var session proto.Session
			var err error
			if origin == OriginInbox {
				f.inbox = newFakeInbox()
				f.inbox.cfg.Agent.Enabled = true
				it := &InboxItem{ID: "event", Title: "Message", Agent: &InboxAgent{State: AgentRunning, ProcessingTurn: "runtime-discovery"}}
				s.inbox.items = map[string]*InboxItem{it.ID: it}
				session.MachineID, session.SessionID, err = s.startInboxAgent(context.Background(),
					InboxAgentConfig{Enabled: true, Machine: "other"}, it, "Handle this message")
			} else {
				session, err = s.Start(context.Background(), StartParams{MachineID: "other", Text: "Private request", Untitled: true})
			}
			if err != nil || started != 1 || session.MachineID != "other" || session.SessionID == "" {
				t.Fatalf("start=%+v, callbacks=%d, error=%v", session, started, err)
			}
			// The temporary machine grant is gone. Only the manager-recorded session can call tools. Runtime hosts may rediscover tools without a session ID.
			assertStartingAssistantTools(t, s, "other", session.SessionID, true)
			assertAssistantDiscoveryOnly(t, s, "other")
			assertStartingAssistantTools(t, s, "other", "proc-starting", false)
			assertStartingAssistantTools(t, s, "work", session.SessionID, false)
			s.origins.mu.Lock()
			var o convOrigin
			if recorded := s.origins.m[session.SessionID]; recorded != nil {
				o = *recorded
			}
			s.origins.mu.Unlock()
			if o.By != originByStart || o.Origin != origin || o.MachineID != "other" {
				t.Fatalf("recorded origin=%+v", o)
			}
			// A manager restart reloads the recorded grant, without a new start window.
			restarted := New(Options{Hub: f, Devices: devices, Store: func() Store { return store }, Logf: t.Logf})
			restarted.SetExtensions(extensions)
			assertStartingAssistantTools(t, restarted, "other", session.SessionID, true)
			assertAssistantDiscoveryOnly(t, restarted, "other")
			assertStartingAssistantTools(t, restarted, "other", "proc-starting", false)
		})
	}
}

func TestAssistantFailedStartRevokesRuntimeDiscovery(t *testing.T) {
	s, _, f, _ := privacyService(t)
	f.setSessions("other")
	refused := errors.New("runtime refused to start")
	started := 0
	setHub(s, &startingPrivacyHub{Hub: f, onStart: func(p DeviceCall) error {
		started++
		assertStartingAssistantTools(t, s, "other", "", true)
		return refused
	}})
	if _, err := s.Start(context.Background(), StartParams{MachineID: "other", Text: "Private request", Untitled: true}); !errors.Is(err, refused) {
		t.Fatalf("start error=%v", err)
	}
	if started != 1 {
		t.Fatalf("start callbacks=%d", started)
	}
	assertStartingAssistantTools(t, s, "other", "", false)
	assertStartingAssistantTools(t, s, "other", "proc-starting", false)
	s.origins.mu.Lock()
	defer s.origins.mu.Unlock()
	if len(s.origins.m) != 0 {
		t.Fatalf("failed start persisted origins=%v", s.origins.m)
	}
}

func TestTaskConversationFeishuFailureKeepsTheOriginalTask(t *testing.T) {
	needsLarkLayer(t)
	e := newTodoEnv(t, nil)
	e.f.failSendOnce = map[string]error{"server/s1": &rpc.Error{Code: assistantwire.CodeTryAgain, Message: "try again"}}
	err := e.s.startBotRun(t.Context(), resolvedTarget{isNew: true, machine: "server"}, botTarget{Kind: targetPersona, Task: true}, "om_task_request", "", "work on this task", nil, "", "", nil, nil)
	if err == nil || botcard.IsInboundNotDelivered(err) {
		t.Fatalf("retained task could start again: %v", err)
	}
	route := e.s.larkModule().Route("om_task_request", "om_task_request")
	if route.SessionID != "s1" || route.Kind != targetPersona || e.s.larkModule().Route("", "").Kind != targetMain {
		t.Fatalf("task intake lost its binding: %+v", route)
	}
	if len(e.s.todos.todos) != 1 {
		t.Fatalf("partial start created %d tasks", len(e.s.todos.todos))
	}
}

func TestTaskConversationRetainsPrivateOriginAndRedactsEveryReminderCopy(t *testing.T) {
	e := newTodoEnv(t, nil)
	setSettings(t, e.s, func(v *Settings) { v.Main = "conv1" })
	session, err := e.s.Start(t.Context(), StartParams{Task: true, Space: SpaceHealth, Text: "PRIVATE_HEALTH_REQUEST", MachineID: "server"})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := e.s.todoNow(taskapp.ConversationID(session))
	if !ok || task.Origin != session.SessionID || task.Supervision != nil {
		t.Fatalf("private task lost its source or gained a main supervisor: %+v", task)
	}
	policy := e.s.todoPolicy(t.Context(), task)
	if !policy.Redact || !policy.DenyMainRead {
		t.Fatalf("source policy lost: %+v", policy)
	}
	for _, origin := range []string{"conv1", ""} {
		legacy := task
		legacy.Agents = slices.Clone(task.Agents)
		for i := range legacy.Agents {
			legacy.Agents[i].Via = ""
		}
		legacy.Origin = origin
		if !e.s.todoPolicy(t.Context(), legacy).Redact {
			t.Fatalf("legacy origin %q lost source privacy", origin)
		}
		private, known, space := e.s.todoReminderPrivate(t.Context(), legacy, legacy.Notes)
		copy := e.s.larkReminder(t.Context(), SessionRef{}, legacy, legacy.Title, legacy.Notes, private, known, space)
		title, body, redacted := copy.Copy(t.Context())
		if !redacted || strings.Contains(title+body, legacy.Notes) {
			t.Fatal("legacy task reminder exposed private text")
		}
	}
	if (larkHost{s: e.s}).ReminderTodo(t.Context(), task.ID) != nil {
		t.Fatal("private reminder exposed task text")
	}
	title, body := e.s.reminderLarkText(t.Context(), task, time.Now(), time.Now())
	private, known, space := e.s.todoReminderPrivate(t.Context(), task, title+body)
	if !private || !known || space != SpaceHealth {
		t.Fatalf("reminder source lost: %v %v %q", private, known, space)
	}
	phoneTitle, phoneBody := e.s.reminderCopyText(t.Context(), private, space, title, body)
	copy := e.s.larkReminder(t.Context(), SessionRef{}, task, title, body, private, known, space)
	larkTitle, larkBody, redacted := copy.Copy(t.Context())
	if !redacted || strings.Contains(phoneTitle+phoneBody+larkTitle+larkBody, "PRIVATE_HEALTH_REQUEST") {
		t.Fatal("phone, channel or Feishu reminder exposed private text")
	}
}

func TestTaskConversationRespectsContextNone(t *testing.T) {
	e := newTodoEnv(t, nil)
	session, err := e.s.Start(t.Context(), StartParams{Task: true, Space: SpaceHealth, Text: "PRIVATE_TASK_REQUEST", MachineID: "server"})
	if err != nil {
		t.Fatal(err)
	}
	params := ContextParams{MachineID: session.MachineID, SessionID: session.SessionID, PrepareRecovery: true}
	if !strings.Contains(e.s.Context(t.Context(), params).Text, "PRIVATE_TASK_REQUEST") {
		t.Fatal("task fixture had no context")
	}
	e.s.trackReg.mu.Lock()
	e.s.trackReg.list = e.s.builtinTracks()
	for i := range e.s.trackReg.list {
		if e.s.trackReg.list[i].Slug == SpaceHealth {
			e.s.trackReg.list[i].Config.Context = "none"
		}
	}
	e.s.trackReg.at = time.Now()
	e.s.trackReg.mu.Unlock()
	got := e.s.Context(t.Context(), params)
	if got.Text != "" || got.Recovery != "" {
		t.Fatalf("context:none was bypassed: %+v", got)
	}
	e.s.devs = spaceDevs{fleetDevs: newFleetDevs()}
	e.s.trackReg.mu.Lock()
	e.s.trackReg.list = append(e.s.trackReg.list, trackEntry{Slug: "private-only", Kind: trackKindOrchestration, Template: trackTemplateSpace, DirName: "tracks/private-only", Config: assistantwire.TrackKindConfig{Template: trackTemplateSpace, SpacePrivacy: true}})
	e.s.trackReg.at = time.Now()
	e.s.trackReg.mu.Unlock()
	setSettings(t, e.s, func(v *Settings) { v.Main = "conv1" })
	privSess, err := e.s.Start(t.Context(), StartParams{Task: true, Space: "private-only", Text: "PRIVATE_ONLY_TITLE", MachineID: "server"})
	if err != nil {
		t.Fatal(err)
	}
	unknown := Todo{ID: taskapp.ConversationID(proto.Session{MachineID: "server", SessionID: "unknown-sess"}), Agents: []TodoAgent{{MachineID: "server", SessionID: "unknown-sess", Via: taskapp.ConversationVia}}}
	if task, ok := e.s.todoNow(taskapp.ConversationID(privSess)); !ok || driftTrackPolicyBlocked(e.s.trackPolicy(t.Context(), "private-only")) || task.Supervision != nil || strings.Contains(feedKinds(e.s, "conv1"), feedTask) || (taskConversationHost{e.s}).Supervisor(t.Context(), proto.Session{MachineID: "server", SessionID: "unknown-sess"}) != "" || e.s.todoPolicy(t.Context(), unknown) != strictPolicy {
		t.Fatalf("space_privacy or unknown source leaked to main: %+v feed=%q", task, feedKinds(e.s, "conv1"))
	}
}
