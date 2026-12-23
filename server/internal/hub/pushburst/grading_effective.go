// grading_effective.go is the pure push-grading evaluation and decision projection: level
// normalization, the neutral outcome evaluator, the legacy intercept-reason adapter, notify_user
// level derivation, the wire projection and the composed attention/grading decision. It mutates no
// state and reads no clock beyond the caller-supplied now; the hub root keeps the Pusher, the
// attention mode source and the persistent intercept boundary.
package pushburst

import (
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Neutral outcomes used by the versioned push grading evaluator. The current live boundary keeps
// its persisted intercept reasons; LegacyGradingReason is the only place that translates the two vocabularies.
const (
	OutcomeHeld     = "held"
	OutcomeSilenced = "silenced"
	OutcomeDeduped  = "deduped"
)

// Legacy intercept reasons the live delivery boundary persists. They stay byte-identical to the
// hub root's historical constants, which alias these values.
const (
	LegacyReasonP1    = "ln_p1_held"
	LegacyReasonP2    = "ln_p2_silent"
	LegacyReasonDedup = "ln_dedup_12h"
)

// AttentionSource is the attribution the decision carries when owner attention mode decides it.
const AttentionSource = "attention"

type outcome struct {
	Allow  bool
	Level  string
	Reason string
}

// GradingOutcome is one pure evaluator verdict; it aliases the unexported record so the library adds no
// exported-field record to the domain ratchet.
type GradingOutcome = outcome

// Policy is the urgency and context the pure grader reads from one alert push. It is the
// package-neutral projection of the hub root's larger pushPolicy; the root converts at the seam.
type policy struct {
	Kind              string
	Level             string
	RelatedKey        string
	Depth             string
	Track             string
	MachineID         string
	SessionID         string
	Manager           string
	Done              bool
	System            bool
	Asked             bool
	DerivedLevel      bool
	MainConv          bool
	ScheduledBriefing bool
	UnverifiedP0      bool
	GateClass         assistantwire.PushGateClass
}

// Policy is the pure grader's policy projection.
type Policy = policy

// NormalizeLevel collapses any level to P0/P2 or the default P1.
func NormalizeLevel(level string) string {
	switch level {
	case assistantwire.LevelP0, assistantwire.LevelP2:
		return level
	default:
		return assistantwire.LevelP1
	}
}

// LevelFor derives the urgency of a manager notification that named no level itself, from its kind.
func LevelFor(kind, given string) string {
	if given != "" {
		return given
	}
	switch kind {
	case assistantwire.NotifyInput, assistantwire.NotifyDecide, assistantwire.NotifyReply:
		// A card or a decision: something only the owner can answer now.
		return assistantwire.LevelP0
	case assistantwire.NotifyDone:
		// A turn that finished: background news.
		return assistantwire.LevelP2
	default:
		// notify_user and the assistant's own alerts: worth knowing, not urgent.
		return assistantwire.LevelP1
	}
}

// notifyUserP0Unverified reports whether p claims P0 urgency from model self-report rather than a server-verified
// decision, subscription, urgent source, system alert, or scheduled briefing. Such a claim is downgraded to P1 and
// held by the gate instead of bypassing the decision-rights gate or push grading.
//
// The explicit UnverifiedP0 marker is authoritative for a current manager, including when its gate class is silent
// or when grading actions would push the downgraded P1. Older managers omit it: the compatibility heuristic below
// still catches a bare notify_user P0, but an older manager's P0 that already carries GateClass=urgent is
// indistinguishable on the wire from a server-produced urgent_call fallback P0, so it stays trusted as urgent.
func notifyUserP0Unverified(p Policy) bool {
	if p.Kind != assistantwire.NotifyPush || !p.Asked || p.System || p.ScheduledBriefing {
		return false
	}
	if p.UnverifiedP0 {
		return true
	}
	if p.DerivedLevel || p.Level != assistantwire.LevelP0 {
		return false
	}
	switch p.GateClass {
	case assistantwire.PushGateDecision, assistantwire.PushGateSubscribed, assistantwire.PushGateUrgent:
		return false
	}
	return true
}

func policyInputLevel(p Policy) string {
	level := NormalizeLevel(LevelFor(p.Kind, p.Level))
	if p.System {
		level = assistantwire.LevelP0
	} else if p.Done && p.Level == "" {
		level = assistantwire.LevelP2
	}
	if notifyUserP0Unverified(p) {
		level = assistantwire.LevelP1
	}
	return level
}

// DecisionGateHeldReason returns the held reason when push grading and owner attention modes are off
// and the push does not qualify under the default "only ring what needs the owner" gate (owner
// decisions, owner-subscribed alerts/reminders, server-verified urgent sources, or system alerts).
func DecisionGateHeldReason(p Policy) string {
	if p.System {
		return ""
	}
	if notifyUserP0Unverified(p) {
		return assistantwire.PushHeldDecisionGate
	}
	switch p.GateClass {
	case assistantwire.PushGateDecision, assistantwire.PushGateSubscribed, assistantwire.PushGateUrgent:
		return ""
	case assistantwire.PushGateSilent:
		return assistantwire.PushHeldDecisionGate
	}
	// Empty GateClass (older manager, extension /api/v1/notify, or direct hub caller): fail closed for
	// explicit notify_user alerts, including a self-declared P0, while preserving cards, done/water
	// alerts, and HTTP /api/v1/notify.
	if p.Kind == assistantwire.NotifyPush && p.Asked {
		return assistantwire.PushHeldDecisionGate
	}
	return ""
}

// EvaluateGradingEffective applies the versioned effective configuration without mutating notification,
// dedup, intercept, or delivery state. Attention composition and main-conversation level derivation
// remain at the existing live and preview boundaries.
func EvaluateGradingEffective(
	now time.Time,
	cfg GradingEffective,
	policy Policy,
	lastAlert map[string]time.Time,
) GradingOutcome {
	return evaluateGradingWithLevel(now, cfg, policy, policyInputLevel(policy), lastAlert)
}

func evaluateGradingWithLevel(
	now time.Time,
	cfg GradingEffective,
	policy Policy,
	level string,
	lastAlert map[string]time.Time,
) GradingOutcome {
	outcome := GradingOutcome{Allow: true, Level: level}
	if policy.UnverifiedP0 && notifyUserP0Unverified(policy) {
		outcome.Allow = false
		outcome.Reason = OutcomeHeld
		return outcome
	}
	if policy.System || policy.ScheduledBriefing || !cfg.Enabled {
		return outcome
	}

	action := assistantwire.PushGradingActionForLevel(WireGradingEffective(cfg), level)
	if action == assistantwire.PushGradingActionPush {
		// A model-filled P0 without a verified source is downgraded to P1, but even a configured P1=push action
		// must not dispatch it. This is the final interception for managers without the explicit marker too.
		if notifyUserP0Unverified(policy) {
			outcome.Allow = false
			outcome.Reason = OutcomeHeld
			return outcome
		}
		return outcome
	}

	// Versioned level actions are policy configuration rather than the legacy ordered-rule engine.
	// A direct push still bypasses repeat suppression; configured hold and silence preserve the
	// versioned model's dedup-first outcome, which the live adapter maps to the legacy dedup reason.
	key := strings.TrimSpace(policy.RelatedKey)
	if key != "" && !slices.Contains(cfg.DedupExemptLevels, level) {
		if last, ok := lastAlert[key]; ok && now.Sub(last) < cfg.DedupWindow {
			outcome.Allow = false
			outcome.Reason = OutcomeDeduped
			return outcome
		}
	}

	outcome.Allow = false
	switch action {
	case assistantwire.PushGradingActionSilence:
		outcome.Reason = OutcomeSilenced
	default:
		// Configuration validation restricts actions to push, hold, and silence. Keep an unexpected
		// internal value fail-closed rather than delivering it.
		outcome.Reason = OutcomeHeld
	}
	return outcome
}

// LegacyGradingReason translates neutral evaluator outcomes at the current live boundary. Unknown internal
// values fail closed as a held P1 push; the versioned evaluator itself only emits the three neutral
// held outcomes above.
func LegacyGradingReason(reason string) string {
	switch reason {
	case "":
		return ""
	case OutcomeSilenced:
		return LegacyReasonP2
	case OutcomeDeduped:
		return LegacyReasonDedup
	default:
		return LegacyReasonP1
	}
}

// GradingEvaluation is the complete pure grading verdict shared between live delivery
// (applyPushGrading) and read-only preview (POST /api/v1/push/grading/preview). The alias keeps the
// record unexported-shaped so the library adds no exported-field record.
type gradingEvaluation struct {
	Allow          bool
	Hush           bool
	InputLevel     string
	EffectiveLevel string
	Reason         string // neutral ("held", "silenced", "deduped") or attention reason ("attn_*")
	LiveReason     string // persisted intercept reason (legacy adapter for neutral outcomes, or "attn_*")
	Action         string // "push", "hush", "hold", "silence"
	Source         string // "default", "base", "attention", "extension:<id>", "draft"
	DedupHit       bool
	AttentionHeld  bool
}

// GradingEvaluation is the exported name the hub root uses; it aliases the unexported record.
type GradingEvaluation = gradingEvaluation

// ApplyNotifyUserLevel derives the effective level for a NotifyPush (notify_user) alert under cfg
// when grading or attention mode is active. Level-less main-conversation alerts use
// cfg.NotifyUser.Main (default P1) and level-less non-main alerts use cfg.NotifyUser.Others (default
// P1), except server-verified owner-subscribed or one-time owner-requested alerts
// (PushGateSubscribed), which default to P0 unless cfg explicitly overrides notify_user.main /
// notify_user.others. Non-main alerts are capped to no more urgent than cfg.NotifyUser.OthersMax
// when configured.
func ApplyNotifyUserLevel(cfg GradingEffective, attnActive, isMain bool, explicitLevel, derivedLevel string, gateClass assistantwire.PushGateClass) string {
	return assistantwire.ApplyPushGradingNotifyUserLevel(WireGradingEffective(cfg), attnActive, isMain, explicitLevel, derivedLevel, gateClass)
}

// WireGradingEffective exposes only the resolved fields a manager needs to reach the same local notification verdict.
func WireGradingEffective(cfg GradingEffective) assistantwire.PushGradingEffective {
	return assistantwire.PushGradingEffective{
		Enabled: cfg.Enabled,
		Actions: assistantwire.PushGradingActions{
			P0: assistantwire.PushGradingAction(cfg.Actions.P0),
			P1: assistantwire.PushGradingAction(cfg.Actions.P1),
			P2: assistantwire.PushGradingAction(cfg.Actions.P2),
		},
		NotifyUser: assistantwire.PushGradingNotifyUser{
			Main:      cfg.NotifyUser.Main,
			Others:    cfg.NotifyUser.Others,
			OthersMax: cfg.NotifyUser.OthersMax,
		},
		By: cfg.By,
	}
}

// AllowAction projects whether an allowed verdict rings or hushes.
func AllowAction(hush bool) string {
	if hush {
		return "hush"
	}
	return "push"
}

// HoldAction projects a held reason onto the stable action vocabulary.
func HoldAction(reason string) string {
	if reason == OutcomeSilenced || reason == LegacyReasonP2 || reason == assistantwire.AttentionReasonSilent {
		return "silence"
	}
	return "hold"
}

// DecisionSource attributes one non-attention verdict to its configuration source.
func DecisionSource(cfg GradingEffective, outcome GradingOutcome) string {
	enabledBy := cfg.By["enabled"]
	if enabledBy == "" {
		enabledBy = "default"
	}
	if !cfg.Enabled {
		return enabledBy
	}
	if outcome.Reason == OutcomeDeduped {
		if by := cfg.By["dedup_window"]; by != "" && by != "default" {
			return by
		}
		return enabledBy
	}
	if by := cfg.By["actions."+outcome.Level]; by != "" && by != "default" {
		return by
	}
	return enabledBy
}

// AttentionPush is what the attention filter knows of one push. The track counts only from the manager that reports
// the mode (the built-in assistant, whose tracks the focus names): another manager could name the track in focus to
// slip a push past immersive mode, so its pushes carry none.
func AttentionPush(policy Policy, level string) assistantwire.AttentionPush {
	track := ""
	if policy.Manager == assistantwire.AssistantID {
		track = policy.Track
	}
	return assistantwire.AttentionPush{Level: level, Depth: policy.Depth, Track: track, MachineID: policy.MachineID,
		SessionID: policy.SessionID, Done: policy.Done, System: policy.System}
}

// EvaluateGradingDecision composes hub system alerts, notify_user level derivation, active owner attention
// modes, and the pure versioned evaluator without mutating any state. baseCfg is the owner-only
// effective configuration (without an extension layer), ensuring an extension layer can never
// weaken an active owner attention mode via notify_user promotion or actions.
func EvaluateGradingDecision(
	now time.Time,
	cfg GradingEffective,
	baseCfg GradingEffective,
	attn assistantwire.Attention,
	lastAlert map[string]time.Time,
	policy Policy,
) GradingEvaluation {
	inputLevel := policyInputLevel(policy)
	unverifiedP0 := notifyUserP0Unverified(policy)

	// A scheduled briefing's first-turn notify_user or its finished push is the delivery of the
	// briefing itself: push grading, including active attention modes, must not hold or silence it.
	// The policy flag is set only when the assistant marks the notification and push grading is on,
	// so this never weakens the default decision gate.
	if policy.ScheduledBriefing {
		return GradingEvaluation{
			Allow:          true,
			InputLevel:     inputLevel,
			EffectiveLevel: inputLevel,
			Action:         "push",
			Source:         "scheduled_briefing",
		}
	}

	// An explicit unverified-P0 marker is a hard hold: no grading action, extension layer, or attention mode may
	// dispatch it. The manager still overrides the held reason with its quote rejection reason when applicable.
	if policy.UnverifiedP0 && notifyUserP0Unverified(policy) {
		src := cfg.By["enabled"]
		if src == "" {
			src = "default"
		}
		return GradingEvaluation{
			Allow:          false,
			InputLevel:     assistantwire.LevelP1,
			EffectiveLevel: assistantwire.LevelP1,
			Reason:         assistantwire.PushHeldDecisionGate,
			LiveReason:     assistantwire.PushHeldDecisionGate,
			Action:         "hold",
			Source:         src,
		}
	}

	// Hub system alerts (pairing, computer joining) are always P0 and are never modified or held by
	// base push grading config or extension layers.
	if policy.System {
		if attn.Active() {
			v := assistantwire.DecideAttention(attn, AttentionPush(policy, assistantwire.LevelP0))
			if v.Hold {
				return GradingEvaluation{
					Allow:          false,
					InputLevel:     assistantwire.LevelP0,
					EffectiveLevel: assistantwire.LevelP0,
					Reason:         v.Reason,
					LiveReason:     v.Reason,
					Action:         HoldAction(v.Reason),
					Source:         AttentionSource,
					AttentionHeld:  true,
				}
			}
			return GradingEvaluation{
				Allow:          true,
				Hush:           v.Hush,
				InputLevel:     assistantwire.LevelP0,
				EffectiveLevel: assistantwire.LevelP0,
				Action:         AllowAction(v.Hush),
				Source:         AttentionSource,
			}
		}
		src := cfg.By["enabled"]
		if src == "" {
			src = "default"
		}
		return GradingEvaluation{
			Allow:          true,
			InputLevel:     assistantwire.LevelP0,
			EffectiveLevel: assistantwire.LevelP0,
			Action:         "push",
			Source:         src,
		}
	}

	baseLevel := inputLevel
	effectiveLevel := inputLevel
	if policy.Kind == assistantwire.NotifyPush && policy.Asked {
		explicit := policy.Level
		if policy.DerivedLevel {
			explicit = ""
		}
		if notifyUserP0Unverified(policy) {
			explicit = inputLevel
		}
		baseLevel = ApplyNotifyUserLevel(baseCfg, attn.Active(), policy.MainConv, explicit, inputLevel, policy.GateClass)
		effectiveLevel = ApplyNotifyUserLevel(cfg, attn.Active(), policy.MainConv, explicit, inputLevel, policy.GateClass)
	}

	// Active owner attention mode runs first and is never weakened by an extension layer (including
	// notify_user promotion).
	if attn.Active() {
		baseAttn := assistantwire.DecideAttention(attn, AttentionPush(policy, baseLevel))
		if baseAttn.Hold {
			return GradingEvaluation{
				Allow:          false,
				InputLevel:     inputLevel,
				EffectiveLevel: baseLevel,
				Reason:         baseAttn.Reason,
				LiveReason:     baseAttn.Reason,
				Action:         HoldAction(baseAttn.Reason),
				Source:         AttentionSource,
				AttentionHeld:  true,
			}
		}
		effAttn := assistantwire.DecideAttention(attn, AttentionPush(policy, effectiveLevel))
		if effAttn.Hold {
			src := cfg.By["notify_user.others"]
			if policy.MainConv {
				src = cfg.By["notify_user.main"]
			}
			if src == "" || src == "default" {
				src = AttentionSource
			}
			return GradingEvaluation{
				Allow:          false,
				InputLevel:     inputLevel,
				EffectiveLevel: effectiveLevel,
				Reason:         effAttn.Reason,
				LiveReason:     effAttn.Reason,
				Action:         HoldAction(effAttn.Reason),
				Source:         src,
				AttentionHeld:  true,
			}
		}
		if cfg.Enabled {
			evalPolicy := policy
			evalPolicy.Level = effectiveLevel
			outcome := evaluateGradingWithLevel(now, cfg, evalPolicy, effectiveLevel, lastAlert)
			if outcome.Allow && unverifiedP0 {
				outcome.Allow = false
				outcome.Reason = OutcomeHeld
			}
			if !outcome.Allow {
				return GradingEvaluation{
					Allow:          false,
					InputLevel:     inputLevel,
					EffectiveLevel: outcome.Level,
					Reason:         outcome.Reason,
					LiveReason:     LegacyGradingReason(outcome.Reason),
					Action:         HoldAction(outcome.Reason),
					Source:         DecisionSource(cfg, outcome),
					DedupHit:       outcome.Reason == OutcomeDeduped,
				}
			}
		} else if unverifiedP0 {
			return GradingEvaluation{
				Allow:          false,
				InputLevel:     inputLevel,
				EffectiveLevel: effectiveLevel,
				Reason:         assistantwire.PushHeldDecisionGate,
				LiveReason:     assistantwire.PushHeldDecisionGate,
				Action:         "hold",
				Source:         DecisionSource(cfg, GradingOutcome{Level: effectiveLevel}),
			}
		}
		hush := baseAttn.Hush || effAttn.Hush
		return GradingEvaluation{
			Allow:          true,
			Hush:           hush,
			InputLevel:     inputLevel,
			EffectiveLevel: effectiveLevel,
			Action:         AllowAction(hush),
			Source:         AttentionSource,
		}
	}

	if !cfg.Enabled {
		if reason := DecisionGateHeldReason(policy); reason != "" {
			return GradingEvaluation{
				Allow:          false,
				InputLevel:     inputLevel,
				EffectiveLevel: effectiveLevel,
				Reason:         reason,
				LiveReason:     reason,
				Action:         "hold",
				Source:         DecisionSource(cfg, GradingOutcome{Level: effectiveLevel}),
			}
		}
	}

	evalPolicy := policy
	evalPolicy.Level = effectiveLevel
	outcome := evaluateGradingWithLevel(now, cfg, evalPolicy, effectiveLevel, lastAlert)
	if outcome.Allow && unverifiedP0 {
		outcome.Allow = false
		outcome.Reason = OutcomeHeld
	}
	if outcome.Allow {
		return GradingEvaluation{
			Allow:          true,
			InputLevel:     inputLevel,
			EffectiveLevel: outcome.Level,
			Action:         "push",
			Source:         DecisionSource(cfg, outcome),
		}
	}
	return GradingEvaluation{
		Allow:          false,
		InputLevel:     inputLevel,
		EffectiveLevel: outcome.Level,
		Reason:         outcome.Reason,
		LiveReason:     LegacyGradingReason(outcome.Reason),
		Action:         HoldAction(outcome.Reason),
		Source:         DecisionSource(cfg, outcome),
		DedupHit:       outcome.Reason == OutcomeDeduped,
	}
}
