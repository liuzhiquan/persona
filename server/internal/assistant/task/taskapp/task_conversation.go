package taskapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistant/startops"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// ConversationVia marks the existing task/session link. Released links retain the task's identity.
const ConversationVia = "task-conversation"

// ConversationTask is a detached read of the existing task and its execution links.
type ConversationTask struct {
	row        db.TodoRow
	links      []db.TodoAgentRow
	supervised bool
	closed     bool
}

// RestoreConversationTask reads a task without taking ownership of the manager's mutable state.
func RestoreConversationTask(row db.TodoRow, links []db.TodoAgentRow, supervised, closed bool) ConversationTask {
	return ConversationTask{row: row, links: links, supervised: supervised, closed: closed}
}

// ConversationHost supplies the existing manager operations. It owns persistence, permissions and memory selection.
type ConversationHost interface {
	Lang(context.Context) i18n.Lang
	Load(context.Context) error
	Find(string) (ConversationTask, bool)
	Insert(context.Context, string, string, proto.Session) (ConversationTask, error)
	Supervisor(context.Context, proto.Session) string
	Link(context.Context, string, proto.Session) error
	Supervise(context.Context, string, string) error
	Overview(context.Context, string, string)
	Send(context.Context, assistantwire.StartParams, proto.Session) error
	Archive(context.Context, proto.Session)
	Start(context.Context, assistantwire.StartParams, func(context.Context, assistantwire.StartParams) (proto.Session, error)) (proto.Session, error)
	Tasks() []ConversationTask
	Root(context.Context, string) string
}

// ConversationID is deterministic for the original execution, including reconciliation after a restart.
func ConversationID(session proto.Session) string {
	sum := sha256.Sum256([]byte(session.MachineID + "\x00" + session.SessionID))
	return "todo_" + hex.EncodeToString(sum[:16])
}

// ConversationMessageID reuses the node's existing send-once deduplication.
func ConversationMessageID(session proto.Session) string {
	return "task-first:" + ConversationID(session)
}

// ConversationFailure retains the original execution receipt when task setup or first delivery is uncertain.
func ConversationFailure(lang i18n.Lang, session proto.Session, err error) startops.Outcome {
	status, body := startops.CaptureResponse(lang, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"session": session, "task_id": ConversationID(session), "error": i18n.Localize(err, lang)})
	})
	return startops.Unknown(status, body)
}

// StartConversation creates an empty execution, binds its task, and only then delivers the instruction.
func StartConversation(ctx context.Context, h ConversationHost, p assistantwire.StartParams, start func(context.Context, assistantwire.StartParams) (proto.Session, error)) (proto.Session, error) {
	if p.Main || p.GuestTools != nil || p.Visitor || p.Public || strings.TrimSpace(p.Text) == "" {
		return proto.Session{}, &rpc.Error{Code: assistantwire.CodeBadRequest, Message: i18n.Err("assistant-task_conversation.invalid_input").Error()}
	}
	if err := h.Load(ctx); err != nil {
		return proto.Session{}, err
	}
	initial := p
	p.Task, p.Text, p.Images = false, "", nil
	session, err := h.Start(ctx, p, start)
	if err != nil {
		return session, err
	}
	if err := EnsureConversation(ctx, h, initial, session); err != nil {
		if _, exists := h.Find(ConversationID(session)); !exists {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			h.Archive(cleanup, session)
			cancel()
		}
		return session, fmt.Errorf("%s: %w", i18n.T(h.Lang(ctx), "assistant-task_conversation.start_location", i18n.Args{"task": ConversationID(session), "session": session.SessionID}), err)
	}
	return session, nil
}

// EnsureConversation reconciles a completed node start without creating another execution or another delivery identity.
func EnsureConversation(ctx context.Context, h ConversationHost, p assistantwire.StartParams, session proto.Session) error {
	if session.MachineID == "" || session.SessionID == "" {
		return i18n.Err("assistant-task_conversation.missing_execution")
	}
	if err := h.Load(ctx); err != nil {
		return err
	}
	id := ConversationID(session)
	task, exists := h.Find(id)
	if !exists {
		request := p.TaskText
		if request == "" {
			request = p.Text
		}
		var err error
		task, err = h.Insert(ctx, id, request, session)
		if err != nil {
			return err
		}
	}
	if task.closed {
		return nil
	}
	linked := false
	for _, link := range task.links {
		if conversationLink(task.row.ID, link) && link.MachineID == session.MachineID && link.SessionID == session.SessionID && link.DismissedAt == nil {
			linked = true
		}
	}
	if !linked {
		if len(task.links) != 0 {
			return i18n.Err("assistant-task_conversation.different_binding")
		}
		if err := h.Link(ctx, id, session); err != nil {
			return err
		}
	}
	supervisor := h.Supervisor(ctx, session)
	if supervisor != "" && !task.supervised {
		if err := h.Supervise(ctx, id, supervisor); err != nil {
			return err
		}
	}
	if !exists && supervisor != "" {
		h.Overview(ctx, id, supervisor)
	}
	return h.Send(ctx, p, session)
}

// ConversationBinding returns the original execution even when its worker link has been released.
func ConversationBinding(id string, links []db.TodoAgentRow) (assistantwire.SessionRef, bool) {
	var binding assistantwire.SessionRef
	isolated := false
	for _, link := range links {
		if !conversationLink(id, link) {
			continue
		}
		isolated = true
		candidate := assistantwire.SessionRef{MachineID: link.MachineID, SessionID: link.SessionID}
		if binding.SessionID != "" && binding != candidate {
			return assistantwire.SessionRef{}, true
		}
		binding = candidate
	}
	return binding, isolated
}

// ConversationOf recognizes all physical segments of the task's logical conversation, without consulting global history.
// The session's root is resolved only once a task's conversation link could match: most links are no conversation's,
// and resolving a root can read the machine list (#38902).
func ConversationOf(ctx context.Context, h ConversationHost, machine, session string) (string, bool, error) {
	if err := h.Load(ctx); err != nil {
		return "", false, err
	}
	root, rooted := "", false
	matched := ""
	for _, task := range h.Tasks() {
		for _, link := range task.links {
			if !conversationLink(task.row.ID, link) || machine != "" && link.MachineID != machine {
				continue
			}
			if !rooted {
				root, rooted = h.Root(ctx, session), true
			}
			if h.Root(ctx, link.SessionID) != root {
				continue
			}
			if matched != "" && matched != task.row.ID {
				return "", true, i18n.Err("assistant-task_conversation.ambiguous_binding")
			}
			matched = task.row.ID
		}
	}
	return matched, matched != "", nil
}

func boundConversationText(text string, bytes int) string {
	text = prompts.ContextBody(text)
	if len(text) <= bytes {
		return text
	}
	text = text[:bytes]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}

// ConversationContext is the task's boundConversationText starting request. Shared memory is added by the manager's existing selector.
func ConversationContext(language, id, title, notes string, closed bool) string {
	state := "open"
	if closed {
		state = "closed"
	}
	return prompts.RenderTaskConversationContext(language, id, boundConversationText(title, 512), boundConversationText(notes, 2048), state)
}

// conversationLink restores older links whose membership update erased the marker.
// Exact deterministic identity is required; a task ID's shape alone is insufficient.
func conversationLink(id string, link db.TodoAgentRow) bool {
	return link.Via == ConversationVia || id == ConversationID(proto.Session{MachineID: link.MachineID, SessionID: link.SessionID})
}
