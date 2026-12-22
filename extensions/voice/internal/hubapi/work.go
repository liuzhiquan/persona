package hubapi

import (
	"bytes"
	"encoding/json"
	"github.com/nwverse/persona-extensions/extensions/voice/internal/wireids"
	"slices"
	"time"
)

// Work phases (WorkState.Phase) and what a blocked session waits on (WorkState.On), docs/assistant/agent-work.md.
const (
	WorkWorking WorkPhase = "working"
	WorkBlocked WorkPhase = "blocked"
	WorkDone    WorkPhase = "done"

	WaitUser      = "user"      // a decision, an answer, a link to open: the hub makes a card for it
	WaitAgent     = "agent"     // another agent finishing: the hub wakes this one when it stops
	WaitExternal  = "external"  // a deploy, CI, a review, a time: the hub wakes it to check
	WaitTransient = "transient" // the model service failed for a moment: the hub sends "Continue"
)

// WorkPhase is a session's work phase. Unknown values remain raw strings on JSON round-trips.
type WorkPhase string

// Valid reports whether p is one of WorkPhases.
func (p WorkPhase) Valid() bool {
	switch p {
	case WorkWorking, WorkBlocked, WorkDone:
		return true
	default:
		return false
	}
}

// WorkState is a session's work state (Session.Work). Besides the hub's turn triage, the same object carries the
// unified conversation-work counts (#29846): the todos, native subagents, workflows and child sessions that belong to
// the conversation. A row with no triage state keeps Phase empty and carries only those counts.
type WorkState struct {
	Phase WorkPhase `json:"phase"`
	// Running, NeedsYou, Failed and DoneRecent summarize the conversation's child work, regardless of whether it came
	// from a managed todo or a runtime-native background agent. DoneRecent counts units that finished within the
	// manager's 24-hour window. They are optional and omitted when zero, so older hubs and clients stay compatible.
	Running int    `json:"running,omitempty"`
	Failed  int    `json:"failed,omitempty"`
	On      string `json:"on,omitempty"`
	// Line is one line for the lists: the conclusion when done, what it waits for when blocked.
	Line string `json:"line,omitempty"`
	// Wait / Then: what it waits for and what it will do then (agent, external).
	Wait string `json:"wait,omitempty"`
	// WakeAt is when the hub acts next on its own: sends "Continue" (transient) or wakes it to check (external, agent).
	WakeAt time.Time `json:"wake_at,omitzero"`
	// ResetsAt: the wait is for a subscription usage limit to reset (on external), at this time
	// (Session.TurnErrorResetsAt). The agent goes on after it by itself when its CLI said so, else the hub continues it
	// (WakeAt, under the auto_continue switch); on user, the card after the continues the limit kept refusing.
	ResetsAt time.Time  `json:"resets_at,omitzero"`
	Max      int        `json:"max,omitempty"`
	Agent    *WorkAgent `json:"agent,omitempty"` // the agent it waits for (on agent)
	Link     *WorkLink  `json:"link,omitempty"`  // a link the user must open in time (on user)
	// Artifacts are what the work produced (done): PRs, commits, documents, builds.
	Artifacts []WorkArtifact `json:"artifacts,omitempty"`
	// Closeout is the record the agent ended the turn with, when it wrote one (docs/assistant/agent-work.md "Closeout").
	Closeout *Closeout `json:"closeout,omitempty"`
	// CI is the manager's durable watch of the pull request this turn awaits.
	CI *WorkCI `json:"ci,omitempty"`
	// RetiredAt marks a todo retirement; RetiredTurnAt is the stopped turn as
	// reported by its node, when it could be read at retirement.
	RetiredAt     time.Time `json:"retired_at,omitzero"`
	RetiredTurnAt time.Time `json:"retired_turn_at,omitzero"`
	// Questions are what the user is to decide (on user), as the card asks them.
	Questions []Question `json:"questions,omitempty"`
	// TurnAt is the end of the turn this state is about (the session's updated_at then); At when it was found, By how:
	// "rule" or "model".
	TurnAt time.Time `json:"turn_at,omitzero"`
	At     time.Time `json:"at,omitzero"`
	By     string    `json:"by,omitempty"`
}

// workTime gives a zero time the same null-clearing behavior a *time.Time had.
type workTime struct {
	time.Time
}

// UnmarshalJSON clears t for null, decodes timestamps, and otherwise preserves the standard time.Time behavior.
func (t *workTime) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		t.Time = time.Time{}
		return nil
	}
	return t.Time.UnmarshalJSON(data)
}

