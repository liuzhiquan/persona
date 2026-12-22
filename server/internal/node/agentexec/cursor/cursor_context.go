package cursor

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// Cursor ACP context observation, token estimation, PreCompact calibration, and ~75% early warning.
//
// Cursor's ACP protocol (cursor-agent 2026.12.x) exposes no token usage in session/prompt or
// session/update and offers no compact/summarize RPC. Cursor auto-summarizes server-side at ~90%
// of the context window and fires the PreCompact hook only when compaction actually starts.
// Persona therefore estimates Cursor ACP context usage from the session's items, calibrates the
// estimator whenever PreCompact reports ground-truth tokens/window, emits a one-shot early warning
// at ContextWarnShare (0.75) telling the user Cursor will auto-summarize around 90%, and resets
// the warning gate after compaction or in a new session.

const (
	// ContextWarnShare is the early-warning threshold for Cursor ACP sessions.
	// Kept independent of proto.ContextNearlyFullShare (0.85) so Claude/Codex compaction is unaffected.
	ContextWarnShare = 0.75

	// DefaultContextWindow is the conservative fallback window when neither PreCompact,
	// ACP configOptions, nor model lookup yields a context window (e.g. Cursor's "auto" model).
	DefaultContextWindow = 200_000

	cursorItemEnvelopeTokens      = 16
	cursorImageTokensEstimate     = 1600
	cursorCalibrationMinRawTokens = 1000
	CalibrationMinRatio           = 0.5
	CalibrationMaxRatio           = 4.0
)

// PreCompactSnapshot holds the latest observed PreCompact ground truth for one Cursor conversation UUID.
type PreCompactSnapshot struct {
	conversationID      string
	trigger             string
	contextUsagePercent float64
	contextTokens       int
	contextWindowSize   int
	messageCount        int
	messagesToCompact   int
	isFirstCompaction   bool
	compactions         int
	calibrationRatio    float64
	observedAt          time.Time
}

// NewPreCompactSnapshot builds an immutable PreCompactSnapshot value for bridge consumption.
func NewPreCompactSnapshot(
	conversationID, trigger string,
	contextUsagePercent float64,
	contextTokens, contextWindowSize, messageCount, messagesToCompact int,
	isFirstCompaction bool,
	compactions int,
	calibrationRatio float64,
	observedAt time.Time,
) PreCompactSnapshot {
	return PreCompactSnapshot{
		conversationID:      strings.ToLower(strings.TrimSpace(conversationID)),
		trigger:             trigger,
		contextUsagePercent: contextUsagePercent,
		contextTokens:       contextTokens,
		contextWindowSize:   contextWindowSize,
		messageCount:        messageCount,
		messagesToCompact:   messagesToCompact,
		isFirstCompaction:   isFirstCompaction,
		compactions:         compactions,
		calibrationRatio:    calibrationRatio,
		observedAt:          observedAt,
	}
}

// estimateTextTokens approximates LLM token count for text: ~4 ASCII bytes per token,
// ~1 non-ASCII rune (e.g. CJK character) per token.
func estimateTextTokens(s string) int {
	if s == "" {
		return 0
	}
	asciiBytes := 0
	nonASCIIRunes := 0
	for _, r := range s {
		if r < 128 {
			asciiBytes++
		} else {
			nonASCIIRunes++
		}
	}
	est := asciiBytes/4 + nonASCIIRunes
	if est == 0 {
		return 1
	}
	return est
}

// estimateCursorItemsTokens estimates raw token count for Cursor ACP session items starting at startIdx.
// System notice items (including Persona's own warnings and compaction notices) are excluded.
func estimateCursorItemsTokens(items []proto.Item, startIdx int) int {
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx >= len(items) {
		return 0
	}
	total := 0
	for _, it := range items[startIdx:] {
		if it.Role == "system" && it.Kind == proto.KindNotice {
			continue
		}
		total += cursorItemEnvelopeTokens
		if it.Kind == proto.KindImage {
			total += cursorImageTokensEstimate
		}
		total += estimateTextTokens(it.Text)
		total += estimateTextTokens(it.ToolName)
		total += estimateTextTokens(string(it.ToolInput))
	}
	return total
}

