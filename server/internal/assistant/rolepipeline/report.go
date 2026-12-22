package rolepipeline

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// reportReceipt builds the receipt an agent report feeds into the active stage.
func reportReceipt(p *assistantwire.RolePipeline, machine, session, kind, head, artifactRef, verdict, summary string, findings, evidence []string) (assistantwire.RolePipelineReceipt, error) {
	receiptKind := assistantwire.RoleReceiptDone
	if kind == upReportBlocked {
		receiptKind = assistantwire.RoleReceiptBlocked
	}
	in := assistantwire.RolePipelineReceipt{
		StageIndex: p.Current, Kind: receiptKind, Head: head, ArtifactRef: artifactRef, Verdict: verdict,
		Summary: summary, Findings: append(append([]string{}, findings...), evidence...),
	}
	var err error
	in.SeatRole, err = Reporter(p, machine, session)
	return in, err
}

const (
	upReportDone    = "done"
	upReportBlocked = "blocked"
)

// HandleReport feeds a report_to_supervisor receipt into an active pipeline and reports its outcome.
func HandleReport(ctx context.Context, h PersonalHost, machine, session, kind, head, artifactRef, verdict, summary string,
	findings, evidence []string, now time.Time) ReportOutcome {
	if !h.On(ctx) {
		return ReportOutcome{}
	}
	p, err := h.Load(ctx)
	if err != nil {
		return ReportOutcome{Note: "Collaboration pipeline: could not read its state: " + err.Error(), Handled: true, Refused: true}
	}
	if p == nil || (p.State != assistantwire.RolePipelineRunning && p.State != assistantwire.RolePipelineStateRework) {
		return ReportOutcome{}
	}
	if PersonalStage(p) {
		return ReportOutcome{Handled: true, Refused: true, Note: "This stage is assigned to a personal Agent."}
	}
	if kind != upReportDone && kind != upReportBlocked {
		return ReportOutcome{}
	}
	in, err := reportReceipt(p, machine, session, kind, head, artifactRef, verdict, summary, findings, evidence)
	if err != nil {
		return ReportOutcome{Note: err.Error(), Handled: true, Refused: true}
	}
	expected := ReportRevision(p, in)
	saved, decision, err := ApplyReceipt(
		func() (*assistantwire.RolePipeline, error) {
			cur, err := h.Load(ctx)
			if err != nil || cur == nil {
				return cur, err
			}
			return cur, CheckTurn(cur, "")
		},
		func(p *assistantwire.RolePipeline, expected int64, now time.Time) (*assistantwire.RolePipeline, error) {
			return h.Save(ctx, p, expected, now)
		}, in, expected, now)
	if err != nil {
		return ReportOutcome{Note: "Collaboration pipeline: receipt not accepted: " + err.Error(), Handled: true, Refused: true}
	}
	if ShouldReleaseSeats(saved, in.StageIndex, decision) {
		for _, seat := range saved.Stages[in.StageIndex].VerifySeats {
			if seat.MachineID != "" && seat.SessionID != "" {
				h.Release(ctx, seat.MachineID, seat.SessionID)
			}
		}
	}
	h.Advance(ctx, saved, decision, now)
	return OutcomeFor(decision, in.SeatRole)
}
