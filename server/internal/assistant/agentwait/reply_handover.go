package agentwait

import (
	"encoding/json"
	"time"
)

type replyWakeHandoverTargetWire struct {
	SentAt, BaseUpd, SetAt time.Time
	Input, Label, Outcome  string
	BaseRev                int64
	Saw, Set               bool
	WakeKey                string
}

// ReplyWakeHandoverTarget is the additive wire snapshot of one live reply target.
type ReplyWakeHandoverTarget struct{ wire replyWakeHandoverTargetWire }

// NewReplyWakeHandoverTarget captures one target for manager handover.
func NewReplyWakeHandoverTarget(sentAt, baseUpd, setAt time.Time, input, label, outcome string, baseRev int64, saw, set bool, wakeKey string) ReplyWakeHandoverTarget {
	return ReplyWakeHandoverTarget{wire: replyWakeHandoverTargetWire{SentAt: sentAt, BaseUpd: baseUpd, SetAt: setAt, Input: input, Label: label, Outcome: outcome, BaseRev: baseRev, Saw: saw, Set: set, WakeKey: wakeKey}}
}

func (t ReplyWakeHandoverTarget) SentAt() time.Time            { return t.wire.SentAt }
func (t ReplyWakeHandoverTarget) BaseUpd() time.Time           { return t.wire.BaseUpd }
func (t ReplyWakeHandoverTarget) SetAt() time.Time             { return t.wire.SetAt }
func (t ReplyWakeHandoverTarget) Input() string                { return t.wire.Input }
func (t ReplyWakeHandoverTarget) Label() string                { return t.wire.Label }
func (t ReplyWakeHandoverTarget) Outcome() string              { return t.wire.Outcome }
func (t ReplyWakeHandoverTarget) BaseRev() int64               { return t.wire.BaseRev }
func (t ReplyWakeHandoverTarget) Saw() bool                    { return t.wire.Saw }
func (t ReplyWakeHandoverTarget) Set() bool                    { return t.wire.Set }
func (t ReplyWakeHandoverTarget) WakeKey() string              { return t.wire.WakeKey }
func (t ReplyWakeHandoverTarget) MarshalJSON() ([]byte, error) { return json.Marshal(t.wire) }
func (t *ReplyWakeHandoverTarget) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, &t.wire)
}

type replyWakeHandoverBatchWire struct {
	Targets           map[string]ReplyWakeHandoverTarget
	LastAt            time.Time
	Epoch             uint64
	WakeKey           string
	ReplyWake         ReplyWakeMode `json:",omitzero"`
	ReplyWakeInterval time.Duration
	ReplyWakeDue      time.Time                `json:",omitzero"`
	PolicyBatches     []ReplyWakeHandoverBatch `json:",omitempty"`
}

// ReplyWakeHandoverBatch carries a policy and its fixed deadline between manager writers.
type ReplyWakeHandoverBatch struct{ wire replyWakeHandoverBatchWire }

// NewReplyWakeHandoverBatch captures a complete reply batch and its absolute deadline.
func NewReplyWakeHandoverBatch(targets map[string]ReplyWakeHandoverTarget, lastAt time.Time, epoch uint64, wakeKey string, mode ReplyWakeMode, interval time.Duration, due time.Time) ReplyWakeHandoverBatch {
	return ReplyWakeHandoverBatch{wire: replyWakeHandoverBatchWire{Targets: targets, LastAt: lastAt, Epoch: epoch, WakeKey: wakeKey, ReplyWake: mode, ReplyWakeInterval: interval, ReplyWakeDue: due}}
}

func (b ReplyWakeHandoverBatch) Targets() map[string]ReplyWakeHandoverTarget { return b.wire.Targets }
func (b ReplyWakeHandoverBatch) LastAt() time.Time                           { return b.wire.LastAt }
func (b ReplyWakeHandoverBatch) Epoch() uint64                               { return b.wire.Epoch }
func (b ReplyWakeHandoverBatch) WakeKey() string                             { return b.wire.WakeKey }
func (b ReplyWakeHandoverBatch) ReplyWake() ReplyWakeMode                    { return b.wire.ReplyWake }
func (b ReplyWakeHandoverBatch) ReplyWakeInterval() time.Duration            { return b.wire.ReplyWakeInterval }
func (b ReplyWakeHandoverBatch) ReplyWakeDue() time.Time                     { return b.wire.ReplyWakeDue }
func (b ReplyWakeHandoverBatch) PolicyBatches() []ReplyWakeHandoverBatch     { return b.wire.PolicyBatches }

// WithPolicyBatches preserves additional policies while replacing the legacy immediate payload.
func (b ReplyWakeHandoverBatch) WithPolicyBatches(other []ReplyWakeHandoverBatch) ReplyWakeHandoverBatch {
	b.wire.PolicyBatches = append([]ReplyWakeHandoverBatch{}, other...)
	return b
}

// WithPolicyBatch adds one non-immediate policy without changing the legacy payload.
func (b ReplyWakeHandoverBatch) WithPolicyBatch(other ReplyWakeHandoverBatch) ReplyWakeHandoverBatch {
	b.wire.PolicyBatches = append(append([]ReplyWakeHandoverBatch{}, b.wire.PolicyBatches...), other)
	return b
}

// AllBatches returns the non-empty legacy payload and every additional policy for a new reader.
func (b ReplyWakeHandoverBatch) AllBatches() []ReplyWakeHandoverBatch {
	out := make([]ReplyWakeHandoverBatch, 0, 1+len(b.wire.PolicyBatches))
	if len(b.wire.Targets) > 0 || b.wire.WakeKey != "" {
		out = append(out, b)
	}
	return append(out, b.wire.PolicyBatches...)
}

func (b ReplyWakeHandoverBatch) MarshalJSON() ([]byte, error) { return json.Marshal(b.wire) }
func (b *ReplyWakeHandoverBatch) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, &b.wire)
}

type replyWakeHandoverWire struct {
	Batches map[string]ReplyWakeHandoverBatch
	Handled []byte
}

// ReplyWakeHandover is the versioned participant payload for live reply waits and handled history.
type ReplyWakeHandover struct{ wire replyWakeHandoverWire }

// NewReplyWakeHandover captures the live reply tracker for a writer handover.
func NewReplyWakeHandover(batches map[string]ReplyWakeHandoverBatch, handled []byte) ReplyWakeHandover {
	return ReplyWakeHandover{wire: replyWakeHandoverWire{Batches: batches, Handled: handled}}
}

func (h ReplyWakeHandover) Batches() map[string]ReplyWakeHandoverBatch { return h.wire.Batches }
func (h ReplyWakeHandover) Handled() []byte                            { return h.wire.Handled }
func (h ReplyWakeHandover) MarshalJSON() ([]byte, error)               { return json.Marshal(h.wire) }
func (h *ReplyWakeHandover) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, &h.wire)
}
