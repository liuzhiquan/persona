package prompts

import (
	"strings"
	"testing"
)

// The /agent source must tell the runtime the final reply is posted back as the
// owner to the same chat, visible to the other party, and must not be re-sent
// with larkx_send. Every owner locale carries the instruction.
func TestChannelMessageOwnerReplyWording(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{
		{"", "以你本人的身份自动贴回这个会话"},
		{"English", "automatically posted back to that same conversation as you yourself"},
		{"日本語", "あなた本人の身分でこの会話に自動的に貼り付けられ"},
	} {
		got := RenderChannelMessage(ChannelMessage{Persona: true, Name: "Lark", OwnerReply: true, Language: tc.lang, Text: "do it"})
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "larkx_send") {
			t.Errorf("owner-reply wording missing for %q: want %q in %s", tc.lang, tc.want, got)
		}
	}
}

// The public-mention template gets the same same-chat prohibition.
func TestMentionMessageOwnerReplyWording(t *testing.T) {
	got := RenderChannelMessage(ChannelMessage{Persona: true, Public: true, Name: "Lark", OwnerReply: true, Text: "do it"})
	if !strings.Contains(got, "以你本人的身份自动贴回该会话") || !strings.Contains(got, "不要再调用 larkx_send") {
		t.Fatalf("mention owner-reply wording missing: %s", got)
	}
}

// Without OwnerReply the private template keeps the historical bot wording and
// gains no duplicate-send instruction (golden tests pin the full bytes too).
func TestChannelMessageDefaultWordingUnchanged(t *testing.T) {
	got := RenderChannelMessage(ChannelMessage{Persona: true, Name: "Example Chat", Text: "hi"})
	if !strings.Contains(got, "以机器人的身份发回Example Chat") {
		t.Fatalf("default bot wording changed: %s", got)
	}
	if strings.Contains(got, "自动贴回这个会话") {
		t.Fatalf("owner-reply block leaked into the default template: %s", got)
	}
}

func TestOwnerReplyChannel(t *testing.T) {
	if !OwnerReplyChannel("larkx") {
		t.Fatal("larkx must be the owner-reply channel")
	}
	for _, id := range []string{"examplechat", "wechat", "feishu", ""} {
		if OwnerReplyChannel(id) {
			t.Fatalf("%q must not use owner-reply wording", id)
		}
	}
	if !OwnerReplyFor("chatmention", true) {
		t.Fatal("declared owner_reply channel must enable owner-reply wording")
	}
	if !OwnerReplyFor("larkx", false) {
		t.Fatal("legacy larkx must keep owner-reply wording")
	}
	if OwnerReplyFor("wechat", false) {
		t.Fatal("undeclared channel must not enable owner-reply wording")
	}
}

func TestDeclaredSendToolsInOwnerReplyPrompt(t *testing.T) {
	for _, public := range []bool{false, true} {
		for _, lang := range []string{"", "English", "日本語"} {
			got := RenderChannelMessage(ChannelMessage{
				Persona:    true,
				Public:     public,
				Name:       "Chat Mention /agent",
				OwnerReply: true,
				SendTools:  []string{"chatmention_send"},
				Language:   lang,
				Text:       "summarize this",
			})
			if !strings.Contains(got, "chatmention_send") {
				t.Errorf("public=%v lang=%q: missing declared send tool chatmention_send in:\n%s", public, lang, got)
			}
			if strings.Contains(got, "larkx_send") {
				t.Errorf("public=%v lang=%q: legacy larkx_send leaked when send_tools declared:\n%s", public, lang, got)
			}
		}
	}
}
