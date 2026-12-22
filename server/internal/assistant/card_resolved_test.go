//go:build !assistant_shard || assistant_cards_views

package assistant

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestAFailedStartsPushLeavesOnceTheTaskStartsAgain(t *testing.T) {
	e := newTodoEnv(t, nil)
	id := e.create("Rebuild the index").ID
	mustDo(t, e.s.failTodo(t.Context(), id, "did not start"))
	before := len(e.f.pushed())
	e.s.notifyTaskFailed(t.Context(), Todo{ID: id, Title: "Rebuild the index", Origin: "conv9"}, "box", "did not start")
	if pushes := e.f.pushed(); len(pushes) != before+1 || pushes[before].CardID != taskFailedCardID(id) {
		t.Fatalf("the failed start's push does not stand for its card: %+v", pushes[before:])
	}
	if toldResolved(e.f, taskFailedCardID(id)) {
		t.Fatal("the card was over before the task started again")
	}
	if _, _, ok, err := e.s.reopenFailedTodo(t.Context(), id); err != nil || !ok {
		t.Fatalf("retry: %v %v", ok, err)
	}
	if !toldResolved(e.f, taskFailedCardID(id)) {
		t.Fatal("the failed start's card was not over once the task started again")
	}
}
func TestADecisionsCardIsOverTheOneWay(t *testing.T) {
	e := newTodoEnv(t, nil)
	e.s.todoPushOver("t1")
	if !toldResolved(e.f, assistantwire.TodoAskCardID("t1")) {
		t.Fatal("the decision's card was not said to be over")
	}
	e.s.todoPushOver("")
	if toldResolved(e.f, assistantwire.TodoAskCardID("")) || taskFailedCardID("") != "" {
		t.Fatal("a card without a to-do was said to be over or named a card")
	}
}

// Resolving a card forgets its settled ledger tombstone so a retry counts as a new push.
func TestResolvingACardForgetsItsLedgerTombstone(t *testing.T) {
	e, id := newTodoEnv(t, nil), taskFailedCardID("todo-retry")
	for want, n := 1, 1; want <= 2; want++ {
		e.s.noteCardOwnerResult(t.Context(), cardTaskFailed, "owner-a", "card:"+id, assistantwire.NotifyResult{OK: true, Devices: &n})
		if got := cardsToday(t, e.s)[cardTaskFailed].N; got != want {
			t.Fatalf("settlement %d = %d, want %d", want, got, want)
		}
		e.s.resolveCard(id)
	}
}
