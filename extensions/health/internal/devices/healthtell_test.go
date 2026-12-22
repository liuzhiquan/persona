package devices

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type fakeTellDelivery struct {
	mu sync.Mutex

	calls       int
	lookups     int
	unknown     bool
	deliverErr  error
	receipts    map[string]TellDeliveryReceipt
	lastCommand TellDeliveryCommand
}

func (f *fakeTellDelivery) DeliverTell(_ context.Context, cmd TellDeliveryCommand) (TellDeliveryResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastCommand = cmd
	if f.deliverErr != nil {
		return TellDeliveryResult{}, f.deliverErr
	}
	if f.unknown {
		return TellDeliveryResult{}, ErrDeliveryUnknown
	}
	return TellDeliveryResult{DeliveryID: "delivery-1", Accepted: true}, nil
}

func (f *fakeTellDelivery) TellDeliveryReceipt(_ context.Context, key string) (TellDeliveryReceipt, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	receipt, ok := f.receipts[key]
	return receipt, ok, nil
}

func (f *fakeTellDelivery) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestTellRequestRejectsSelfReportedSessionAndSource(t *testing.T) {
	bodies := []string{
		`{"client_id":"client-1","text":"hello","session_id":"session-self"}`,
		`{"client_id":"client-1","text":"hello","machine_id":"machine-self"}`,
		`{"client_id":"client-1","text":"hello","conversation_id":"conversation-self"}`,
		`{"client_id":"client-1","text":"hello","space_id":"assistant"}`,
		`{"client_id":"client-1","text":"hello","source":"shortcut"}`,
		`{"client_id":"client-1","text":"hello","approved":true}`,
		`{"client_id":"client-1","text":"hello","destination":"scheduler"}`,
	}
	for _, body := range bodies {
		if _, err := ParseTellRequest([]byte(body)); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("ParseTellRequest(%s): want rejection, got %v", body, err)
		}
	}
	valid, err := ParseTellRequest([]byte(`{"client_id":"client-1","text":"  drink water  "}`))
	if err != nil || valid.Text != "drink water" {
		t.Fatalf("valid request: %+v %v", valid, err)
	}
}

