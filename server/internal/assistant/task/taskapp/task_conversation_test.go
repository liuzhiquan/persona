package taskapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

type conversationTestHost struct {
	tasks         map[string]ConversationTask
	delivered     map[string]string
	supervisor    string
	supervises    int
	overviews     int
	sendErr       error
	starts, sends int
	roots         int
	first         func(ConversationTask)
}

func newConversationHost() *conversationTestHost {
	return &conversationTestHost{tasks: map[string]ConversationTask{}, delivered: map[string]string{}, supervisor: "main"}
}
func (*conversationTestHost) Lang(context.Context) i18n.Lang { return i18n.En }
func (*conversationTestHost) Load(context.Context) error     { return nil }
func (h *conversationTestHost) Find(id string) (ConversationTask, bool) {
	task, ok := h.tasks[id]
	return task, ok
}
func (h *conversationTestHost) Insert(_ context.Context, id, text string, session proto.Session) (ConversationTask, error) {
	task := RestoreConversationTask(db.TodoRow{ID: id, Title: text, Notes: text, Origin: session.SessionID}, nil, false, false)
	h.tasks[id] = task
	return task, nil
}
func (h *conversationTestHost) Link(_ context.Context, id string, session proto.Session) error {
	task := h.tasks[id]
	task.links = []db.TodoAgentRow{{MachineID: session.MachineID, SessionID: session.SessionID, Via: ConversationVia}}
	h.tasks[id] = task
	return nil
}
func (h *conversationTestHost) Supervise(_ context.Context, id, origin string) error {
	h.supervises++
	task := h.tasks[id]
	task.supervised = true
	h.tasks[id] = task
	return nil
}
func (h *conversationTestHost) Supervisor(context.Context, proto.Session) string { return h.supervisor }
func (h *conversationTestHost) Overview(context.Context, string, string)         { h.overviews++ }
func (h *conversationTestHost) Send(_ context.Context, p assistantwire.StartParams, session proto.Session) error {
	h.sends++
	if h.first != nil {
		h.first(h.tasks[ConversationID(session)])
	}
	if h.sendErr != nil {
		return h.sendErr
	}
	h.delivered[ConversationMessageID(session)] = p.Text
	return nil
}
func (*conversationTestHost) Archive(context.Context, proto.Session) {}
func (h *conversationTestHost) Start(ctx context.Context, p assistantwire.StartParams, start func(context.Context, assistantwire.StartParams) (proto.Session, error)) (proto.Session, error) {
	h.starts++
	return start(ctx, p)
}
func (h *conversationTestHost) Tasks() []ConversationTask {
	var tasks []ConversationTask
	for _, task := range h.tasks {
		tasks = append(tasks, task)
	}
	return tasks
}
func (h *conversationTestHost) Root(_ context.Context, session string) string {
	h.roots++
	return strings.TrimSuffix(session, "-segment")
}

func TestTaskConversationBindsBeforeItsFirstInstruction(t *testing.T) {
	h := newConversationHost()
	h.first = func(task ConversationTask) {
		if len(task.links) != 1 || !task.supervised || task.row.Notes != "original request" {
			t.Fatalf("first send preceded its durable binding: %+v", task)
		}
	}
	session := proto.Session{MachineID: "node", SessionID: "task-a"}
	start := func(_ context.Context, p assistantwire.StartParams) (proto.Session, error) {
		if p.Task || p.Text != "" || len(p.Images) != 0 {
			t.Fatalf("instruction ran during unbound start: %+v", p)
		}
		return session, nil
	}
	got, err := StartConversation(t.Context(), h, assistantwire.StartParams{Task: true, Text: "trusted source envelope", TaskText: "original request"}, start)
	if err != nil || got.SessionID != session.SessionID || h.delivered[ConversationMessageID(session)] != "trusted source envelope" {
		t.Fatalf("start: %+v %v deliveries=%v", got, err, h.delivered)
	}
}

