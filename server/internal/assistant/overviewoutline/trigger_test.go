package overviewoutline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/agentref/agentrefadapt"
	"github.com/nwverse/persona/server/internal/aiwire"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	kitoutcome "github.com/nwverse/persona/server/internal/domainkit/outcome"
	"github.com/nwverse/persona/server/internal/proto"
)

// memStore is the outline's store in memory, with the database's guard on automatic writes (UpdateOutlineNodeAuto
// refuses a node the owner added or edited).
type memStore struct {
	platform.Store // the rest of the assistant's store: not used
	mu             sync.Mutex
	rows           []db.OutlineNodeRow
	prompts        map[string]db.OutlinePromptConfigRow
}

func (m *memStore) ListOutlineNodes(_ context.Context, direction *string) ([]db.OutlineNodeRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.OutlineNodeRow
	for _, r := range m.rows {
		if direction == nil || r.DirectionID == *direction {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memStore) GetOutlineNode(_ context.Context, id string) (db.OutlineNodeRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.ID == id {
			return r, nil
		}
	}
	return db.OutlineNodeRow{}, db.ErrOutlineNodeNotFound
}

func (m *memStore) GetOutlineNodeBySourceKey(context.Context, string, string) (db.OutlineNodeRow, bool, error) {
	return db.OutlineNodeRow{}, false, errors.New("not used")
}

func (m *memStore) InsertOutlineNode(_ context.Context, r db.OutlineNodeRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = append(m.rows, r)
	return nil
}

func (m *memStore) EditOutlineNode(context.Context, string, func(*db.OutlineNodeRow) error) (db.OutlineNodeRow, error) {
	return db.OutlineNodeRow{}, errors.New("not used")
}

func (m *memStore) UpdateOutlineNodeAuto(_ context.Context, r db.OutlineNodeRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, cur := range m.rows {
		if cur.ID == r.ID {
			if cur.UserAdded || cur.UserLocked {
				return db.ErrOutlineNodeProtected
			}
			m.rows[i] = r
			return nil
		}
	}
	return db.ErrOutlineNodeNotFound
}

func (m *memStore) SetOutlineSubtreeCleared(context.Context, string, *time.Time, time.Time) (int64, error) {
	return 0, errors.New("not used")
}

func (m *memStore) ClearReadOutlineNodes(context.Context, *string, time.Time) (int64, error) {
	return 0, errors.New("not used")
}

func (m *memStore) GetOutlinePromptConfig(_ context.Context, scope string) (db.OutlinePromptConfigRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.prompts[scope]
	return r, ok, nil
}

func (m *memStore) PutOutlinePromptConfig(context.Context, db.OutlinePromptConfigRow) error {
	return errors.New("not used")
}

func (m *memStore) DeleteOutlinePromptConfig(context.Context, string) error {
	return errors.New("not used")
}

func (m *memStore) byKey(key string) (db.OutlineNodeRow, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.SourceKey == key {
			return r, true
		}
	}
	return db.OutlineNodeRow{}, false
}

// fakeBase is the platform the trigger reads: its store, its log and the time zone.
type fakeBase struct {
	platform.Base
	st   *memStore
	mu   sync.Mutex
	logs []string
}

func (b *fakeBase) Store() platform.Store { return b.st }

func (b *fakeBase) Location(context.Context) *time.Location { return time.UTC }

func (b *fakeBase) Logf(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.logs = append(b.logs, fmt.Sprintf(format, args...))
}

func (b *fakeBase) logged() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.logs)
}

// fakeModel answers with candidates and keeps what it was asked.
type fakeModel struct {
	mu      sync.Mutex
	systems []string
	users   []string
	answer  func(user string) ([]assistantwire.OutlineCandidate, error)
}

func (m *fakeModel) JSONMax(_ context.Context, system, user string, _ int, out any) error {
	m.mu.Lock()
	m.systems, m.users = append(m.systems, system), append(m.users, user)
	answer := m.answer
	m.mu.Unlock()
	var cands []assistantwire.OutlineCandidate
	if answer != nil {
		var err error
		if cands, err = answer(user); err != nil {
			return err
		}
	}
	b, _ := json.Marshal(map[string]any{"candidates": cands})
	return json.Unmarshal(b, out)
}

