package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestManagerMachinesOnlineStartsWatchAfterOfflineStatus(t *testing.T) {
	prog := hubProgram()
	h := exttest.Start(t, prog.Manifest, exttest.Serve(t, prog), json.RawMessage(`{"machines":["mac"]}`))
	h.Answer("machines.status", func(raw json.RawMessage) (any, error) {
		var q wire.MachinesStatusParams
		if err := json.Unmarshal(raw, &q); err != nil || q.MachineID != "mac" {
			t.Errorf("machines.status params = %s", raw)
		}
		return json.RawMessage(`{"machine_id":"mac","name":"Example Mac","exists":true,"online":true,"node_online":true,"pending":false}`), nil
	})
	var online atomic.Bool
	last := time.Now().UTC().Format(time.RFC3339)
	h.Answer("nodes.call", func(raw json.RawMessage) (any, error) {
		var q struct {
			Machine string
			Method  string
		}
		if json.Unmarshal(raw, &q) != nil || q.Machine != "mac" {
			t.Errorf("wrong machine: %s", raw)
		}
		if !online.Load() {
			return nil, &ext.Error{Code: "offline", Message: "offline"}
		}
		switch q.Method {
		case "connector.list":
			return json.RawMessage(`{"connectors":[{"id":"imessage","status":"ok","via":"ssh"}]}`), nil
		case "connector.chats":
			return json.RawMessage(`{"chats":[{"id":"imessage-0123456789ab","name":"Chat","last":"` + last + `","preview":"hello"}]}`), nil
		}
		t.Errorf("unexpected read: %s", raw)
		return nil, errors.New("unknown read")
	})

	p := wire.ConnectorParams{Contribution: about.ID}
	var st wire.ConnectorStatus
	if err := h.Call("connector.status", p, &st); err != nil {
		t.Fatalf("initial status: %v", err)
	}
	if st.State != wire.ConnectorStateError {
		t.Fatalf("initial status state = %q, want error", st.State)
	}

	online.Store(true)
	if err := h.Call("connector.machines.online", wire.ConnectorMachineParams{Contribution: about.ID, Machine: "mac"}, nil); err != nil {
		t.Fatalf("machines.online: %v", err)
	}
	waitForInboxEvent(t, h)

	// machines.online announces chats immediately, and the first successful Watch pass announces the moved
	// conversation again. Waiting for Inbox above means the Watch emission has already been recorded, so a missing
	// immediate announcement cannot hide behind the Watch event.
	chatEvents := 0
	for _, event := range h.Events() {
		var change wire.ConnectorChangedEvent
		if event.Name == "connector.changed" && json.Unmarshal(event.Params, &change) == nil &&
			change.Contribution == about.ID && change.Scope == wire.ConnectorScopeChats {
			chatEvents++
		}
	}
	if chatEvents != 2 {
		t.Fatalf("chat change events after reconnect = %d, want immediate machines.online event plus Watch event", chatEvents)
	}

	beforeOtherMac := len(h.Events())
	if err := h.Call("connector.machines.online", wire.ConnectorMachineParams{Contribution: about.ID, Machine: "other"}, nil); err != nil {
		t.Fatalf("machines.online for another Mac: %v", err)
	}
	if got := len(h.Events()); got != beforeOtherMac {
		t.Fatalf("another Mac woke the selected connector: events %d -> %d", beforeOtherMac, got)
	}

	st = wire.ConnectorStatus{}
	if err := h.Call("connector.status", p, &st); err != nil {
		t.Fatalf("online status: %v", err)
	}
	if st.State != wire.ConnectorStateOk || st.Account != "Example Mac" {
		t.Fatalf("status after reconnect = %+v, want ok with gated machine name", st)
	}
	var inbox wire.ConnectorCollectResult
	if err := h.Call("connector.inbox.collect", p, &inbox); err != nil {
		t.Fatalf("inbox.collect: %v", err)
	}
	if len(inbox.Things) != 1 || inbox.Things[0].Thread != "imessage-0123456789ab" {
		t.Fatalf("inbox after reconnect: %+v", inbox)
	}
}

func waitForInboxEvent(t *testing.T, h *exttest.Host) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		for _, event := range h.Events() {
			var change wire.ConnectorChangedEvent
			if event.Name == "connector.changed" && json.Unmarshal(event.Params, &change) == nil &&
				change.Contribution == about.ID && change.Scope == wire.ConnectorScopeInbox {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("no Inbox change event after reconnect")
		case <-tick.C:
		}
	}
}
