//go:build !assistant_shard || assistant_models

package assistant

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestConversationPickFieldEdits(t *testing.T) {
	for _, sid := range []string{"main", "side"} {
		t.Run(sid, func(t *testing.T) {
			s, _ := pickFixture(t)
			put := func(body string) {
				if r := putPick(t, s, sid, body); r.Code != 200 {
					t.Errorf("%s: %d %s", body, r.Code, r.Body.String())
				}
			}
			put(`{"launcher":"claude","model":"opus","effort":"low"}`)
			var wg sync.WaitGroup
			wg.Go(func() { put(`{"launcher":"claude","model":"haiku","effort":"low","change":"model"}`) })
			wg.Go(func() { put(`{"launcher":"claude","model":"opus","effort":"high","change":"effort"}`) })
			wg.Wait()
			check := func(e string) {
				p, err := send(t, s, sid, map[string]any{})
				if err != nil || p["launcher"] != "claude" || p["model"] != "haiku" || p["effort"] != e {
					t.Fatalf("send: %v %v", p, err)
				}
			}
			check("high")
			put(`{"change":"effort","effort":"medium"}`)
			if r := putPick(t, s, sid, `{"change":"typo","launcher":"claude"}`); r.Code != 400 {
				t.Fatalf("invalid edit: %d", r.Code)
			}
			check("medium")
		})
	}
}

func TestConversationEditValidatesSelectedModel(t *testing.T) {
	s, f := pickFixture(t)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(string, json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{{ID: "gpt-5", Default: true, Efforts: []string{"low", "high"}}, {ID: "other", Efforts: []string{"minimal"}}}}, nil
	})
	if r := putPick(t, s, "side", `{"change":"effort","effort":"high"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	for _, body := range []string{`{"change":"effort","effort":"minimal"}`, `{"change":"model","launcher":"cx","model":"other"}`} {
		if r := putPick(t, s, "side", body); r.Code != 400 {
			t.Fatalf("incompatible edit: %d %s", r.Code, r.Body.String())
		}
	}
	p, ok := s.models().ModelPickOf(t.Context(), "server", "side")
	if !ok || p.Launcher != "cx" || p.Model != "gpt-5" || p.Effort != "high" {
		t.Fatalf("lost previous choice: %+v", p)
	}
}

func TestConversationPendingEffortBeforeFirstPick(t *testing.T) {
	s, f := pickFixture(t)
	high := "high"
	f.setSessions("server", proto.Session{SessionID: "side", Assistant: true, Launcher: "cx", Model: "gpt-5", Effort: "low", PendingEffort: &high})
	p, err := send(t, s, "side", map[string]any{})
	if err != nil || p["effort"] != "high" {
		t.Fatalf("queued effort: %v %v", p, err)
	}
	if r := putPick(t, s, "side", `{"change":"model","model":"gpt-5"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	pick, ok := s.models().ModelPickOf(t.Context(), "server", "side")
	if !ok || pick.Launcher != "cx" || pick.Effort != "high" {
		t.Fatalf("queued effort lost on model edit: %+v", pick)
	}
}

func TestConversationTypedClaudeEffort(t *testing.T) {
	s, f := pickFixture(t)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(string, json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "claude", ModelPolicy: proto.ModelPolicyPassthrough}, nil
	})
	if r := putPick(t, s, "main", `{"launcher":"claude","model":"claude-sonnet-4-6","effort":"high"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := putPick(t, s, "main", `{"change":"effort","effort":"xhigh"}`); r.Code != 400 {
		t.Fatalf("silent CLI downgrade: %d %s", r.Code, r.Body.String())
	}
	if release, _, err := s.models().BeginPickEffort(t.Context(), "server", json.RawMessage(`{"session_id":"main","effort":"xhigh"}`)); err == nil || release != nil {
		t.Fatal("legacy edit accepted a silently downgraded effort")
	}
	if r := putPick(t, s, "main", `{"change":"effort","effort":"max"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
}

func TestConversationResolvedClaudeEffort(t *testing.T) {
	s, f := pickFixture(t)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(string, json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "claude", ModelPolicy: proto.ModelPolicyPassthrough, Models: []proto.AgentModel{
			{ID: "haiku", Resolved: "claude-haiku-4-5", Default: true},
			{ID: "opus", Resolved: "claude-opus-4-6", Efforts: []string{"high", "xhigh"}},
		}}, nil
	})
	for _, body := range []string{
		`{"launcher":"claude","model":"claude-haiku-4-5","effort":"high"}`,
		`{"launcher":"claude","model":"haiku","effort":"high"}`,
		`{"launcher":"claude","effort":"high"}`,
		`{"launcher":"claude","model":"opus","effort":"xhigh"}`,
	} {
		if r := putPick(t, s, "main", body); r.Code != 400 {
			t.Errorf("unsupported effort: %s: %d %s", body, r.Code, r.Body.String())
		}
	}
	if _, ok := s.models().ModelPickOf(t.Context(), "server", "main"); ok {
		t.Fatal("saved an unsupported choice")
	}
	if r := putPick(t, s, "main", `{"launcher":"claude","model":"haiku","effort":"auto"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
}