func (m *fakeModel) calls() ([]string, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.systems), slices.Clone(m.users)
}

type rig struct {
	t     *testing.T
	base  *fakeBase
	model *fakeModel
	trig  *Trigger
	mu    sync.Mutex
	turns map[string][2]string // session → owner message, reply
	reads int
	gate  chan struct{} // when set, a turn read waits for it
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, base: &fakeBase{st: &memStore{prompts: map[string]db.OutlinePromptConfigRow{}}}, model: &fakeModel{},
		turns: map[string][2]string{}}
	now := time.Date(2026, 12, 22, 9, 30, 0, 0, time.UTC)
	r.trig = newTrigger(r.base, func() time.Time { return now }, func(context.Context) string { return "en" },
		func(context.Context) map[string]string { return map[string]string{"dir-a": "Example direction A"} },
		func(_ context.Context, id string) bool { return id == "main-sid" },
		func(_ context.Context, id string) bool { return id == "dir-a" },
		func() JSONModel { return r.model }).WithIDs(agentrefadapt.Wire)
	r.trig.readTurn = func(_ context.Context, _, sid string) (string, string, []proto.Item, error) {
		r.mu.Lock()
		r.reads++
		gate := r.gate
		turn, ok := r.turns[sid]
		r.mu.Unlock()
		if gate != nil {
			<-gate
		}
		if !ok {
			return "", "", nil, errors.New("no such turn")
		}
		return turn[0], turn[1], []proto.Item{{ID: "item-ask-" + sid, Role: "user"}, {ID: "item-reply-" + sid, Role: "assistant"}}, nil
	}
	t.Cleanup(r.trig.Wait)
	return r
}

func (r *rig) say(sid, ask, answer string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.turns[sid] = [2]string{ask, answer}
}

func (r *rig) settle(sid string) {
	r.t.Helper()
	agent, f := kitoutcome.Unpack(agentrefadapt.FromWire(assistantwire.SessionRef{MachineID: "machine-1", SessionID: sid}))
	if f != nil {
		r.t.Fatalf("ref: %v", f)
	}
	r.trig.TurnSettled(context.Background(), agent)
}

func (r *rig) readCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads
}

// Only the main conversation and the directions' leader conversations feed the outline; a task's Agent does not.
func TestTriggerReadsOnlyTheMainAndDirectionConversations(t *testing.T) {
	r := newRig(t)
	r.say("worker-sid", "q", "a")
	r.settle("worker-sid")
	r.trig.Wait()
	if n := r.readCount(); n != 0 {
		t.Fatalf("other conversations were read %d times", n)
	}
	r.say("main-sid", "Is the login timeout the proxy?", "No: the proxy adds 20 ms.")
	r.model.answer = func(string) ([]assistantwire.OutlineCandidate, error) {
		return []assistantwire.OutlineCandidate{{SourceKey: "login-proxy", Group: "Login timeout", Title: "Login timeout: proxy ruled out",
			Status: assistantwire.OutlineStatusConcluded}}, nil
	}
	r.settle("main-sid")
	r.trig.Wait()
	n, ok := r.base.st.byKey("item:login-proxy")
	if !ok || n.DirectionID != "" || n.SourceConversationID != "main-sid" || n.UserAdded || n.UserLocked {
		t.Fatalf("main conversation's item = %+v (found %t)", n, ok)
	}
	if g, ok := r.base.st.byKey("group:login timeout"); !ok || n.ParentID != g.ID {
		t.Fatalf("item not filed under its group: %+v", g)
	}
}

