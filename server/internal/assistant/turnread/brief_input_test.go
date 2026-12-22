package turnread_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/channelpace"
	"github.com/nwverse/persona/server/internal/assistant/turnread"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestSelectBriefInput(t *testing.T) {
	owner := proto.Item{Role: "user", Kind: proto.KindText, Text: "What is on my calendar today?"}
	reply := proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Two meetings."}
	wake := proto.Item{Role: "system", Kind: proto.KindNotice, Wake: true, Text: "Background task update"}
	queuedWake := wake
	queuedWake.Queued = true
	continuation := proto.Item{Role: "user", Kind: proto.KindText,
		Text: prompts.MessageSourceText("Choose a compliant alternative.", &proto.MessageSource{Kind: proto.SourceAutoContinue})}
	claudeWake := proto.Item{Role: "user", Kind: proto.KindToolResult, Task: &proto.TaskNote{Status: "completed"}, Wake: true}
	taskNotice := proto.Item{Role: "system", Kind: proto.KindNotice, Task: &proto.TaskNote{Status: "completed"}}
	textWake := proto.Item{Role: "user", Kind: proto.KindText, Wake: true}
	patrol := proto.Item{Role: "user", Kind: proto.KindText, Text: "Run the check.", Source: &proto.MessageSource{Kind: proto.SourcePatrol}}
	relay := proto.Item{Role: "user", Kind: proto.KindText, Text: "From a leader.", Source: &proto.MessageSource{Kind: proto.SourceConversation}}
	contextOnly := proto.Item{Role: "user", Kind: proto.KindText, Text: "<persona-context>snapshot</persona-context>"}

	for _, tc := range []struct {
		name  string
		items []proto.Item
		index int
		kind  string
		words string
	}{
		{"routine", []proto.Item{owner, patrol}, 1, proto.SourcePatrol, ""},
		{"relay", []proto.Item{owner, relay}, 1, proto.SourceConversation, ""},
		{"empty history", nil, -1, "", ""},
		{"autonomous wake followed by policy continuation", []proto.Item{owner, reply, wake, continuation}, 2, "", ""},
		{"Claude task wake without a continuation", []proto.Item{owner, reply, claudeWake}, 0, "", owner.Text},
		{"Claude task wake followed by policy continuation", []proto.Item{owner, reply, claudeWake, continuation}, 2, "", ""},
		{"system notice wake without a continuation", []proto.Item{owner, reply, wake}, 0, "", owner.Text},
		{"policy continuation without a wake", []proto.Item{owner, continuation}, 0, "", owner.Text},
		{"user text wake", []proto.Item{owner, reply, textWake}, 2, "", ""},
		{"owner message after an earlier wake", []proto.Item{wake, owner, continuation}, 1, "", owner.Text},
		{"queued wake in owner turn", []proto.Item{owner, queuedWake, continuation}, 0, "", owner.Text},
		{"finished task notice", []proto.Item{owner, taskNotice}, 0, "", owner.Text},
		{"owner message", []proto.Item{owner}, 0, "", owner.Text},
		{"context only after owner message", []proto.Item{owner, contextOnly}, 0, "", owner.Text},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index, source, words := turnread.SelectBriefInput(tc.items, channelpace.ClipContext)
			kind := ""
			if source != nil {
				kind = source.Kind
			}
			if index != tc.index || kind != tc.kind || words != tc.words {
				t.Fatalf("input = (%d, %q, %q), want (%d, %q, %q)", index, kind, words, tc.index, tc.kind, tc.words)
			}
		})
	}
}

func TestSelectBriefInputOwnerContext(t *testing.T) {
	for input, want := range map[string]string{
		"<persona-context kind=\"context\" title=\"x\" url=\"\">\nSnapshot\n</persona-context>\nThe owner’s question":                               "The owner’s question",
		"<persona-context>\nSnapshot\n</persona-context>\n<persona-context kind=\"doc\">Document</persona-context>\nQuestion":                       "Question",
		"Question\n<persona-context kind=\"context\">\nClipped":                                                                                     "Question",
		"<persona-context kind=\"quote\" title=\"Persona\">\nContains <persona-context> literally\n</persona-context>\n\nFix it":                    "Fix it",
		"<persona-context kind=\"quote\" title=\"Persona\">\nContains <persona-context>x</persona-context>\n</persona-context>\n\nFix it":           "Fix it",
		"<persona-context kind=\"quote\" title=\"Persona\">\nContains &lt;persona-context> and &lt;/persona-context>\n</persona-context>\n\nFix it": "Fix it",
		"Explain the <persona-context> tag":    "Explain the <persona-context> tag",
		"<persona-context> is an unclosed tag": "<persona-context> is an unclosed tag",
	} {
		item := proto.Item{Role: "user", Kind: proto.KindText, Text: input}
		index, source, words := turnread.SelectBriefInput([]proto.Item{item}, channelpace.ClipContext)
		if index != 0 || source != nil || words != want {
			t.Errorf("input for %q = (%d, %+v, %q), want owner text %q", input, index, source, words, want)
		}
	}
}
