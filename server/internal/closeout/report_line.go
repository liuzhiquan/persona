package closeout

import (
	"cmp"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// Line is the work-state line of a closeout that is not finished: a claim the hub disproved comes first, naming the
// claim; else what the agent says is missing (else what it waits for, else what it did), behind "Not finished", in lang.
func Line(c proto.Closeout, lang i18n.Lang) string {
	if k := c.Checked; k != nil {
		if c.Merged == proto.CloseoutYes && k.Merged == proto.CloseoutNo {
			return i18n.T(lang, "assistant-agents_triage.closeout_not_merged")
		}
		if c.Deployed == proto.CloseoutYes && k.Deployed == proto.CloseoutNo {
			return i18n.T(lang, "assistant-agents_triage.closeout_not_deployed")
		}
	}
	text := cmp.Or(c.Missing, c.Waiting)
	if text == "" && len(c.Did) > 0 {
		text = c.Did[0]
	}
	if text = textfmt.OneLine(text); text == "" {
		return i18n.T(lang, "assistant-agents_triage.closeout_not_finished")
	}
	return textfmt.Clip(i18n.T(lang, "assistant-agents_triage.closeout_not_finished_text", i18n.Args{"text": text}), 60)
}

// Snapshot is the tail of an agent's line in the live snapshot: what its closeout claims of merging and deploying,
// and what the hub found where that differs. It returns nil when there is nothing to say.
func Snapshot(w *proto.WorkState) *prompts.SnapshotAgentCloseout {
	if w == nil || w.Closeout == nil {
		return nil
	}
	c := w.Closeout
	out := prompts.SnapshotAgentCloseout{Merged: c.Merged, Deployed: c.Deployed}
	if k := c.Checked; k != nil {
		if k.Merged != "" && k.Merged != c.Merged {
			out.FoundMerged = k.Merged
		}
		if k.Deployed != "" && k.Deployed != c.Deployed {
			out.FoundDeployed = k.Deployed
		}
	}
	if out == (prompts.SnapshotAgentCloseout{}) {
		return nil
	}
	return &out
}