// parseCursorContextOption parses ACP context config option values such as "200k", "300k", "1m", "1000000".
func parseCursorContextOption(raw string) int {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0
	}
	mult := 1
	switch {
	case strings.HasSuffix(s, "m"):
		mult = 1_000_000
		s = strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "k"):
		mult = 1_000
		s = strings.TrimSuffix(s, "k")
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && f > 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return int(math.Round(f * float64(mult)))
	}
	return 0
}

// ResolveContextWindow returns the best-known context window for a Cursor ACP session:
// PreCompact ground truth > ACP context config option > known model window > conservative default.
func ResolveContextWindow(lookup func(model string, recorded, used int) int, model, acpContext string, recordedWindow, used int) int {
	if recordedWindow > 0 {
		return recordedWindow
	}
	if w := parseCursorContextOption(acpContext); w > 0 {
		return w
	}
	if lookup != nil {
		if w := lookup(model, 0, used); w > 0 {
			return w
		}
	}
	return DefaultContextWindow
}

// cursorContextShouldWarn reports whether estimated context usage has reached the 75% early-warning share.
func cursorContextShouldWarn(used, window int) bool {
	return window > 0 && used > 0 && float64(used) >= ContextWarnShare*float64(window)
}

// cursorCalibrationFactor computes a bounded multiplier aligning raw item estimates with PreCompact ground truth.
func cursorCalibrationFactor(actualTokens, rawEstimate int) float64 {
	if actualTokens <= 0 || rawEstimate < cursorCalibrationMinRawTokens {
		return 0
	}
	ratio := float64(actualTokens) / float64(rawEstimate)
	if ratio < CalibrationMinRatio {
		return CalibrationMinRatio
	}
	if ratio > CalibrationMaxRatio {
		return CalibrationMaxRatio
	}
	return ratio
}

// cursorPostCompactTokens estimates residual context tokens immediately after Cursor auto/manual compaction
// (system prompt + summary + uncompacted tail), bounded well below the 75% warning threshold.
func cursorPostCompactTokens(actualTokens, window, messageCount, messagesToCompact int) int {
	if actualTokens <= 0 {
		return 0
	}
	est := actualTokens / 5
	if messageCount > 0 && messagesToCompact > 0 && messagesToCompact < messageCount {
		remaining := messageCount - messagesToCompact
		est = actualTokens * remaining / messageCount
	}
	if window > 0 {
		capTokens := window / 4
		if est > capTokens {
			est = capTokens
		}
	}
	if est < 0 {
		return 0
	}
	return est
}

func formatCursorTokenCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%dk", int(math.Round(float64(n)/1_000)))
	default:
		return strconv.Itoa(n)
	}
}

func cursorEarlyWarningNotice(used, window int) proto.Item {
	pct := 0
	if window > 0 {
		pct = min(int(math.Round(float64(used)*100/float64(window))), 100)
	}
	text := i18n.T(i18n.Default, "node-cursor.context_early_warning", i18n.Args{
		"percent": strconv.Itoa(pct),
		"used":    formatCursorTokenCount(used),
		"window":  formatCursorTokenCount(window),
	})
	return proto.Item{
		Role: "system",
		Kind: proto.KindNotice,
		Text: text,
	}
}

func cursorPreCompactNotice(snap PreCompactSnapshot) proto.Item {
	pct := int(math.Round(snap.contextUsagePercent))
	if pct <= 0 && snap.contextTokens > 0 && snap.contextWindowSize > 0 {
		pct = int(math.Round(float64(snap.contextTokens) * 100 / float64(snap.contextWindowSize)))
	}
	key := "node-cursor.precompact_observed_auto"
	if strings.EqualFold(snap.trigger, "manual") {
		key = "node-cursor.precompact_observed_manual"
	}
	text := i18n.T(i18n.Default, key, i18n.Args{
		"percent": strconv.Itoa(pct),
		"used":    formatCursorTokenCount(snap.contextTokens),
		"window":  formatCursorTokenCount(snap.contextWindowSize),
	})
	var compact *proto.Compact
	if snap.contextTokens > 0 || snap.trigger != "" {
		compact = &proto.Compact{
			Trigger:   snap.trigger,
			PreTokens: snap.contextTokens,
		}
	}
	return proto.Item{
		Role:    "system",
		Kind:    proto.KindNotice,
		Text:    text,
		Compact: compact,
	}
}