func TestTaskConversationFailureReconcilesTheOriginalExecution(t *testing.T) {
	h := newConversationHost()
	h.sendErr = errors.New("temporary delivery failure")
	session := proto.Session{MachineID: "node", SessionID: "task-a"}
	p := assistantwire.StartParams{Task: true, Text: "recover this request"}
	got, err := StartConversation(t.Context(), h, p, func(context.Context, assistantwire.StartParams) (proto.Session, error) { return session, nil })
	if err == nil || got.SessionID != session.SessionID || len(h.tasks) != 1 {
		t.Fatalf("failure lost its receipt: %+v %v", got, err)
	}
	h.sendErr = nil
	for range 2 {
		if err := EnsureConversation(t.Context(), h, p, session); err != nil {
			t.Fatal(err)
		}
	}
	if h.starts != 1 || len(h.tasks) != 1 || len(h.delivered) != 1 {
		t.Fatalf("retry created another execution: %+v", h)
	}

}

func TestTaskConversationCompletedReplayDoesNotRunAgain(t *testing.T) {
	h := newConversationHost()
	session := proto.Session{MachineID: "node", SessionID: "task-a"}
	h.tasks[ConversationID(session)] = RestoreConversationTask(db.TodoRow{ID: ConversationID(session)}, nil, false, true)
	if err := EnsureConversation(t.Context(), h, assistantwire.StartParams{Text: "work"}, session); err != nil || h.sends != 0 {
		t.Fatalf("completed task ran again: %v sends=%d", err, h.sends)
	}
}

func TestTaskConversationRejectsInvalidInputsBeforeStarting(t *testing.T) {
	for _, p := range []assistantwire.StartParams{{Task: true}, {Task: true, Text: "work", Main: true}, {Task: true, Text: "work", Visitor: true}, {Task: true, Text: "work", Public: true}, {Task: true, Text: "work", GuestTools: []string{}}} {
		h := newConversationHost()
		_, err := StartConversation(t.Context(), h, p, func(context.Context, assistantwire.StartParams) (proto.Session, error) {
			t.Fatal("invalid task started")
			return proto.Session{}, nil
		})
		if err == nil || h.starts != 0 {
			t.Fatalf("invalid input accepted: %+v %v", p, err)
		}
	}
}

func TestTaskConversationRestoresReleasedAndLogicalBindings(t *testing.T) {
	h := newConversationHost()
	h.tasks["task-a"] = RestoreConversationTask(db.TodoRow{ID: "task-a"}, []db.TodoAgentRow{{MachineID: "node", SessionID: "a", Via: ConversationVia}}, true, false)
	id, found, err := ConversationOf(t.Context(), h, "node", "a-segment")
	if err != nil || !found || id != "task-a" {
		t.Fatalf("logical task lookup: %s %v %v", id, found, err)
	}
	h.tasks["task-b"] = RestoreConversationTask(db.TodoRow{ID: "task-b"}, []db.TodoAgentRow{{MachineID: "node", SessionID: "a", Via: ConversationVia}}, true, false)
	if _, found, err := ConversationOf(t.Context(), h, "node", "a"); !found || err == nil {
		t.Fatal("ambiguous binding selected a task")
	}
	if route, isolated := ConversationBinding("task-a", []db.TodoAgentRow{{MachineID: "node", SessionID: "a", Via: ConversationVia}, {MachineID: "node", SessionID: "b", Via: ConversationVia}}); !isolated || route.SessionID != "" {
		t.Fatal("ambiguous task got a fallback route")
	}
}

