package topics

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/durablehistory"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/topicsnapshot"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type phase3NilHost struct{ Host }

// phase3Host leaves every Host method these tests do not use nil, so an unexpected read panics instead of returning
// a fabricated answer.
type phase3Host struct {
	*platformtest.FakeBase
	phase3NilHost

	auto     bool
	patterns []string
}

func newPhase3Host(t *testing.T, store platform.Store, auto bool) *phase3Host {
	t.Helper()
	base := platformtest.NewBase(t)
	base.SetStore(store)
	return &phase3Host{FakeBase: base, auto: auto}
}

func (h *phase3Host) AutoOn(context.Context) bool { return h.auto }

func (h *phase3Host) Handle(pattern string, _ http.HandlerFunc) {
	h.patterns = append(h.patterns, pattern)
}

func (h *phase3Host) Persistent(context.Context, string, string) bool { return true }

func (h *phase3Host) TodoViews(context.Context, []db.AssistantConversationTopicRow) map[string]assistantwire.ConversationTopicTodoProjection {
	return nil
}

func (h *phase3Host) PhysicalAliases(machine string) []string { return []string{machine} }

func (h *phase3Host) PhysicalSameMachine(a, b string) bool { return a == b }

type phase3GenerationStore struct {
	conversationTopicStore // nil: any call past the disabled generation boundary fails the test
	applyCalls             int
}

func (s *phase3GenerationStore) ApplyAssistantConversationTopicsAutomatic(context.Context, db.AssistantConversationTopicKey,
	int64, db.AssistantConversationTopicBoardRow, []db.AssistantConversationTopicRow, ...string) (*db.AssistantConversationTopicSnapshot, error) {
	s.applyCalls++
	return nil, nil
}

func TestAutomaticGenerationOffStopsBeforeJobsAndWrites(t *testing.T) {
	h := newPhase3Host(t, nil, false)
	c := New(h)
	if c.generationJobAllowed(false) {
		t.Fatal("automatic generation is allowed while its setting is off")
	}
	if !c.generationJobAllowed(true) {
		t.Fatal("an owner-requested refresh must remain available while automatic generation is off")
	}
	store := &phase3GenerationStore{}
	resolved := ConversationTopicResolved{
		Key:   db.AssistantConversationTopicKey{MachineID: "m", LogicalConversationID: "logical-1"},
		Store: store,
	}

	c.TurnSettled(t.Context(), "m", "session-1")
	c.scheduleConversationTopics(resolved)

	b := &c.conversationTopicWorkers
	b.Mu.Lock()
	running, timers := len(b.Running), len(b.timers)
	b.Mu.Unlock()
	if running != 0 || timers != 0 {
		t.Fatalf("automatic generation off left %d running jobs and %d timers", running, timers)
	}
	if store.applyCalls != 0 {
		t.Fatalf("automatic generation committed %d board writes while off", store.applyCalls)
	}

	c.Routes()
	const readRoute = "GET /api/v1/assistant/conversations/{id}/topics"
	for _, pattern := range h.patterns {
		if pattern == readRoute {
			return
		}
	}
	t.Fatalf("board read route was not registered while automatic generation was off: %v", h.patterns)
}

func TestAutomaticRetryWakeupDoesNotStartAGenerationJobWhileOff(t *testing.T) {
	h := newPhase3Host(t, nil, true)
	c := New(h)
	key := db.AssistantConversationTopicKey{MachineID: "m", LogicalConversationID: "logical-1"}
	jobKey := conversationTopicJobKey(key)
	b := &c.conversationTopicWorkers
	b.Running = map[string]bool{jobKey: true}
	b.Backoff = map[string]ConversationTopicBackoff{jobKey: {Failures: 1}}

	var fire func()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	b.After = func(_ time.Duration, fn func()) *time.Timer {
		fire = fn
		return timer
	}
	c.scheduleConversationTopicRetry(key, time.Second)
	if fire == nil {
		t.Fatal("automatic retry was not armed while generation was on")
	}

	h.auto = false
	b.Mu.Lock()
	delete(b.Running, jobKey) // the organization pass ended before its retry timer fired
	b.Mu.Unlock()
	fire()

	b.Mu.Lock()
	running := len(b.Running)
	b.Mu.Unlock()
	if running != 0 {
		t.Fatal("a retry wake-up started an automatic job after generation was switched off")
	}
}

type phase3SummaryStore struct {
	platform.Store // nil: the summary read is the only store method these list tests use
	rows           []db.AssistantConversationTopicSummaryRow
}

func (s *phase3SummaryStore) AssistantConversationTopicSummaries(context.Context, []string, string, []string) ([]db.AssistantConversationTopicSummaryRow, error) {
	return s.rows, nil
}