func TestReceiveMapsOnlyVerifiedContextAndDeduplicates(t *testing.T) {
	env := newTestEnv(t, nil)
	caller, err := BindCaller("install-1", HealthSpaceID, "", SourceWatch)
	if err != nil {
		t.Fatal(err)
	}
	command, err := MapTellRequest(caller, TellRequest{ClientID: "client-1", Text: "note"}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if command.Source != SourceWatch || command.SpaceID != HealthSpaceID || command.InstallationID != "install-1" {
		t.Fatalf("command did not use verified context: %+v", command)
	}
	if command.IdempotencyKey == "" {
		t.Fatal("missing idempotency key")
	}

	first, err := env.devices.tells.Receive(context.Background(), caller, TellRequest{ClientID: "client-1", Text: "note"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := env.devices.tells.Receive(context.Background(), caller, TellRequest{ClientID: "client-1", Text: "note"})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Duplicate || first.Tell.ID != second.Tell.ID {
		t.Fatalf("duplicate receipt: first=%+v second=%+v", first, second)
	}
	counts, err := env.store.TellCounts(context.Background())
	if err != nil || counts.Received != 1 {
		t.Fatalf("counts=%+v err=%v", counts, err)
	}
}

func TestTellLifecycleKeepsReceivedDeliveredExecutedDistinct(t *testing.T) {
	delivery := &fakeTellDelivery{}
	env := newTestEnv(t, func(options *Options) { options.Delivery = delivery })
	ctx := context.Background()
	caller := testCaller(t)
	received, err := env.devices.tells.Receive(ctx, caller, TellRequest{ClientID: "client-1", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	id := received.Tell.ID

	if _, err := env.devices.tells.MarkExecuted(ctx, caller, id, "execution-1"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("execute before delivery: want ErrInvalidTransition, got %v", err)
	}
	counts, _ := env.store.TellCounts(ctx)
	if counts != (TellCounts{Received: 1}) {
		t.Fatalf("after invalid execution: %+v", counts)
	}

	delivered, err := env.devices.tells.DeliverOne(ctx, id)
	if err != nil || delivered.State != TellDelivered || delivered.DeliveredAt.IsZero() {
		t.Fatalf("delivered=%+v err=%v", delivered, err)
	}
	executed, err := env.devices.tells.MarkExecuted(ctx, caller, id, "execution-1")
	if err != nil || executed.State != TellExecuted || executed.ExecutedAt.IsZero() {
		t.Fatalf("executed=%+v err=%v", executed, err)
	}
	late, err := env.store.MarkTellDelivered(ctx, id, "late-delivery", testNow.Add(time.Minute))
	if err != nil || late.State != TellExecuted {
		t.Fatalf("late delivery regressed state: %+v err=%v", late, err)
	}
	counts, _ = env.store.TellCounts(ctx)
	if counts != (TellCounts{Executed: 1}) {
		t.Fatalf("final counts: %+v", counts)
	}
	if delivery.lastCommand.IdempotencyKey == "" || delivery.lastCommand.SpaceID != HealthSpaceID {
		t.Fatalf("delivery command lacks binding/key: %+v", delivery.lastCommand)
	}
}

func TestUnknownTellDeliveryLooksUpOriginalReceipt(t *testing.T) {
	delivery := &fakeTellDelivery{unknown: true, receipts: map[string]TellDeliveryReceipt{}}
	env := newTestEnv(t, func(options *Options) { options.Delivery = delivery })
	ctx := context.Background()
	received, err := env.devices.tells.Receive(ctx, testCaller(t), TellRequest{ClientID: "client-1", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	key := "health-tell:" + received.Tell.ID
	delivery.receipts[key] = TellDeliveryReceipt{Key: key, DeliveryID: "original-answer", Accepted: true}

	updated, err := env.devices.tells.DeliverOne(ctx, received.Tell.ID)
	if err != nil || updated.State != TellDelivered {
		t.Fatalf("unknown with accepted receipt: %+v %v", updated, err)
	}
	if delivery.callCount() != 1 || delivery.lookups != 1 {
		t.Fatalf("calls=%d lookups=%d", delivery.callCount(), delivery.lookups)
	}
}

func TestUnknownTellWithoutReceiptDoesNotBlindlyResend(t *testing.T) {
	delivery := &fakeTellDelivery{unknown: true, receipts: map[string]TellDeliveryReceipt{}}
	env := newTestEnv(t, func(options *Options) { options.Delivery = delivery })
	ctx := context.Background()
	received, err := env.devices.tells.Receive(ctx, testCaller(t), TellRequest{ClientID: "client-1", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := env.devices.tells.DeliverOne(ctx, received.Tell.ID)
	if !errors.Is(err, ErrDeliveryUnknown) {
		t.Fatalf("want unknown, got %v", err)
	}
	if updated.State != TellReceived {
		t.Fatalf("uncertain tell must stay received: %+v", updated)
	}
	stored, _, _ := env.store.GetTell(ctx, received.Tell.ID)
	if stored.State != TellReceived || stored.Attempts != 1 || stored.LastFailure != "delivery_unknown" {
		t.Fatalf("unknown must remain received and observable: %+v", stored)
	}
	if delivery.callCount() != 1 {
		t.Fatalf("one uncertain call triggered %d sends", delivery.callCount())
	}
}

func TestTellRejectsUnverifiedOrWrongSpaceCaller(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := context.Background()
	if _, err := env.devices.tells.Receive(ctx, VerifiedCaller{}, TellRequest{ClientID: "client-1", Text: "hello"}); !errors.Is(err, ErrUnverifiedCaller) {
		t.Fatalf("zero caller: %v", err)
	}
	other, err := BindCaller("install-1", "assistant", "", SourceShortcut)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.devices.tells.Receive(ctx, other, TellRequest{ClientID: "client-1", Text: "hello"}); !errors.Is(err, ErrSpaceMismatch) {
		t.Fatalf("wrong space: %v", err)
	}
}

func TestDeliverPendingPagesPastCompletedPrefix(t *testing.T) {
	delivery := &fakeTellDelivery{}
	env := newTestEnv(t, func(options *Options) { options.Delivery = delivery })
	ctx := context.Background()
	caller := testCaller(t)

	for i := 0; i < 25; i++ {
		received, err := env.devices.tells.Receive(ctx, caller, TellRequest{
			ClientID: fmt.Sprintf("client-done-%02d", i), Text: "already handled",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.MarkTellDelivered(ctx, received.Tell.ID, "old-delivery", testNow); err != nil {
			t.Fatal(err)
		}
	}
	fresh, err := env.devices.tells.Receive(ctx, caller, TellRequest{ClientID: "client-fresh-1", Text: "new pending sentence"})
	if err != nil {
		t.Fatal(err)
	}

	round, err := env.devices.tells.DeliverPending(ctx, UIPageSize)
	if err != nil {
		t.Fatal(err)
	}
	if round.Attempted != 1 || round.Delivered != 1 {
		t.Fatalf("round=%+v, want exactly the fresh entry", round)
	}
	stored, ok, err := env.store.GetTell(ctx, fresh.Tell.ID)
	if err != nil || !ok || stored.State != TellDelivered {
		t.Fatalf("fresh tell=%+v ok=%v err=%v", stored, ok, err)
	}
	if delivery.callCount() != 1 {
		t.Fatalf("delivery calls=%d, completed entries were resent", delivery.callCount())
	}
}
