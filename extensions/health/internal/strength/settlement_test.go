package strength

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func settleForDraft(draft Draft, command CommandID, action SettlementAction) SettlementCommand {
	return SettlementCommand{
		DraftID: draft.ID, CardID: draft.Card.ID, ConversationID: draft.Card.ConversationID,
		CommandID: command, Action: action, ExpectedRevision: draft.Revision,
		ExpectedCardVersion: draft.Card.Version, At: testNow.Add(-time.Minute), Lang: "en",
	}
}

func TestOldCardReplayAndCommandConflictRereadReceipt(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	draft := env.seedCardDraft("draft-replay")
	action := CardAction{
		CardID: draft.Card.ID, ConversationID: draft.Card.ConversationID,
		CommandID: "cmd-old-card", Action: SettleSave, Version: 7, Declared: true, Lang: "en",
	}
	first, err := env.strength.HandleCardAction(ctx, action)
	if err != nil || first.Outcome != CardOutcomeDone || first.Receipt == nil {
		t.Fatalf("first = %+v err=%v", first, err)
	}
	if len(first.Receipt.SetIDs) != 1 || first.Version != 7 {
		t.Fatalf("receipt = %+v", first.Receipt)
	}
	second, err := env.strength.HandleCardAction(ctx, action)
	if err != nil || second.Outcome != CardOutcomeDone || second.CommandID != action.CommandID {
		t.Fatalf("repeat = %+v err=%v", second, err)
	}
	if env.store.setCount() != 1 {
		t.Fatalf("sets after repeat = %d", env.store.setCount())
	}

	replayed, err := env.strength.Settle(ctx, settleForDraft(draft, action.CommandID, SettleSave))
	if err != nil || replayed.Outcome != SettlementReplayed || replayed.Receipt == nil {
		t.Fatalf("replayed = %+v err=%v", replayed, err)
	}
	conflictCommand := settleForDraft(draft, action.CommandID, SettleDiscard)
	conflict, err := env.strength.Settle(ctx, conflictCommand)
	if err != nil || conflict.Outcome != SettlementCommandConflict || conflict.Receipt == nil {
		t.Fatalf("conflict = %+v err=%v", conflict, err)
	}
	if conflict.Receipt.Action != SettleSave {
		t.Fatalf("conflict did not re-read original receipt: %+v", conflict.Receipt)
	}
	other, err := env.strength.Settle(ctx, settleForDraft(draft, "cmd-later", SettleDiscard))
	if err != nil || other.Outcome != SettlementAlreadySettled || other.Receipt == nil {
		t.Fatalf("other = %+v err=%v", other, err)
	}
	if env.store.setCount() != 1 {
		t.Fatalf("sets after conflicts = %d", env.store.setCount())
	}
	workouts, err := env.store.WorkoutsBetween(ctx, testNow.Add(-24*time.Hour), testNow.Add(time.Hour), 0)
	if err != nil || len(workouts) != 1 {
		t.Fatalf("workouts = %+v err=%v", workouts, err)
	}
}

func TestOldCardRejectsStaleVersionAndWrongConversation(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	draft := env.seedCardDraft("draft-stale")
	base := CardAction{
		CardID: draft.Card.ID, ConversationID: draft.Card.ConversationID,
		CommandID: "cmd-stale", Action: SettleSave, Version: 6, Declared: true,
	}
	result, err := env.strength.HandleCardAction(ctx, base)
	if err != nil || result.Outcome != CardOutcomeChanged {
		t.Fatalf("stale = %+v err=%v", result, err)
	}
	if env.store.setCount() != 0 {
		t.Fatal("stale card wrote sets")
	}
	wrong := base
	wrong.Version = 7
	wrong.ConversationID = "conversation-other"
	result, err = env.strength.HandleCardAction(ctx, wrong)
	if err != nil || result.Outcome != CardOutcomeNotFound {
		t.Fatalf("wrong conversation = %+v err=%v", result, err)
	}
	invalid := base
	invalid.Version = 7
	invalid.Declared = false
	result, err = env.strength.HandleCardAction(ctx, invalid)
	if err != nil || result.Outcome != CardOutcomeInvalid {
		t.Fatalf("undeclared = %+v err=%v", result, err)
	}
	if env.store.setCount() != 0 {
		t.Fatal("rejected card wrote sets")
	}
}

