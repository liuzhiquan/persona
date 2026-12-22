package inboxview_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/inboxview"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestWatchWakeMessage(t *testing.T) {
	watch := assistantwire.ExternalWatch{
		ExternalWatchInput: assistantwire.ExternalWatchInput{
			Title:       "Release watch",
			Instruction: "Summarize it",
		},
	}
	work := assistantwire.ExternalInboxWork{
		ExternalInboxEvent: assistantwire.ExternalInboxEvent{
			Key:     "evt-1",
			Ref:     assistantwire.ExternalRef{Provider: "github", Container: assistantwire.ExternalRefNode{Kind: "repository", ID: "example/repo"}},
			Senders: []string{"  ", "Alice"},
			Title:   "v1.0",
			Summary: "Ready",
			URL:     "https://github.com/example/repo/releases/1",
		},
	}
	msg, src := inboxview.WatchWakeMessage(i18n.Lang("en"), "en", watch, work)
	if msg.Language != "en" || msg.Event != "evt-1" || msg.WatchTitle != "Release watch" || msg.Instruction != "Summarize it" || msg.Sender != "Alice" || msg.Title != "v1.0" || msg.Summary != "Ready" || msg.URL != "https://github.com/example/repo/releases/1" {
		t.Fatalf("message = %+v", msg)
	}
	if msg.Source == "" {
		t.Fatal("expected non-empty source label")
	}
	if src == nil || src.Kind != proto.SourceFollowup || src.Title != "Release watch" {
		t.Fatalf("msgSource = %+v", src)
	}
	watch.Title = ""
	_, srcFallback := inboxview.WatchWakeMessage(i18n.Lang("en"), "en", watch, work)
	if srcFallback.Title != "v1.0" {
		t.Fatalf("fallback msgSource title = %q, want v1.0", srcFallback.Title)
	}
}

func TestWatchMentionDirectMessagesLabelReadsOnlyTheDirectMessagesTerm(t *testing.T) {
	for _, term := range []string{"dm", "@DM", " Dm "} {
		if label, ok := inboxview.WatchMentionDirectMessagesLabel(i18n.Lang("en"), term); !ok || label != "direct messages" {
			t.Errorf("%q = %q/%v, want direct messages/true", term, label, ok)
		}
	}
	for _, term := range []string{"me", "all", "@alice", "dms", "direct", ""} {
		if label, ok := inboxview.WatchMentionDirectMessagesLabel(i18n.Lang("en"), term); ok {
			t.Errorf("%q read as the direct messages term %q", term, label)
		}
	}
	for _, l := range []i18n.Lang{"zh-Hans", "ja"} {
		if label, ok := inboxview.WatchMentionDirectMessagesLabel(l, "dm"); !ok || label == "" || label == "direct messages" {
			t.Errorf("%s label = %q/%v, want a localized label", l, label, ok)
		}
	}
}
