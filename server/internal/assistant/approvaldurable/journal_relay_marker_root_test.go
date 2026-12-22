package approvaldurable_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/approvaldurable"
	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/assistant/relayfold"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	rootApprovalResultFrom = "approval-result-"
	rootAskAnswerTool      = "ask_answer"
)

// rootRelayMsg carries the fields this test uses from the root relay message.
// The identity projection is the same one relay_once.go applies.
type rootRelayMsg struct {
	From                 string
	Tool                 string
	Text                 string
	ApprovalResultMarker string
}

func (m rootRelayMsg) identity() relayfold.Identity {
	return relayfold.NewIdentity("", m.From, m.Tool, "", time.Time{}, m.Text, false, "")
}

func rootRelayMsgID(to string, m rootRelayMsg) string {
	return relayfold.MessageID(to, m.identity())
}

func rootRelayDeliveryText(m rootRelayMsg) string {
	if m.ApprovalResultMarker != "" {
		return m.ApprovalResultMarker + "\n" + m.Text
	}
	return m.Text
}

func TestApprovalResultRelayMarkerLeavesJournalBodyAndIdentityIntact(t *testing.T) {
	const id = "ix_test"
	const summary = "Example command argument: opaque fixture value"
	const detail = "The owner declined the operation."
	for _, tc := range []struct{ kind, status, body, wantState string }{
		{proto.IxPermission, "denied", cardpolicy.ApprovalResultTextWithSummary(id, "denied", summary, detail), "approval_denied"},
		{proto.IxPermission, "cancelled", cardpolicy.ApprovalResultTextWithSummary(id, "cancelled", summary, detail), "approval_cancelled"},
		{proto.IxPermission, "cancelled", cardpolicy.ApprovalResultTextWithSummary(id, "cancelled", summary, prompts.ApprovalRestartCancelledText), "approval_invalidated"},
		{proto.IxPermission, "expired", cardpolicy.ApprovalResultTextWithSummary(id, "expired", summary, detail), "approval_expired"},
		{proto.IxQuestion, "cancelled", cardpolicy.QuestionInvalidationText(id, summary), "approval_question_invalidated"},
	} {
		t.Run(tc.wantState, func(t *testing.T) {
			entry := approvaldurable.JournalEntry{ID: id, Kind: tc.kind, Status: tc.status, Summary: summary, Result: tc.body}
			old := rootRelayMsg{From: rootApprovalResultFrom + id, Tool: rootAskAnswerTool, Text: entry.Result}
			marked := old
			marked.ApprovalResultMarker = entry.ResultMarker()
			if marked.ApprovalResultMarker == "" || strings.Contains(marked.ApprovalResultMarker, summary) {
				t.Fatalf("invalid display metadata: %q", marked.ApprovalResultMarker)
			}
			if rootRelayMsgID("s1", marked) != rootRelayMsgID("s1", old) {
				t.Fatal("markup changed the delivery identity")
			}
			text := rootRelayDeliveryText(marked)
			in := prompts.ParseInjected(text)
			if in == nil || in.State != tc.wantState || in.Detail != tc.body || prompts.ApprovalResultBody(text) != tc.body {
				t.Fatalf("relayed result %q parsed as %+v", text, in)
			}
		})
	}
}