func TestConcurrentSaveAndDiscardHaveOneWinner(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	for iteration := 0; iteration < 30; iteration++ {
		id := DraftID(fmt.Sprintf("draft-race-%d", iteration))
		draft := env.seedCardDraft(id)
		body := cloneDraft(draft).Body
		body.Sets = append(body.Sets, DraftSet{ExerciseID: "ex-squat", WeightKg: 80, Reps: 5})

		start := make(chan struct{})
		var wg sync.WaitGroup
		var saved Draft
		var saveErr error
		var settled SettlementResult
		var settleErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			saved, saveErr = env.strength.SaveDraft(ctx, draft.ID, 1, body)
		}()
		go func() {
			defer wg.Done()
			<-start
			settled, settleErr = env.strength.Settle(ctx, settleForDraft(draft, CommandID("cmd-race-"+string(id)), SettleDiscard))
		}()
		close(start)
		wg.Wait()

		switch {
		case saveErr == nil:
			if settled.Outcome != SettlementVersionMismatch {
				t.Fatalf("iteration %d: save won but settle outcome=%s err=%v", iteration, settled.Outcome, settleErr)
			}
			if saved.Revision != 2 {
				t.Fatalf("iteration %d: saved revision=%d", iteration, saved.Revision)
			}
		case errors.Is(saveErr, ErrDraftSettled), errors.Is(saveErr, ErrDraftStale):
			if settleErr != nil || settled.Outcome != SettlementApplied {
				t.Fatalf("iteration %d: discard won but saveErr=%v settle=%+v settleErr=%v", iteration, saveErr, settled, settleErr)
			}
		default:
			t.Fatalf("iteration %d: unexpected save error %v", iteration, saveErr)
		}

		current, err := env.store.Draft(ctx, id)
		if err != nil || current == nil {
			t.Fatalf("iteration %d: draft missing: %v", iteration, err)
		}
		sets, err := env.store.ListSets(ctx, SetFilter{DraftID: id})
		if err != nil {
			t.Fatal(err)
		}
		if len(sets) != 0 {
			t.Fatalf("iteration %d: unsettled draft wrote %d sets", iteration, len(sets))
		}
		if saveErr == nil && current.Status != DraftOpen {
			t.Fatalf("iteration %d: save winner changed status to %s", iteration, current.Status)
		}
		if saveErr != nil && current.Status != DraftDiscarded {
			t.Fatalf("iteration %d: discard winner status=%s", iteration, current.Status)
		}
	}
}

func TestConcurrentSavesWithSameRevisionLoseOne(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	for iteration := 0; iteration < 20; iteration++ {
		id := DraftID(fmt.Sprintf("draft-save-race-%d", iteration))
		draft := env.seedPageDraft(id)
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for branch := 0; branch < 2; branch++ {
			branch := branch
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				body := cloneDraft(draft).Body
				body.Note = fmt.Sprintf("branch-%d", branch)
				_, errs[branch] = env.strength.SaveDraft(ctx, draft.ID, 1, body)
			}()
		}
		close(start)
		wg.Wait()
		successes := 0
		for _, err := range errs {
			if err == nil {
				successes++
			} else if !errors.Is(err, ErrDraftStale) {
				t.Fatalf("unexpected save error: %v", err)
			}
		}
		if successes != 1 {
			t.Fatalf("iteration %d: successes=%d errs=%v", iteration, successes, errs)
		}
		current, _ := env.store.Draft(ctx, id)
		if current.Revision != 2 {
			t.Fatalf("iteration %d: revision=%d", iteration, current.Revision)
		}
	}
}

func TestSettlementStoreFailureLeavesNoPartialRecords(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	draft := env.seedCardDraft("draft-atomic")
	env.store.setFailSettle(errors.New("injected commit failure"))
	_, err := env.strength.Settle(ctx, settleForDraft(draft, "cmd-atomic", SettleSave))
	if err == nil {
		t.Fatal("expected commit failure")
	}
	if env.store.setCount() != 0 {
		t.Fatalf("failed transaction left %d sets", env.store.setCount())
	}
	current, _ := env.store.Draft(ctx, draft.ID)
	if current.Status != DraftOpen || current.Revision != 1 || current.SettlementCommand != "" {
		t.Fatalf("failed transaction changed draft: %+v", current)
	}
	if receipt, _ := env.store.Receipt(ctx, "cmd-atomic"); receipt != nil {
		t.Fatalf("failed transaction left receipt: %+v", receipt)
	}
	env.store.setFailSettle(nil)
	result, err := env.strength.Settle(ctx, settleForDraft(draft, "cmd-atomic", SettleSave))
	if err != nil || result.Outcome != SettlementApplied || env.store.setCount() != 1 {
		t.Fatalf("retry result=%+v err=%v sets=%d", result, err, env.store.setCount())
	}
}

func TestProjectionFailureDoesNotRollbackOrDuplicateSets(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	draft := env.seedCardDraft("draft-project")
	env.projector.err = errors.New("card unavailable")
	command := settleForDraft(draft, "cmd-project", SettleSave)
	result, err := env.strength.Settle(ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != SettlementApplied || result.Receipt == nil || result.ProjectionErr == nil {
		t.Fatalf("result = %+v", result)
	}
	if env.store.setCount() != 1 {
		t.Fatalf("sets = %d", env.store.setCount())
	}
	if env.projector.count() != 1 {
		t.Fatalf("projection calls = %d", env.projector.count())
	}

	replay, err := env.strength.Settle(ctx, command)
	if err != nil || replay.Outcome != SettlementReplayed || replay.ProjectionErr == nil {
		t.Fatalf("replay = %+v err=%v", replay, err)
	}
	if env.store.setCount() != 1 {
		t.Fatalf("replay duplicated sets: %d", env.store.setCount())
	}

	env.projector.err = nil
	replay, err = env.strength.Settle(ctx, command)
	if err != nil || replay.ProjectionErr != nil {
		t.Fatalf("recovered replay = %+v err=%v", replay, err)
	}
	if env.projector.count() != 3 {
		t.Fatalf("projection calls = %d", env.projector.count())
	}
	projection := env.projector.calls[0]
	if projection.CardID != draft.Card.ID || projection.ConversationID != draft.Card.ConversationID {
		t.Fatalf("projection targeted wrong card: %+v", projection)
	}
	for _, id := range allActionIDs(projection.View) {
		if id != "draft.open" {
			t.Fatalf("new card projection contains direct action %q", id)
		}
	}
}
