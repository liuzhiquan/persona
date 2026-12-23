package fleetview_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/fleetview"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

const rootTimeoutAsk = "Which test framework should the new package use?"

// rootTimeoutQuestion mirrors the fixture used by the root question-timeout suite.
func rootTimeoutQuestion(id, session string, age time.Duration) proto.Interaction {
	asked := time.Now().Add(-age).UTC()
	return proto.Interaction{ID: id, MachineID: "mac", SessionID: session, Kind: proto.IxQuestion,
		ToolName: "AskUserQuestion", ToolUseID: "toolu_" + id,
		Questions: []proto.Question{{Question: rootTimeoutAsk, Header: "Tests",
			Options: []proto.QuestionOption{{Label: "testing"}, {Label: "testify"}}}},
		CreatedAt: asked, ExpiresAt: asked.Add(time.Hour)}
}

func TestQuestionTimeoutClosedCardText(t *testing.T) {
	ix := rootTimeoutQuestion("ix_text", "s1", time.Hour)
	r := proto.Resolution{Answers: map[string]string{rootTimeoutAsk: "go on"}, AnsweredBy: proto.AnsweredByTimeout}
	for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		how := fleetview.AnswerText(l, ix, r)
		got := fleetview.ResolutionText(l, ix, r)
		if got != i18n.T(l, "assistant-feishu_cards.by_timeout", i18n.Args{"how": how}) ||
			got == i18n.T(l, "assistant-feishu_cards.by_other", i18n.Args{"how": how}) || got == how {
			t.Fatalf("%s: %q", l, got)
		}
	}
}
