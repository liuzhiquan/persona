package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/channelpace"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestDeclarativeMentionChannelPurposeSendToolsAndOverrides(t *testing.T) {
	s, f, _ := channelServiceForKind(t, channel.KindMention)
	v := channel.View{
		ID:             "chatmention",
		Name:           "Chat Mention /agent",
		Kind:           channel.KindMention,
		Source:         channel.SourcePlugin,
		Installed:      true,
		State:          channel.StateConnected,
		OwnerReply:     true,
		DefaultPurpose: "lark.agent",
		SendTools:      []string{"chatmention_send"},
		Capabilities:   channel.Capabilities{Format: channel.FormatMarkdown, ReplyOnly: true, Threads: true},
	}
	f.answerApp(AppChannels, ChannelsList, func(json.RawMessage) (any, error) {
		return map[string]any{"channels": []channel.View{v}}, nil
	})
	owner := true
	firstMsg := channel.Message{
		ID:            "m1",
		Owner:         &owner,
		ChatID:        "c100",
		ChatKind:      channel.ChatKindTopic,
		TopicID:       "t200",
		Text:          "check build status",
		ModelOverride: &channel.ModelOverride{Launcher: "claude", Model: "claude-sonnet-4", Effort: "high"},
	}
	binding, resolvedView, err := s.threadBindingForTest(context.Background(), "chatmention", firstMsg)
	if err != nil {
		t.Fatalf("threadBindingForTest: %v", err)
	}
	if !binding.isThread() {
		t.Fatalf("expected thread binding for topic message, got %+v", binding)
	}

	// 1. Declarative default_purpose + owner_reply + send_tools + model_override on a new topic conversation.
	turn, err := s.prepareChannelTurn(context.Background(), binding, resolvedView, firstMsg)
	if err != nil {
		t.Fatalf("prepareChannelTurn new: %v", err)
	}
	if turn == nil || turn.Start == nil {
		t.Fatalf("expected Start turn, got %#v", turn)
	}
	if turn.Start.Purpose != "lark.agent" {
		t.Fatalf("Start.Purpose = %q, want lark.agent", turn.Start.Purpose)
	}
	if turn.Start.ModelOverride == nil || turn.Start.ModelOverride.Model != "claude-sonnet-4" || turn.Start.ModelOverride.Effort != "high" {
		t.Fatalf("Start.ModelOverride = %#v", turn.Start.ModelOverride)
	}
	if !strings.Contains(turn.Start.Text, "chatmention_send") || strings.Contains(turn.Start.Text, "larkx_send") {
		t.Fatalf("expected declarative chatmention_send in prompt without larkx_send, got:\n%s", turn.Start.Text)
	}
	if turn.TransientTarget {
		t.Fatal("ordinary thread start must not be transient")
	}

	// 2. Per-message target_override=main routes to Main and stays transient so topic binding is untouched.
	mainTurn, err := s.prepareChannelTurn(context.Background(), binding, v, channel.Message{
		ID:             "m2",
		Owner:          &owner,
		ChatID:         "c100",
		ChatKind:       channel.ChatKindTopic,
		TopicID:        "t200",
		Text:           "ask main chat",
		TargetOverride: &channel.Target{Kind: channel.TargetMain},
	})
	if err != nil {
		t.Fatalf("prepareChannelTurn target_override=main: %v", err)
	}
	if mainTurn == nil || !mainTurn.TransientTarget {
		t.Fatalf("target_override=main must be transient, got %#v", mainTurn)
	}
	if mainTurn.Start != nil && !mainTurn.Start.Main {
		t.Fatalf("expected main target start, got %#v", mainTurn.Start)
	}

	// 3. Per-message target_override=new inside a thread starts fresh and IS allowed to refresh the topic binding.
	newInThread, err := s.prepareChannelTurn(context.Background(), binding, v, channel.Message{
		ID:             "m3",
		Owner:          &owner,
		ChatID:         "c100",
		ChatKind:       channel.ChatKindTopic,
		TopicID:        "t200",
		Text:           "fresh topic chat",
		TargetOverride: &channel.Target{Kind: channel.TargetNew},
	})
	if err != nil {
		t.Fatalf("prepareChannelTurn target_override=new in thread: %v", err)
	}
	if newInThread == nil || newInThread.Start == nil || newInThread.TransientTarget {
		t.Fatalf("target_override=new in thread should bind refreshed session: %#v", newInThread)
	}

	// 4. Per-message target_override=new outside a thread stays transient so global default target is preserved.
	newOutsideThread, err := s.prepareChannelTurn(context.Background(), threadBindingRef{channel: "chatmention"}, v, channel.Message{
		ID:             "m4",
		Owner:          &owner,
		Text:           "one-shot chat",
		TargetOverride: &channel.Target{Kind: channel.TargetNew},
	})
	if err != nil {
		t.Fatalf("prepareChannelTurn target_override=new outside thread: %v", err)
	}
	if newOutsideThread == nil || newOutsideThread.Start == nil || !newOutsideThread.TransientTarget {
		t.Fatalf("target_override=new outside thread must be transient: %#v", newOutsideThread)
	}
}

