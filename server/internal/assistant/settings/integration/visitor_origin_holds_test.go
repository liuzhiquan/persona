package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// originHoldHub is the visitor world's hub whose computers answer the start of a new conversation as the test says
// before anything is made of it (visitorHub's own answer comes once its node lists the session).
type originHoldHub struct {
	*visitorHub
	hmu    sync.Mutex
	answer func(id string) error // by the id the start asks for; nil, or a nil error: started as usual
}

func (h *originHoldHub) DeviceCall(ctx context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	var p struct {
		New     string  `json:"new_session_id"`
		Session *string `json:"session_id"`
	}
	_ = json.Unmarshal(call.Params, &p)
	h.hmu.Lock()
	answer := h.answer
	h.hmu.Unlock()
	if call.Method == assistant.DeviceAssistantSend && p.Session == nil && answer != nil {
		if err := answer(p.New); err != nil {
			return nil, err
		}
	}
	return h.visitorHub.DeviceCall(ctx, call)
}

func (h *originHoldHub) answers(answer func(id string) error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.answer = answer
}

// heldOrigin is what the origin book (the assistant.origins setting) says of one conversation.
type heldOrigin struct {
	Origin  string `json:"origin"`
	By      string `json:"by"`
	Visitor bool   `json:"visitor"`
	DM      string `json:"dm"`
}

// originHoldWorld is the visitor world over originHoldHub, with the book as it is saved.
type originHoldWorld struct {
	*visitorWorld
	hub *originHoldHub
}

func newOriginHoldWorld(t *testing.T) *originHoldWorld {
	w := newVisitorWorld(t)
	h := &originHoldHub{visitorHub: w.hub}
	w.bus = h
	w.restart(w.db)
	return &originHoldWorld{visitorWorld: w, hub: h}
}

func (w *originHoldWorld) origins() map[string]heldOrigin {
	w.t.Helper()
	var m map[string]heldOrigin
	_, err := w.db.Setting(w.t.Context(), "assistant.origins", &m)
	must(w.t, err)
	return m
}

