package sessionport

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestC5c2ClientHostPorts(t *testing.T) {
	const token = "c5c2-token"
	path := filepath.Join(t.TempDir(), "s.sock")
	mux := http.NewServeMux()
	mux.HandleFunc("/session/assigned-model", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Errorf("decode: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if string(raw["slot"]) != `"minutes"` {
			t.Errorf("slot = %s", raw["slot"])
		}
		if _, ok := raw["models"]; ok {
			t.Errorf("unexpected models override")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"text": `{"ok":true}`, "model": "test-model", "stop_reason": "end_turn",
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 2, "requests": 1},
		})
	})
	mux.HandleFunc("/session/bound/start", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&req)
		if string(req["mode"]) != `"followup"` {
			t.Errorf("mode = %s", req["mode"])
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"machine_id": "m1", "session_id": "s1"})
	})
	mux.HandleFunc("/session/bound/send", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"state": "sent"})
	})
	mux.HandleFunc("/session/bound/resolve", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": "found", "session": map[string]string{"machine_id": "m1", "session_id": "s2"},
		})
	})
	mux.HandleFunc("/session/source-todo/ensure", func(w http.ResponseWriter, r *http.Request) {
		var req EnsureSourceTodoRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode todo: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.SourceRef != "rec-1" || req.Revision != 2 || req.ItemKey != "a1" ||
			req.PriorTodoID != "todo_mtg_0123456789abcdef" {
			t.Errorf("todo req = %+v", req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "todo_abc", "state": "existing",
			"item": map[string]any{"id": "todo_abc", "title": "T", "notes": "N", "done": false,
				"created_at": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				"updated_at": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		})
	})
	mux.HandleFunc("/session/deliver", func(w http.ResponseWriter, r *http.Request) {
		var req DeliverRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode deliver: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Kind != DeliverMinutes || req.OccurrenceKey != "minutes_rec-1_1" {
			t.Errorf("deliver req = %+v", req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accepted": true, "unknown": false,
			"results": []map[string]string{{"destination": "phone", "state": "sent"}},
		})
	})

	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	client, err := NewClient(path, token, WithCallTimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()

	res, err := client.AssignedModel(ctx, ModelSlotMinutes, ModelCompleteInput{
		System: "sys", Messages: []ModelMessage{{Role: "user", Content: "hi"}}, MaxTokens: 100,
	})
	if err != nil || res.Model != "test-model" || res.Text != `{"ok":true}` {
		t.Fatalf("model result = %+v err=%v", res, err)
	}
	ref, err := client.StartBound(ctx, StartBoundRequest{
		DomainRef: DomainRef{RecordingID: "rec-1"}, Mode: BoundModeFollowup,
		ClientMessageID: "followup-x", Text: "hello",
	})
	if err != nil || ref.MachineID != "m1" || ref.SessionID != "s1" {
		t.Fatalf("start bound = %+v err=%v", ref, err)
	}
	sent, err := client.SendBound(ctx, SendBoundRequest{
		DomainRef: DomainRef{RecordingID: "rec-1"}, Target: SessionRef{MachineID: "m1", SessionID: "s1"},
		Mode: BoundModeFollowup, ClientMessageID: "followup-x", Text: "hello",
	})
	if err != nil || sent.State != BoundDeliverySent {
		t.Fatalf("send bound = %+v err=%v", sent, err)
	}
	resolved, err := client.ResolveBound(ctx, ResolveBoundRequest{DomainRef: DomainRef{RecordingID: "rec-1"}})
	if err != nil || resolved.State != BoundResolveFound || resolved.Session == nil || resolved.Session.SessionID != "s2" {
		t.Fatalf("resolve bound = %+v err=%v", resolved, err)
	}
	todo, err := client.EnsureSourceTodo(ctx, EnsureSourceTodoRequest{
		SourceRef: "rec-1", Revision: 2, ItemKey: "a1", Title: "T", Notes: "N", PriorTodoID: "todo_mtg_0123456789abcdef",
	})
	if err != nil || todo.ID != "todo_abc" || todo.State != SourceTodoExisting || todo.Item == nil {
		t.Fatalf("ensure todo = %+v err=%v", todo, err)
	}
	delivered, err := client.Deliver(ctx, DeliverRequest{
		Kind: DeliverMinutes, OccurrenceKey: "minutes_rec-1_1", Destinations: []string{DestinationPhone},
		DomainRef: DomainRef{RecordingID: "rec-1"}, Title: "T", Body: "B",
	})
	if err != nil || !delivered.Accepted || len(delivered.Results) != 1 {
		t.Fatalf("deliver = %+v err=%v", delivered, err)
	}
}

func TestC5c2ClientClassifiesHostErrors(t *testing.T) {
	const token = "t"
	path := filepath.Join(t.TempDir(), "e.sock")
	mux := http.NewServeMux()
	mux.HandleFunc("/session/bound/send", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"owner_action_invalid","message":"bad ref"}`))
	})
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	client, err := NewClient(path, token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	_, err = client.SendBound(context.Background(), SendBoundRequest{
		DomainRef: DomainRef{RecordingID: "r"}, Target: SessionRef{MachineID: "m", SessionID: "s"},
		Mode: BoundModeAgent, ClientMessageID: "c", Text: "x", OwnerActionRef: "ref",
	})
	se := AsError(err)
	if se == nil || se.Status() != http.StatusForbidden || se.Code() != "owner_action_invalid" {
		t.Fatalf("error = %v as=%+v", err, se)
	}
}