// Turns that settle while a run is at work, or before the interval has passed, become one more run with the latest
// turn; the same turn settling again is not asked about twice. It runs in a synctest bubble: the interval passes on
// the bubble's clock, and synctest.Wait sees the first run blocked on its read.
func TestTriggerCoalescesThrottlesAndSkipsTheSameTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.trig.minInterval = 2 * time.Minute
		r.say("dir-a", "first question", "first answer")
		r.gate = make(chan struct{})
		r.settle("dir-a")
		synctest.Wait()
		if r.readCount() != 1 {
			t.Fatal("the first run never read its turn")
		}
		// The first run waits on its read: three more turns settle meanwhile.
		for _, text := range []string{"second", "third", "fourth"} {
			r.say("dir-a", text+" question", text+" answer")
			r.settle("dir-a")
		}
		start := time.Now()
		close(r.gate)
		r.trig.Wait()
		if elapsed := time.Since(start); elapsed < 2*time.Minute {
			t.Fatalf("the coalesced run did not wait for the interval (%v)", elapsed)
		}
		_, users := r.model.calls()
		if len(users) != 2 || !strings.Contains(users[0], "first question") || !strings.Contains(users[1], "fourth question") {
			t.Fatalf("model calls = %d: %q", len(users), users)
		}
		// The same turn settles again: it waits out the interval, is read, but is not asked about.
		start = time.Now()
		r.settle("dir-a")
		r.trig.Wait()
		if elapsed := time.Since(start); elapsed < 2*time.Minute || r.readCount() != 3 {
			t.Fatalf("the repeated turn: waited %v, %d reads", elapsed, r.readCount())
		}
		if _, users = r.model.calls(); len(users) != 2 {
			t.Fatalf("the same turn was asked about again: %d calls", len(users))
		}
	})
}

// The extractor's prompt is the built-in rules with the owner's global rules and the direction's own; its input is
// the outline as it stands, locked items shown without a key, and the turn with its anchor.
func TestTriggerPromptMergesGlobalAndDirectionRules(t *testing.T) {
	r := newRig(t)
	at := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	r.base.st.prompts["global"] = db.OutlinePromptConfigRow{Scope: "global", CustomInstructions: "Name the service first.", RequireExplicitSubject: true, UpdatedAt: at}
	r.base.st.prompts["dir-a"] = db.OutlinePromptConfigRow{Scope: "dir-a", CustomInstructions: "Group by release.", RequireExplicitSubject: true, UpdatedAt: at}
	r.base.st.rows = []db.OutlineNodeRow{
		{ID: "g1", DirectionID: "dir-a", Kind: "group", SourceKind: "chat", Title: "Release 3", Status: "in_progress", SourceKey: "group:release 3", Revision: 1},
		{ID: "n1", DirectionID: "dir-a", ParentID: "g1", Kind: "question", SourceKind: "chat", Title: "Release 3: notes drafted", Status: "in_progress", SourceKey: "item:notes", Revision: 1},
		{ID: "n2", DirectionID: "dir-a", ParentID: "g1", Kind: "question", SourceKind: "chat", Title: "Owner's own line", Status: "concluded", Revision: 1, UserAdded: true, UserLocked: true},
	}
	r.say("dir-a", "Are the release notes done?", "Yes, published.")
	r.settle("dir-a")
	r.trig.Wait()
	systems, users := r.model.calls()
	if len(systems) != 1 {
		t.Fatalf("model calls = %d", len(systems))
	}
	sys := systems[0]
	global, own := strings.Index(sys, "Name the service first."), strings.Index(sys, "Group by release.")
	if global < 0 || own < global || !strings.Contains(sys, `"Example direction A"`) || !strings.Contains(sys, "names its own subject") {
		t.Fatalf("system prompt:\n%s", sys)
	}
	var in struct {
		Outline []extractItem `json:"outline"`
		Turn    struct {
			ConversationID string `json:"conversation_id"`
			MessageAnchor  string `json:"source_message_anchor"`
			Owner          string `json:"owner_message"`
			Reply          string `json:"assistant_reply"`
		} `json:"new_turn"`
	}
	if err := json.Unmarshal([]byte(users[0]), &in); err != nil {
		t.Fatal(err)
	}
	if in.Turn.ConversationID != "dir-a" || in.Turn.MessageAnchor != "item-ask-dir-a" || in.Turn.Owner != "Are the release notes done?" || in.Turn.Reply != "Yes, published." {
		t.Fatalf("turn = %+v", in.Turn)
	}
	got := map[string]extractItem{}
	for _, it := range in.Outline {
		got[it.Title] = it
	}
	if it := got["Release 3: notes drafted"]; it.SourceKey != "notes" || it.Group != "Release 3" || it.Locked {
		t.Fatalf("automatic item shown as %+v", it)
	}
	if it := got["Owner's own line"]; !it.Locked || it.SourceKey != "" {
		t.Fatalf("owner's item shown as %+v", it)
	}
}