// UnmarshalJSON preserves absent timestamp fields when a WorkState is reused and clears explicit null values.
func (w *WorkState) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	cp := cloneWorkState(*w)
	type plain WorkState
	decoded := struct {
		WakeAt        workTime `json:"wake_at"`
		ResetsAt      workTime `json:"resets_at"`
		RetiredAt     workTime `json:"retired_at"`
		RetiredTurnAt workTime `json:"retired_turn_at"`
		*plain
	}{
		WakeAt:        workTime{Time: cp.WakeAt},
		ResetsAt:      workTime{Time: cp.ResetsAt},
		RetiredAt:     workTime{Time: cp.RetiredAt},
		RetiredTurnAt: workTime{Time: cp.RetiredTurnAt},
		plain:         (*plain)(&cp),
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	cp.WakeAt = decoded.WakeAt.Time
	cp.ResetsAt = decoded.ResetsAt.Time
	cp.RetiredAt = decoded.RetiredAt.Time
	cp.RetiredTurnAt = decoded.RetiredTurnAt.Time
	*w = cp
	return nil
}

func cloneWorkState(w WorkState) WorkState {
	if w.Agent != nil {
		v := *w.Agent
		w.Agent = &v
	}
	if w.Link != nil {
		v := *w.Link
		w.Link = &v
	}
	if w.Artifacts != nil {
		w.Artifacts = slices.Clone(w.Artifacts)
	}
	if w.Closeout != nil {
		v := *w.Closeout
		v.Did = slices.Clone(v.Did)
		if v.Checked != nil {
			c := *v.Checked
			v.Checked = &c
		}
		w.Closeout = &v
	}
	if w.CI != nil {
		v := *w.CI
		w.CI = &v
	}
	if w.Questions != nil {
		qs := slices.Clone(w.Questions)
		for i := range qs {
			qs[i].Options = slices.Clone(qs[i].Options)
		}
		w.Questions = qs
	}
	return w
}

// A closeout's status, and its answers on merged and deployed.
const (
	CloseoutDone    CloseoutStatus = "done"
	CloseoutNotDone CloseoutStatus = "not_done"
	CloseoutBlocked CloseoutStatus = "blocked"
	CloseoutYes                    = "yes"
	CloseoutNo                     = "no"
)

// CloseoutStatus is the delivery state an agent claims. Unknown values remain raw strings on JSON round-trips.
type CloseoutStatus string

// Valid reports whether s is one of CloseoutStatuses.
func (s CloseoutStatus) Valid() bool {
	switch s {
	case CloseoutDone, CloseoutNotDone, CloseoutBlocked:
		return true
	default:
		return false
	}
}

// Closeout is what an agent says of its own work as a turn ends: the agent's claim, not something the hub checked.
// Its artifacts are the work state's (WorkState.Artifacts).
type Closeout struct {
	Status CloseoutStatus `json:"status"` // done, not_done or blocked
	// Waiting: who or what a blocked turn waits for.
	Waiting string `json:"waiting,omitempty"`
	// Did: what changed, at most three sentences.
	Did []string `json:"did,omitempty"`
	// Checked is what the hub found when it looked at the closeout's pull request itself; nil when it had nothing to
	// look at or could not tell.
	Checked *CloseoutChecked `json:"checked,omitempty"`
}

// CloseoutChecked: "yes" or "no" where the hub could tell, empty where it could not. Deployed is about the running
// hub, so it is only ever known for the hub's own repository.
type CloseoutChecked struct {
}

// WorkCI records the target and fallback across manager restarts.
type WorkCI struct {
	Observed string `json:"observed,omitempty"`
	Message  string `json:"message,omitempty"`
}

// WorkAgent names another agent (WorkState.Agent).
type WorkAgent struct {
	MachineID wireids.MachineID `json:"machine_id"`
	SessionID wireids.SessionID `json:"session_id"`
	Label     string            `json:"label,omitempty"`
}

// WorkLink is a link to open before it expires (WorkState.Link).
type WorkLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

// UnmarshalJSON preserves an absent expiry when a WorkLink is reused and clears an explicit null.
func (l *WorkLink) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	cp := *l
	type plain WorkLink
	decoded := struct {
		ExpiresAt workTime `json:"expires_at"`
		*plain
	}{
		ExpiresAt: workTime{Time: cp.ExpiresAt},
		plain:     (*plain)(&cp),
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	cp.ExpiresAt = decoded.ExpiresAt.Time
	*l = cp
	return nil
}

// WorkArtifactKind identifies an artifact's shape. Unknown values remain raw strings on JSON round-trips.
type WorkArtifactKind string

const (
	WorkArtifactPR     WorkArtifactKind = "pr"
	WorkArtifactCommit WorkArtifactKind = "commit"
	WorkArtifactDoc    WorkArtifactKind = "doc"
	WorkArtifactBuild  WorkArtifactKind = "build"
	WorkArtifactURL    WorkArtifactKind = "url"
)

// Valid reports whether k is one of WorkArtifactKinds.
func (k WorkArtifactKind) Valid() bool {
	switch k {
	case WorkArtifactPR, WorkArtifactCommit, WorkArtifactDoc, WorkArtifactBuild, WorkArtifactURL:
		return true
	default:
		return false
	}
}

// WorkArtifact is something a session's work produced: kind pr, commit, doc, build or url, and its reference.
type WorkArtifact struct {
	Kind WorkArtifactKind `json:"kind"`
	Ref  string           `json:"ref"`
}
