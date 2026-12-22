package historyadapt

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"

	"github.com/nwverse/persona/server/extensions/knowledge-history"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bgjobwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/knowledgeuihost"
)

type binding struct{ *kbhistory.Driver }

// New binds one shared driver to the manager's existing archive, connector
// calls and catalogs. No host handle crosses the extension socket.
func New(h knowledgeuihost.Host) knowledgeuihost.Layer {
	return binding{kbhistory.NewDriver(source{
		Host:     h,
		pressure: &pressureTracker{},
		sysProbe: kbhistory.ProbeSystemPressure,
	}, rand.Text())}
}

// ChatsProblem says why Chats failed.
func (binding) ChatsProblem(err error, lang i18n.Lang) (string, string) {
	var h *kbhistory.Halt
	switch {
	case errors.Is(err, kbhistory.ErrUnavailable):
		return "no_history", ""
	case errors.As(err, &h):
		return "stopped", h.ReasonText(catalog(lang))
	}
	return "failed", kbhistory.ErrCode(err)
}

// hostPressureSource is an optional capability on knowledgeuihost.Host reporting
// live foreground DB pool and foreground request counters.
type hostPressureSource interface {
	HostPressure(ctx context.Context) (fgWaiting int64, fgUtil int, saturatedTotal int64, lockNotAvailTotal int64, fgActive int64)
}

type pressureTracker struct {
	mu               sync.Mutex
	seen             bool
	lastSaturated    int64
	lastLockNotAvail int64
}

func (p *pressureTracker) deltas(saturatedTotal, lockNotAvailTotal int64) (satDelta, lockDelta int64) {
	if p == nil {
		return 0, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.seen {
		p.seen = true
		p.lastSaturated = saturatedTotal
		p.lastLockNotAvail = lockNotAvailTotal
		return 0, 0
	}
	if saturatedTotal > p.lastSaturated {
		satDelta = saturatedTotal - p.lastSaturated
	}
	if lockNotAvailTotal > p.lastLockNotAvail {
		lockDelta = lockNotAvailTotal - p.lastLockNotAvail
	}
	p.lastSaturated = saturatedTotal
	p.lastLockNotAvail = lockNotAvailTotal
	return satDelta, lockDelta
}

// source adapts host services without carrying driver state.
type source struct {
	knowledgeuihost.Host
	pressure *pressureTracker
	sysProbe func(context.Context) kbhistory.PressureSnapshot
}

func (s source) PressureSnapshot(ctx context.Context) kbhistory.PressureSnapshot {
	if pp, ok := s.Host.(kbhistory.PressureProvider); ok {
		return pp.PressureSnapshot(ctx)
	}
	hp, ok := s.Host.(hostPressureSource)
	if !ok {
		return kbhistory.PressureSnapshot{}
	}
	var snap kbhistory.PressureSnapshot
	if s.sysProbe != nil {
		snap = s.sysProbe(ctx)
	}
	fgWaiting, fgUtil, satTotal, lockTotal, fgActive := hp.HostPressure(ctx)
	satDelta, lockDelta := s.pressure.deltas(satTotal, lockTotal)
	snap.DBForegroundWaiting = fgWaiting
	snap.DBForegroundUtilization = fgUtil
	snap.DBPoolSaturatedDelta = satDelta
	snap.DBLockContentionDelta = lockDelta
	snap.ForegroundActive = fgActive
	return snap
}

func (s source) Assets(ctx context.Context) (kbhistory.Assets, error) {
	return open(s.HistoryAssets(ctx))
}
func (s source) Language(ctx context.Context) kbhistory.Language { return catalog(s.Lang(ctx)) }
func (s source) Stopped(ctx context.Context, src string, why kbhistory.Reason) {
	s.JobWake(src)
	lang := s.Lang(ctx)
	title, body := "assistant-kb_history.stopped_title", "assistant-kb_history.stopped_body"
	reason := kbhistory.ReasonText(catalog(lang), why)
	switch why.Code {
	case "not_approved":
		title, body = "assistant-kb_history.plan_changed_title", "assistant-kb_history.approval_needed_body"
	case "no_plan", "plan_gone":
		title, body = "assistant-kb_history.plan_changed_title", "assistant-kb_history.resume_no_plan"
	case "plan_unreadable":
		body = "assistant-kb_history.plan_unreadable"
	case "plan_changed":
		title, body = "assistant-kb_history.plan_changed_title", "assistant-kb_history.plan_changed_body"
	}
	s.Notify(ctx, i18n.T(lang, title), i18n.T(lang, body, i18n.Args{"source": src, "reason": reason, "count": why.Args["count"]}))
}

func (s source) Archives(ctx context.Context) ([]assistantwire.ArchiveSource, error) {
	return result(s.Host.Archives(ctx))
}

func (s source) Chats(ctx context.Context, id string) ([]connectorwire.HistoryChat, error) {
	return result(s.Host.HistoryChats(ctx, id))
}

func (s source) Page(ctx context.Context, id string, q connectorwire.HistoryQuery) (connectorwire.HistoryPage, error) {
	return result(s.Host.HistoryPage(ctx, id, q))
}

func (s source) Anchors(ctx context.Context, id string, q connectorwire.HistoryAnchorsQuery) (connectorwire.HistoryAnchors, error) {
	return result(s.Host.HistoryAnchors(ctx, id, q))
}

func (s source) Media(ctx context.Context, id, ref string) (connectorwire.Media, error) {
	return result(s.Host.ArchiveMedia(ctx, id, ref))
}

// JobSnapshots translates the standalone driver's projection at the module boundary.
func (b binding) JobSnapshots(ctx context.Context) []bgjobwire.JobSnapshot {
	raw := b.Driver.JobSnapshots(ctx)
	if raw == nil {
		return nil
	}
	out := make([]bgjobwire.JobSnapshot, len(raw))
	for i, j := range raw {
		out[i] = bgjobwire.JobSnapshot{JobKey: j.JobKey, State: bgjobwire.JobState(j.State), ApprovedAt: j.ApprovedAt, ProgressAt: j.ProgressAt, Cursor: j.Cursor, Processed: j.Processed, Total: j.Total, ResumeAt: j.ResumeAt, Since: j.Since, ReasonCode: j.ReasonCode, Summary: j.Summary, ActionHint: j.ActionHint, Expected: j.Expected}
	}
	return out
}