// Whatever the model answers, a node the owner added or edited is never changed or removed: a candidate aimed at one
// is dropped, invalid candidates are dropped, and nothing is ever deleted.
func TestTriggerNeverTouchesOwnerNodes(t *testing.T) {
	r := newRig(t)
	owner := []db.OutlineNodeRow{
		{ID: "own-added", DirectionID: "dir-a", Kind: "question", SourceKind: "chat", Title: "Added by hand", Status: "concluded", Revision: 1, UserAdded: true, UserLocked: true},
		{ID: "own-edited", DirectionID: "dir-a", Kind: "question", SourceKind: "chat", Title: "Owner's wording", Status: "in_progress", SourceKey: "item:edited", Revision: 1, UserLocked: true},
		{ID: "own-group", DirectionID: "dir-a", Kind: "group", SourceKind: "chat", Title: "Owner's group", Status: "in_progress", SourceKey: "group:topic", Revision: 1, UserLocked: true},
	}
	r.base.st.rows = slices.Clone(owner)
	r.model.answer = func(string) ([]assistantwire.OutlineCandidate, error) {
		return []assistantwire.OutlineCandidate{
			{SourceKey: "edited", Group: "Topic", Title: "Overwritten by the model", Status: assistantwire.OutlineStatusConcluded},
			{SourceKey: "fresh", Group: "Topic", Title: "Topic: a new conclusion", Status: assistantwire.OutlineStatusConcluded},
			{SourceKey: "bad-status", Title: "x", Status: "done"},
			{SourceKey: "bad-kind", Title: "x", Kind: assistantwire.OutlineKindGroup, Status: assistantwire.OutlineStatusConcluded},
			{SourceKey: "", Title: "no key", Status: assistantwire.OutlineStatusConcluded},
			{SourceKey: "fresh", Title: "Duplicate key", Status: assistantwire.OutlineStatusConcluded},
		}, nil
	}
	r.say("dir-a", "q", "a")
	r.settle("dir-a")
	r.trig.Wait()
	for _, want := range owner {
		got, err := r.base.st.GetOutlineNode(context.Background(), want.ID)
		if err != nil || got != want {
			t.Fatalf("owner node changed: %+v, want %+v (%v)", got, want, err)
		}
	}
	fresh, ok := r.base.st.byKey("item:fresh")
	if !ok || fresh.Title != "Topic: a new conclusion" || fresh.ParentID != "own-group" {
		t.Fatalf("new item = %+v (found %t): it goes into the owner's renamed group", fresh, ok)
	}
	if rows, _ := r.base.st.ListOutlineNodes(context.Background(), nil); len(rows) != len(owner)+1 {
		t.Fatalf("rows = %d, want %d", len(rows), len(owner)+1)
	}
}

