package larkxdm

import (
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestEndorseNodeCall(t *testing.T) {
	svc := &Service{}
	visitorOf := func(id string) string {
		switch id {
		case "vis-1", "vis-agent":
			return "root-1"
		case "unsure-1":
			return Unsure
		default:
			return ""
		}
	}
	supports := func() bool { return true }

	t.Run("strips caller visitor on owner sends and starts", func(t *testing.T) {
		p := map[string]any{"session_id": "owner-1", "visitor": true, "text": "hello"}
		got, err := svc.EndorseNodeCall(assistantwire.DeviceSessionSend, p, "", visitorOf, supports)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		m := got.(map[string]any)
		if _, has := m["visitor"]; has {
			t.Fatalf("owner send kept spoofed visitor: %+v", m)
		}
	})

	t.Run("vouches visitor on new start kept by KeepStart", func(t *testing.T) {
		type typedStart struct {
			SessionID string `json:"session_id"`
			Launcher  string `json:"launcher"`
		}
		got, err := svc.EndorseNodeCall("session.start", typedStart{SessionID: "new-1", Launcher: "claude"}, "root-1", visitorOf, supports)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		m, ok := got.(map[string]any)
		if !ok || m["visitor"] != true || m["session_id"] != "new-1" {
			t.Fatalf("kept start = %#v, want visitor=true map", got)
		}
	})

	t.Run("refuses retryably on start or resume Unsure/startedFrom and omits mark on existing-session send Unsure", func(t *testing.T) {
		p := map[string]any{"session_id": "unsure-1", "visitor": true, "text": "owner msg"}
		got, err := svc.EndorseNodeCall(assistantwire.DeviceSessionSend, p, "", visitorOf, supports)
		if err != nil {
			t.Fatalf("existing-session send Unsure err = %v, want nil (unmarked)", err)
		}
		if m, ok := got.(map[string]any); ok && m["visitor"] != nil {
			t.Fatalf("Unsure send unexpectedly carried visitor: %+v", m)
		}
		pNew := map[string]any{"new_session_id": "unsure-1", "text": "new"}
		if _, err := svc.EndorseNodeCall(assistantwire.DeviceAssistantSend, pNew, "", visitorOf, supports); !errors.Is(err, ErrOwnershipUnavailable) {
			t.Fatalf("new assistant.send Unsure err = %v, want ErrOwnershipUnavailable", err)
		}
		p2 := map[string]any{"session_id": "new-2", "launcher": "claude"}
		if _, err := svc.EndorseNodeCall("session.start", p2, startedFrom+"owner-main", visitorOf, supports); !errors.Is(err, ErrOwnershipUnavailable) {
			t.Fatalf("startedFrom err = %v, want ErrOwnershipUnavailable", err)
		}
		pResume := map[string]any{"resume_session_id": "unsure-1", "launcher": "claude"}
		if _, err := svc.EndorseNodeCall("session.start", pResume, "", visitorOf, supports); !errors.Is(err, ErrOwnershipUnavailable) {
			t.Fatalf("session.start resume Unsure err = %v, want ErrOwnershipUnavailable", err)
		}
		sendP := map[string]any{"text": "hi", "visitor": true}
		if err := EndorseSendParams(sendP, Unsure); err != nil || sendP["visitor"] != nil {
			t.Fatalf("EndorseSendParams(Unsure) = (%+v, %v), want unmarked nil err", sendP, err)
		}
		if err := EndorseAgentResume(map[string]any{"resume_session_id": "unsure-1"}, "unsure-1", visitorOf); !errors.Is(err, ErrOwnershipUnavailable) {
			t.Fatalf("EndorseAgentResume(Unsure) = %v, want ErrOwnershipUnavailable", err)
		}
	})

	t.Run("refuses visitor on node without VisitorIsolation with clear update message", func(t *testing.T) {
		p := map[string]any{"session_id": "vis-1", "text": "hi"}
		_, err := svc.EndorseNodeCall(assistantwire.DeviceSessionSend, p, "", visitorOf, func() bool { return false })
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != proto.CodeNodeOutdated || !strings.Contains(re.Message, "needs an update to run visitor sessions") {
			t.Fatalf("old-node refusal = %v, want node_outdated update message", err)
		}
	})

	t.Run("vouches visitor on existing sends, resumes, compactions, and a2a wakes", func(t *testing.T) {
		cases := []struct {
			method string
			params map[string]any
		}{
			{assistantwire.DeviceSessionSend, map[string]any{"session_id": "vis-1", "text": "hi"}},
			{assistantwire.DeviceSessionSendOnce, map[string]any{"session_id": "vis-1", "text": "hi"}},
			{assistantwire.DeviceAssistantSend, map[string]any{"session_id": "vis-1", "text": "hi"}},
			{assistantwire.DeviceAssistantCompact, map[string]any{"session_id": "vis-1"}},
			{"session.start", map[string]any{"resume_session_id": "vis-agent"}},
			{"session.a2a.send", map[string]any{"session_id": "vis-agent", "text": "ping"}},
			{"session.a2a.wake", map[string]any{"session_id": "vis-agent"}},
		}
		for _, tc := range cases {
			got, err := svc.EndorseNodeCall(tc.method, tc.params, "", visitorOf, supports)
			if err != nil {
				t.Errorf("%s(%+v) err = %v", tc.method, tc.params, err)
				continue
			}
			if got.(map[string]any)["visitor"] != true {
				t.Errorf("%s(%+v) missing visitor=true: %+v", tc.method, tc.params, got)
			}
		}
	})

	t.Run("leaves narrow guest starts untouched", func(t *testing.T) {
		p := map[string]any{"new_session_id": "vis-1", "guest": map[string]any{"tools": []string{ReplyTool}, "kind": GuestKind}}
		got, err := svc.EndorseNodeCall(assistantwire.DeviceAssistantSend, p, "root-1", visitorOf, supports)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, has := got.(map[string]any)["visitor"]; has {
			t.Fatalf("narrow guest start unexpectedly got visitor mark: %+v", got)
		}
	})
}