// syncPreCompactSnapshotLocked applies a node-level PreCompact snapshot to a Cursor ACP session
// (e.g. after session/load or reconnect) without emitting a duplicate notice. s.mu is held.
func (s *cursorACPSession) syncPreCompactSnapshotLocked(snap PreCompactSnapshot) {
	if snap.contextWindowSize > 0 {
		s.recordedWindow = snap.contextWindowSize
	}
	if snap.compactions > s.compactions {
		s.compactions = snap.compactions
	}
	if snap.calibrationRatio >= CalibrationMinRatio && snap.calibrationRatio <= CalibrationMaxRatio {
		s.calibrationRatio = snap.calibrationRatio
	}
	cp := snap
	s.lastPreCompact = &cp
}

// updateContextUsageLocked recomputes the session's estimated context_tokens and context_window
// from items since the latest compaction anchor, scaled by any PreCompact calibration ratio.
// s.mu is held.
func (s *cursorACPSession) updateContextUsageLocked(lookup func(model string, recorded, used int) int) (used, window int) {
	raw := estimateCursorItemsTokens(s.items, s.compactedItemIdx)
	scaled := raw
	if s.calibrationRatio > 0 && raw > 0 {
		scaled = int(math.Round(float64(raw) * s.calibrationRatio))
	}
	used = s.postCompactBase + scaled
	if used <= 0 {
		s.contextTokens = 0
		if s.recordedWindow > 0 {
			s.contextWindow = s.recordedWindow
		}
		return 0, s.contextWindow
	}
	window = ResolveContextWindow(lookup, s.model, s.acpContext, s.recordedWindow, used)
	s.contextTokens = used
	s.contextWindow = window
	return used, window
}

// maybeEmitContextWarningLocked updates estimated context usage and, if usage crosses
// ContextWarnShare (0.75) for the first time since session start or last compaction,
// appends a one-shot system notice to s.items and returns it for live push. s.mu is held.
func (s *cursorACPSession) maybeEmitContextWarningLocked(lookup func(model string, recorded, used int) int) (proto.Item, bool) {
	used, window := s.updateContextUsageLocked(lookup)
	if !cursorContextShouldWarn(used, window) || s.contextWarned {
		return proto.Item{}, false
	}
	s.contextWarned = true
	notice := s.appendItemLocked(cursorEarlyWarningNotice(used, window))
	return notice, true
}

// HandlePreCompact routes a node-level PreCompact hook observation to the live Cursor ACP session
// matching conv (lowercase UUID). It calibrates the estimator from ground-truth tokens, advances the
// post-compaction anchor, resets the 75% warning gate, appends a compaction notice, and pushes updates.
// Returns the newly computed calibration ratio (> 0) when calibrated, or 0 otherwise.
func (b *cursorACPBridge) HandlePreCompact(conv string, snap PreCompactSnapshot) float64 {
	if b == nil {
		return 0
	}
	sid := cursorIDPrefix + strings.ToLower(strings.TrimSpace(conv))
	b.mu.Lock()
	s := b.sessions[sid]
	b.mu.Unlock()
	if s == nil {
		return 0
	}

	s.mu.Lock()
	raw := estimateCursorItemsTokens(s.items, s.compactedItemIdx)
	ratio := cursorCalibrationFactor(snap.contextTokens, raw)
	if ratio > 0 {
		s.calibrationRatio = ratio
	}
	if snap.contextWindowSize > 0 {
		s.recordedWindow = snap.contextWindowSize
	}
	if snap.compactions > s.compactions {
		s.compactions = snap.compactions
	} else {
		s.compactions++
	}
	cp := snap
	s.lastPreCompact = &cp
	s.compactedItemIdx = len(s.items)
	window := ResolveContextWindow(b.contextWindowLookup, s.model, s.acpContext, s.recordedWindow, snap.contextTokens)
	s.postCompactBase = cursorPostCompactTokens(snap.contextTokens, window, snap.messageCount, snap.messagesToCompact)
	s.contextWarned = false
	s.contextTokens = s.postCompactBase
	s.contextWindow = window
	notice := s.appendItemLocked(cursorPreCompactNotice(snap))
	history := s.historyTokenLocked()
	s.updatedAt = time.Now().UTC()
	s.mu.Unlock()

	b.pushItems(s.id, []proto.Item{notice}, history)
	b.wakeSoon()
	return ratio
}
