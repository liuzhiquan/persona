package prompts

import (
	"encoding/json"
	proto "github.com/nwverse/persona-extensions/extensions/voice/internal/hubapi"
	"github.com/nwverse/persona-extensions/extensions/voice/internal/i18n"
	"github.com/nwverse/persona-extensions/extensions/voice/internal/lazyre"
	"io"
	"strings"
)

const (
	approvalResultOpen  = "<persona-approval-result>"
	approvalResultClose = "</persona-approval-result>"
)

const approvalResultID = `[A-Za-z0-9_.:-]+`

// ApprovalRestartCancelledText is the original restart cancellation instruction.
const ApprovalRestartCancelledText = "The assistant restarted, so nothing was applied and the retained operation was cancelled without executing. Ask for a fresh approval card if the change is still wanted."

var (
	approvalResultIDRe     = lazyre.New(`^` + approvalResultID + `$`)
	legacyApprovalResultRe = lazyre.New(`^Approval (` + approvalResultID + `) is ([^.\n]+) and is no longer pending\.(?:\s|$)`)
	legacyQuestionResultRe = lazyre.New(`^Question (` + approvalResultID + `) was cancelled by a restart or upgrade and is no longer pending\.(?:\s|$)`)
	legacyConsumedResultRe = lazyre.New(`^Approval (` + approvalResultID + `) is no longer pending\. Its one-time continuation was already consumed or is no longer available\.(?:\s|$)`)
)

var legacyApprovalStatuses = map[string]string{
	"approved": "approved", "applied": "applied", "covered by a newer Always allow": "covered", "denied": "denied",
	"expired": "expired", "cancelled": "cancelled", "stale and cancelled": "stale", "replaced": "replaced",
	"dismissed": "dismissed", "left with an uncertain execution outcome": "failed", "finished": "finished",
}

type approvalResultMetadata struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
}

func (m approvalResultMetadata) state() string {
	if !approvalResultIDRe.MatchString(m.ID) {
		return ""
	}
	if m.Kind == "question" && m.Status == "invalidated" {
		return "approval_question_invalidated"
	}
	if m.Kind == "approval" {
		switch m.Status {
		case "approved", "applied", "covered", "denied", "expired", "cancelled", "stale", "replaced", "dismissed", "failed", "finished", "consumed", "invalidated":
			return "approval_" + m.Status
		}
	}
	return ""
}

func parseApprovalResultMarker(head, body string) (approvalResultMetadata, bool) {
	var meta approvalResultMetadata
	if !strings.HasPrefix(head, approvalResultOpen) || !strings.HasSuffix(head, approvalResultClose) || strings.TrimSpace(body) == "" {
		return meta, false
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(head, approvalResultOpen), approvalResultClose)
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&meta) != nil || d.Decode(new(any)) != io.EOF {
		return meta, false
	}
	// Re-encoding rejects null, missing or duplicate keys and literal XML tags.
	canonical, _ := json.Marshal(meta)
	return meta, raw == string(canonical) && meta.state() != ""
}

func parseLegacyApprovalResult(text string) *proto.Injected {
	switch {
	case strings.HasPrefix(text, "Question "):
		if m := legacyQuestionResultRe.FindStringSubmatch(text); m != nil {
			return approvalResultInjected("approval_question_invalidated", "", text)
		}
	case strings.HasPrefix(text, "Approval "):
		if legacyConsumedResultRe.MatchString(text) {
			return approvalResultInjected("approval_consumed", "", text)
		}
		if m := legacyApprovalResultRe.FindStringSubmatch(text); m != nil {
			status := legacyApprovalStatuses[m[2]]
			if status == "cancelled" && strings.HasSuffix(text, ApprovalRestartCancelledText) {
				status = "invalidated"
			}
			if status != "" {
				return approvalResultInjected("approval_"+status, "", text)
			}
		}
	}
	return nil
}

func approvalResultInjected(state, summary, body string) *proto.Injected {
	in := &proto.Injected{Kind: proto.InjectedSystem, State: state, Title: summary, Detail: body}
	in.Line = ApprovalResultLine(i18n.ZhHans, in)
	return in
}

// ApprovalResultLine localizes the status and appends any safe display summary.
func ApprovalResultLine(lang i18n.Lang, in *proto.Injected) string {
	line := i18n.T(lang, "injected."+in.State)
	if in.Title != "" {
		return line + " · " + in.Title
	}
	return line
}