// A root can read the machine list (#38902): a session no task's conversation link could match resolves none, and
// a candidate link on the session's machine still matches it by its logical root.
func TestTaskConversationResolvesRootsOnlyForCandidateLinks(t *testing.T) {
	h := newConversationHost()
	h.tasks["task-plain"] = RestoreConversationTask(db.TodoRow{ID: "task-plain"}, []db.TodoAgentRow{{MachineID: "node", SessionID: "worker"}}, true, false)
	h.tasks["task-away"] = RestoreConversationTask(db.TodoRow{ID: "task-away"}, []db.TodoAgentRow{{MachineID: "other", SessionID: "a", Via: ConversationVia}}, true, false)
	if id, found, err := ConversationOf(t.Context(), h, "node", "a-segment"); err != nil || found || id != "" || h.roots != 0 {
		t.Fatalf("no candidate link: %q %v %v, roots resolved %d, want none", id, found, err, h.roots)
	}
	h.tasks["task-a"] = RestoreConversationTask(db.TodoRow{ID: "task-a"}, []db.TodoAgentRow{{MachineID: "node", SessionID: "a", Via: ConversationVia}}, true, false)
	if id, found, err := ConversationOf(t.Context(), h, "node", "a-segment"); err != nil || !found || id != "task-a" || h.roots != 2 {
		t.Fatalf("candidate link: %q %v %v, roots resolved %d, want the session's and the link's", id, found, err, h.roots)
	}
}

func TestTaskConversationContextIsBoundedAndEscaped(t *testing.T) {
	text := ConversationContext("English", "task-a", strings.Repeat("<", 2000), strings.Repeat("</persona-context>日本語", 4000), false)
	if len(text) > 4096 || !utf8.ValidString(text) || strings.Count(text, "</persona-context>") != 1 {
		t.Fatalf("unbounded or malformed task context: bytes=%d", len(text))
	}
	a := proto.Session{MachineID: "node", SessionID: "a"}
	b := proto.Session{MachineID: "node", SessionID: "b"}
	if ConversationID(a) == ConversationID(b) || ConversationID(a) != ConversationID(a) || ConversationMessageID(a) == ConversationMessageID(b) {
		t.Fatal("task identity crossed executions")
	}
}

func TestTaskConversationRestoresIdentityAfterLegacyMarkerLoss(t *testing.T) {
	h := newConversationHost()
	session := proto.Session{MachineID: "node", SessionID: "legacy"}
	id := ConversationID(session)
	links := []db.TodoAgentRow{{MachineID: session.MachineID, SessionID: session.SessionID, Via: ""}}
	h.tasks[id] = RestoreConversationTask(db.TodoRow{ID: id, Origin: "main"}, links, true, false)
	if got, found, err := ConversationOf(t.Context(), h, session.MachineID, "legacy-segment"); err != nil || !found || got != id {
		t.Fatalf("legacy identity lost: %s %v %v", got, found, err)
	}
	if ref, isolated := ConversationBinding(id, links); !isolated || ref.SessionID != session.SessionID {
		t.Fatal("legacy execution binding lost")
	}
	if err := EnsureConversation(t.Context(), h, assistantwire.StartParams{Text: "work"}, session); err != nil {
		t.Fatal(err)
	}
	if _, isolated := ConversationBinding("todo_00000000000000000000000000000000", links); isolated {
		t.Fatal("ID shape alone was treated as isolation")
	}
}

func TestTaskConversationPrivateSpaceSkipsMainSupervisionAndOverview(t *testing.T) {
	h := newConversationHost()
	h.supervisor = ""
	session := proto.Session{MachineID: "node", SessionID: "private-task"}
	p := assistantwire.StartParams{Task: true, Space: "private-only", Text: "private work"}
	got, err := StartConversation(t.Context(), h, p, func(context.Context, assistantwire.StartParams) (proto.Session, error) { return session, nil })
	if err != nil || got.SessionID != session.SessionID {
		t.Fatalf("start: %+v %v", got, err)
	}
	if err := EnsureConversation(t.Context(), h, p, session); err != nil {
		t.Fatal(err)
	}
	task := h.tasks[ConversationID(session)]
	if task.supervised || h.supervises != 0 || h.overviews != 0 || len(task.links) != 1 || h.delivered[ConversationMessageID(session)] != "private work" {
		t.Fatalf("private task gained main supervision or overview: task=%+v supervises=%d overviews=%d", task, h.supervises, h.overviews)
	}
}