func phase3Snapshot() *db.AssistantConversationTopicSnapshot {
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	deleted := at.Add(time.Minute)
	return &db.AssistantConversationTopicSnapshot{
		Board: db.AssistantConversationTopicBoardRow{
			LogicalConversationID: "logical-1", MachineID: "m", Version: 7, Freshness: "fresh", Goal: "Ship the board", UpdatedAt: at,
		},
		Topics: []db.AssistantConversationTopicRow{
			{LogicalConversationID: "logical-1", ID: "topic-need", Title: "Answer the reviewer", Status: "needs_action", UpdatedAt: at},
			{LogicalConversationID: "logical-1", ID: "topic-done", Title: "Read the history", Status: "resolved", UpdatedAt: at},
			{LogicalConversationID: "logical-1", ID: "topic-gone", Title: "Deleted", Status: "needs_action", DeletedAt: &deleted, UpdatedAt: at},
		},
	}
}

func phase3Conversations() []proto.Session {
	return []proto.Session{
		{SessionID: "logical-1", MachineID: "m"},
		{SessionID: "logical-2", MachineID: "m"},
	}
}

func TestHistoricalTopicsRemainListedFilteredAndReadableAcrossRestart(t *testing.T) {
	snapshot := phase3Snapshot()
	store := &phase3SummaryStore{rows: []db.AssistantConversationTopicSummaryRow{{
		LogicalConversationID: "logical-1", MachineID: "m", NeedsAction: 1, Total: 2, Freshness: "fresh", Version: 7,
	}}}
	resolved := ConversationTopicResolved{
		Key:     db.AssistantConversationTopicKey{MachineID: "m", LogicalConversationID: "logical-1"},
		Logical: &db.LogicalConversation{MachineID: "m", SessionID: "session-1"},
	}

	readOnce := func() (assistantwire.ConversationTopicsRead, []proto.Session, []proto.Session) {
		t.Helper()
		h := newPhase3Host(t, store, false)
		c := New(h)
		read := c.conversationTopicsRead(t.Context(), resolved, snapshot)
		convs := phase3Conversations()
		available, err := c.AttachSummaries(t.Context(), "m", "", convs)
		if err != nil || !available {
			t.Fatalf("summary list read: available=%v err=%v", available, err)
		}
		filtered := FilterConversations(convs, FilterNeedsAction)
		return read, convs, filtered
	}

	first, listed, filtered := readOnce()
	if first.Board.Counts.Total != 2 || first.Board.Counts.NeedsAction != 1 || len(first.Board.Topics) != 2 {
		t.Fatalf("historical board read = %+v, want two live topics and one needs action", first.Board.Counts)
	}
	if listed[0].TopicSummary() == nil || listed[0].TopicSummary().NeedsAction != 1 {
		t.Fatalf("conversation list lost its stored topic summary: %+v", listed[0].TopicSummary())
	}
	if len(filtered) != 1 || filtered[0].SessionID != "logical-1" {
		t.Fatalf("needs-action filter returned %v, want logical-1 only", filtered)
	}
	fit := topicsnapshot.Fit(snapshot, string(i18n.En), 4096)
	if !strings.Contains(fit, "Answer the reviewer") || strings.Contains(fit, "Deleted") {
		t.Fatalf("historical snapshot projection = %q", fit)
	}

	second, listedAfterRestart, filteredAfterRestart := readOnce()
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("board read changed across restart:\nfirst=%+v\nsecond=%+v", first, second)
	}
	if !reflect.DeepEqual(listed, listedAfterRestart) || !reflect.DeepEqual(filtered, filteredAfterRestart) {
		t.Fatal("conversation list or needs-action filter changed across restart")
	}
}

type phase3Refusal struct {
	code string
	err  error
}

func (e *phase3Refusal) Error() string       { return e.err.Error() }
func (e *phase3Refusal) Unwrap() error       { return e.err }
func (e *phase3Refusal) RefusalCode() string { return e.code }

func TestConversationTopicHistoryNotReadyClassification(t *testing.T) {
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		ctx := i18n.With(t.Context(), lang)
		refusal := &phase3Refusal{code: "missing_generation", err: &rpc.Error{Code: "bad_request"}}
		if !conversationTopicHistoryNotReady(ctx, refusal) {
			t.Fatalf("missing_generation (%s) not classified as transient history-not-ready", lang)
		}
		localized := &rpc.Error{Code: "bad_request", Message: i18n.T(lang, "assistant-conversation_segments.missing_generation")}
		if !conversationTopicHistoryNotReady(ctx, localized) {
			t.Fatalf("localized rpc missing_generation (%s) not classified", lang)
		}
	}
	for _, err := range []error{
		durablehistory.ErrGenerationUnavailable,
		fmt.Errorf("wrapped: %w", durablehistory.ErrGenerationUnavailable),
		db.ErrConversationHistoryChanged,
		db.ErrConversationSwitchBusy,
		&rpc.Error{Code: "missing_generation", Message: "history not ready"},
	} {
		if !conversationTopicHistoryNotReady(t.Context(), err) {
			t.Fatalf("expected transient history-not-ready for %v", err)
		}
	}
	for _, err := range []error{
		nil,
		errors.New("machine offline"),
		&phase3Refusal{code: "unavailable", err: errors.New("unavailable")},
		db.ErrConversationDeleted,
		&rpc.Error{Code: "session_not_found", Message: "session not found"},
	} {
		if conversationTopicHistoryNotReady(t.Context(), err) {
			t.Fatalf("non-transient error %v misclassified as history-not-ready", err)
		}
	}
}