func TestReceiveMessageValidatesPurposeAndTargetOverride(t *testing.T) {
	good := `{"id":"m1","owner":true,"text":"hi","purpose":"lark.agent","model_override":{"model":" opus ","effort":" high "},"target_override":{"kind":"main"}}`
	m, err := channelpace.ReceiveMessage(json.RawMessage(good))
	if err != nil {
		t.Fatalf("valid payload rejected: %v", err)
	}
	if m.Purpose != "lark.agent" || m.ModelOverride == nil || m.ModelOverride.Model != "opus" || m.ModelOverride.Effort != "high" || m.TargetOverride == nil || m.TargetOverride.Kind != channel.TargetMain {
		t.Fatalf("unexpected normalized message: %#v", m)
	}
	for _, raw := range []string{
		`{"id":"m2","owner":true,"text":"hi","purpose":"invalid.purpose"}`,
		`{"id":"m3","owner":true,"text":"hi","target_override":{"kind":"agent"}}`,
		`{"id":"m4","owner":true,"text":"hi","target_override":{"kind":"conversation"}}`,
	} {
		if _, err := channelpace.ReceiveMessage(json.RawMessage(raw)); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
}

func TestModelOverrideForwardedOnExistingSessionSend(t *testing.T) {
	s, f, _ := channelServiceForKind(t, channel.KindMention)
	f.sessions["server"] = []proto.Session{{MachineID: "server", SessionID: "existing-1", Assistant: true}}
	v := channel.View{
		ID:             "chatmention",
		Name:           "Chat Mention /agent",
		Kind:           channel.KindMention,
		Source:         channel.SourcePlugin,
		Installed:      true,
		OwnerReply:     true,
		DefaultPurpose: "lark.agent",
		SendTools:      []string{"chatmention_send"},
		Capabilities:   channel.Capabilities{Format: channel.FormatMarkdown, ReplyOnly: true, Threads: true},
	}
	owner := true
	turn, err := s.prepareChannelTurn(context.Background(), threadBindingRef{channel: "chatmention"}, v, channel.Message{
		ID:             "m-existing",
		Owner:          &owner,
		Text:           "continue with opus",
		TargetOverride: &channel.Target{Kind: channel.TargetConversation, MachineID: "server", SessionID: "existing-1"},
		ModelOverride:  &channel.ModelOverride{Launcher: "claude", Model: "claude-opus-4", Effort: "xhigh"},
	})
	if err != nil {
		t.Fatalf("prepareChannelTurn existing: %v", err)
	}
	if turn == nil || turn.Send == nil {
		t.Fatalf("expected Send turn, got %#v", turn)
	}
	if turn.Send["launcher"] != "claude" || turn.Send["model"] != "claude-opus-4" || turn.Send["effort"] != "xhigh" {
		t.Fatalf("model_override missing from Send params: %#v", turn.Send)
	}
}