// Without a model, with the use switched off, or when the model fails, the outline stays as it was and the hook
// returns; a failure is logged and the same turn is tried again later.
func TestTriggerDegradesSafely(t *testing.T) {
	r := newRig(t)
	r.trig.minInterval = 0
	r.say("dir-a", "q", "a")

	r.trig.model = func() JSONModel { return nil }
	r.settle("dir-a")
	r.trig.Wait()
	if r.readCount() != 0 {
		t.Fatal("read a turn with no model")
	}

	r.trig.model = func() JSONModel { return r.model }
	r.model.answer = func(string) ([]assistantwire.OutlineCandidate, error) { return nil, aiwire.ErrNotConfigured }
	r.settle("dir-a")
	r.trig.Wait()
	if logs := r.base.logged(); len(logs) != 0 {
		t.Fatalf("a use with no model is not an error: %q", logs)
	}

	r.model.answer = func(string) ([]assistantwire.OutlineCandidate, error) { return nil, errors.New("model unavailable") }
	r.settle("dir-a")
	r.trig.Wait()
	if logs := r.base.logged(); len(logs) != 1 || !strings.Contains(logs[0], "model unavailable") {
		t.Fatalf("logs = %q", logs)
	}
	if rows, _ := r.base.st.ListOutlineNodes(context.Background(), nil); len(rows) != 0 {
		t.Fatalf("a failed run wrote %d rows", len(rows))
	}
	// The failed turn was not marked done: once the model answers, the same turn is filed.
	r.model.answer = func(string) ([]assistantwire.OutlineCandidate, error) {
		return []assistantwire.OutlineCandidate{{SourceKey: "k", Title: "Item: concluded", Status: assistantwire.OutlineStatusConcluded}}, nil
	}
	r.settle("dir-a")
	r.trig.Wait()
	if _, ok := r.base.st.byKey("item:k"); !ok {
		t.Fatal("the retried turn was not filed")
	}
	// A turn that cannot be read is logged too.
	r.settle("main-sid")
	r.trig.Wait()
	if logs := r.base.logged(); len(logs) < 2 || !strings.Contains(logs[len(logs)-1], "no such turn") {
		t.Fatalf("logs = %q", logs)
	}
}

// The model is shown the owner's current group and subgroup titles, so it answers with them: its new items file
// under the renamed nodes, whose keys still carry the old titles, and no duplicate group appears.
func TestTriggerFilesUnderGroupsRenamedByTheOwner(t *testing.T) {
	r := newRig(t)
	r.base.st.rows = []db.OutlineNodeRow{
		{ID: "grp", DirectionID: "dir-a", Kind: "group", SourceKind: "chat", Title: "Sign-in delays", Status: "in_progress", SourceKey: "group:login timeout", Revision: 1, UserLocked: true},
		{ID: "sub", DirectionID: "dir-a", ParentID: "grp", Kind: "subgroup", SourceKind: "chat", Title: "Network checks", Status: "in_progress", SourceKey: "subgroup:login timeout/cross-check", Revision: 1, UserLocked: true},
		{ID: "q1", DirectionID: "dir-a", ParentID: "sub", Kind: "question", SourceKind: "chat", Title: "Login timeout: proxy ruled out", Status: "concluded", SourceKey: "item:q1", Revision: 1},
	}
	r.model.answer = func(user string) ([]assistantwire.OutlineCandidate, error) {
		if !strings.Contains(user, `"group":"Sign-in delays","subgroup":"Network checks"`) {
			return nil, fmt.Errorf("the model was not shown the current titles: %s", user)
		}
		return []assistantwire.OutlineCandidate{
			{SourceKey: "q2", Group: "Sign-in delays", Title: "Sign-in delays: DNS ruled out", Status: assistantwire.OutlineStatusConcluded},
			{SourceKey: "q3", Group: "Sign-in delays", Subgroup: "Network checks", Title: "Sign-in delays: TLS ruled out", Status: assistantwire.OutlineStatusConcluded},
		}, nil
	}
	r.say("dir-a", "q", "a")
	r.settle("dir-a")
	r.trig.Wait()
	if q2, ok := r.base.st.byKey("item:q2"); !ok || q2.ParentID != "grp" {
		t.Fatalf("q2 = %+v (found %t), want it under the renamed group", q2, ok)
	}
	if q3, ok := r.base.st.byKey("item:q3"); !ok || q3.ParentID != "sub" {
		t.Fatalf("q3 = %+v (found %t), want it under the renamed subgroup", q3, ok)
	}
	if rows, _ := r.base.st.ListOutlineNodes(context.Background(), nil); len(rows) != 5 {
		t.Fatalf("rows = %d, want 5 (no duplicate group or subgroup): %+v %v", len(rows), rows, r.base.logged())
	}
}