// added are the conversations the book notes now and did not in before.
func (w *originHoldWorld) added(before map[string]heldOrigin) []string {
	w.t.Helper()
	var ids []string
	for id := range w.origins() {
		if _, had := before[id]; !had {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// opens is the start of a conversation the visitor's full session opens (conversation_new), under id when given.
func (w *originHoldWorld) opens(id string) (proto.Session, error) {
	return w.s.Start(w.t.Context(), assistant.StartParams{Text: "look into it", MachineID: "server", NewSessionID: id,
		Origin: assistant.OriginSpawned, OriginRef: w.full, Visitor: true, DMVisitor: w.full})
}

var errNodeRefused = &rpc.Error{Code: devicewire.CodeMachineOffline, Message: "the computer is offline"}

// A visitor's start that is known not to have reached its computer leaves nothing in the origin book, however often
// it is tried again (#38468): the note written before the computer is asked goes with the start.
func TestVisitorStartNeverSentLeavesNoOrigin(t *testing.T) {
	w := newOriginHoldWorld(t)
	before := w.origins()
	for name, tc := range map[string]struct {
		refuse error                        // the computer's answer; nil: the start fails before it is asked
		params func(*assistant.StartParams) // what makes the start fail before its computer is asked
	}{
		"the computer is offline":       {refuse: errNodeRefused},
		"the request was never written": {refuse: rpc.NotSent(errors.New("refused before the request was written"))},
		"refused before the computer":   {params: func(p *assistant.StartParams) { p.Space = "no-such-space" }},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			w.hub.answers(func(string) error { asked++; return tc.refuse })
			for range 3 {
				p := assistant.StartParams{Text: "look into it", MachineID: "server", Origin: assistant.OriginSpawned, OriginRef: w.full,
					Visitor: true, DMVisitor: w.full}
				if tc.params != nil {
					tc.params(&p)
				}
				if sess, err := w.s.Start(t.Context(), p); err == nil {
					t.Fatalf("the start was answered: %+v", sess)
				}
			}
			if (asked > 0) != (tc.refuse != nil) {
				t.Fatalf("the computer was asked %d times", asked)
			}
			if left := w.added(before); len(left) != 0 {
				t.Fatalf("three starts never sent left %d origins behind: %v", len(left), left)
			}
		})
	}
	// The same visitor starts one as usual afterwards: it is noted theirs.
	w.hub.answers(nil)
	sess, err := w.opens("")
	must(t, err)
	if o := w.origins()[sess.SessionID]; o.DM != w.full || !o.Visitor || o.By != "start" || !slices.Equal(w.added(before), []string{sess.SessionID}) {
		t.Fatalf("the started conversation's origin: %+v; added %v", o, w.added(before))
	}
	w.on("the conversation started afterwards", sess.SessionID, true).CheckClosed(t, w.ext)
}

// A start whose outcome cannot be told (its answer lost, timed out, or an error that says nothing of the request)
// may have made the conversation: its note stays, the visitor's, also over a restart.
func TestVisitorStartOfUnknownOutcomeKeepsItsOrigin(t *testing.T) {
	w := newOriginHoldWorld(t)
	for name, lost := range map[string]error{
		"its outcome is unknown": &rpc.Error{Code: proto.CodeStartOutcomeUnknown, Message: "the start may have run"},
		"it timed out":           context.DeadlineExceeded,
		"the connection closed":  rpc.ErrClosed,
		"an error of the node's": errors.New("the node failed"),
	} {
		t.Run(name, func(t *testing.T) {
			before, asked := w.origins(), ""
			w.hub.answers(func(id string) error { asked = id; return lost })
			if sess, err := w.opens(""); err == nil {
				t.Fatalf("the start was answered: %+v", sess)
			}
			if got := w.added(before); asked == "" || !slices.Equal(got, []string{asked}) {
				t.Fatalf("origins added: %v, want the one asked for (%q)", got, asked)
			}
			w.restart(w.db)
			if o := w.origins()[asked]; o.DM != w.full || !o.Visitor || o.By != "start" || o.Origin != assistant.OriginSpawned {
				t.Fatalf("its origin: %+v, want the visitor's", o)
			}
			w.on("the conversation that may have started", asked, true).CheckClosed(t, w.ext)
		})
	}
}

// A start under an id the book already notes (the visitor's full session, started again under its own id) did not
// write that note: a refusal leaves it as it was.
func TestVisitorStartRefusedKeepsAnEarlierOrigin(t *testing.T) {
	w := newOriginHoldWorld(t)
	before := w.origins()
	w.hub.answers(func(string) error { return errNodeRefused })
	if sess, err := w.s.Start(t.Context(), assistant.StartParams{Text: "hi again", MachineID: "server", NewSessionID: w.full,
		Origin: assistant.OriginChannel, OriginRef: "larkx", Visitor: true, DMVisitor: w.full}); err == nil {
		t.Fatalf("the start was answered: %+v", sess)
	}
	if _, err := w.opens(w.child); err == nil { // and under the id of a conversation it opened before
		t.Fatal("the start was answered")
	}
	if after := w.origins(); !maps.Equal(after, before) || after[w.full].DM != w.full || after[w.child].DM != w.full {
		t.Fatalf("the book changed:\n%v\nwas\n%v", after, before)
	}
}

// Two starts of one id at once (a retry while the first try is with its computer): the one refused leaves the note
// to the one still under way, whose conversation is the visitor's from its first callback; refused both, it goes.
func TestVisitorStartRefusedLeavesTheOriginToAStartUnderWay(t *testing.T) {
	for name, firstAnswer := range map[string]error{"the first one starts": nil, "the first one is refused too": errNodeRefused} {
		t.Run(name, func(t *testing.T) {
			w := newOriginHoldWorld(t)
			before := w.origins()
			const id = "0f0e0d0c-0b0a-4908-8706-050403020100"
			with, answer := make(chan struct{}), make(chan struct{})
			var once sync.Once
			w.hub.answers(func(string) error {
				first := false
				once.Do(func() { first = true })
				if !first {
					return errNodeRefused
				}
				close(with) // the first start is with its computer
				<-answer
				return firstAnswer
			})
			type started struct {
				sess proto.Session
				err  error
			}
			first := make(chan started, 1)
			go func() {
				sess, err := w.opens(id)
				first <- started{sess, err}
			}()
			<-with
			if sess, err := w.opens(id); err == nil {
				t.Fatalf("the second start was answered: %+v", sess)
			}
			if o := w.origins()[id]; o.DM != w.full || !o.Visitor {
				t.Fatalf("while the first start is under way its origin is %+v, want the visitor's", o)
			}
			close(answer)
			got := <-first
			if (got.err == nil) != (firstAnswer == nil) {
				t.Fatalf("the first start: %+v, %v", got.sess, got.err)
			}
			added := w.added(before)
			if firstAnswer != nil {
				if len(added) != 0 {
					t.Fatalf("both refused, and the book keeps %v", added)
				}
				return
			}
			if o := w.origins()[id]; got.sess.SessionID != id || !slices.Equal(added, []string{id}) || o.DM != w.full || !o.Visitor {
				t.Fatalf("started %q, added %v, origin %+v", got.sess.SessionID, added, o)
			}
			w.on("the first start's conversation", id, true).CheckClosed(t, w.ext)
		})
	}
}

// The note that cannot be taken out of the saved book stays (what is saved is what holds), the start still fails
// with its own refusal, and the book is read again: a later start never sent takes its own note back as usual.
func TestVisitorStartNeverSentWhileTheBookCannotBeSaved(t *testing.T) {
	w := newOriginHoldWorld(t)
	store := &toggled{DB: w.db, keys: []string{"assistant.origins"}}
	w.restart(store)
	before, asked := w.origins(), ""
	w.hub.answers(func(id string) error {
		asked = id
		store.unsaved.Store(true) // noted and saved before its computer was asked; from here the book cannot be saved
		return errNodeRefused
	})
	_, err := w.opens("")
	if re := (*rpc.Error)(nil); !errors.As(err, &re) || re.Code != devicewire.CodeMachineOffline {
		t.Fatalf("the start failed with %v, want the computer's refusal", err)
	}
	if got := w.added(before); asked == "" || !slices.Equal(got, []string{asked}) {
		t.Fatalf("the saved book adds %v, want the note that could not be taken out (%q)", got, asked)
	}
	store.unsaved.Store(false)
	w.hub.answers(func(string) error { return errNodeRefused })
	if _, err := w.opens(""); err == nil {
		t.Fatal("the start was answered")
	}
	if got := w.added(before); !slices.Equal(got, []string{asked}) {
		t.Fatalf("after a later start never sent the saved book adds %v, want only %q", got, asked)
	}
	if o := w.origins()[asked]; o.DM != w.full || !o.Visitor {
		t.Fatalf("the note read back: %+v", o)
	}
}
