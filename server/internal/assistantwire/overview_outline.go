package assistantwire

import (
	"time"

	"github.com/nwverse/persona/server/internal/wireids"
)

// Routes of the Overview's direction question outline (#38708). The manager serves them from
// internal/assistant/overviewoutline; the hub relays them like the other assistant routes (full credentials only).
const (
	RouteOverviewOutline             = "GET /api/v1/assistant/overview-outline"
	RouteOverviewOutlineNodeAdd      = "POST /api/v1/assistant/overview-outline/nodes"
	RouteOverviewOutlineNodeEdit     = "PATCH /api/v1/assistant/overview-outline/nodes/{id}"
	RouteOverviewOutlineNodeAck      = "POST /api/v1/assistant/overview-outline/nodes/{id}/ack"
	RouteOverviewOutlineNodeUnack    = "DELETE /api/v1/assistant/overview-outline/nodes/{id}/ack"
	RouteOverviewOutlineNodeClear    = "POST /api/v1/assistant/overview-outline/nodes/{id}/clear"
	RouteOverviewOutlineNodeRestore  = "POST /api/v1/assistant/overview-outline/nodes/{id}/restore"
	RouteOverviewOutlineClearRead    = "POST /api/v1/assistant/overview-outline/clear-read"
	RouteOverviewOutlineIngest       = "POST /api/v1/assistant/overview-outline/ingest"
	RouteOverviewOutlinePromptGet    = "GET /api/v1/assistant/overview-outline/prompt-config"
	RouteOverviewOutlinePromptPut    = "PUT /api/v1/assistant/overview-outline/prompt-config"
	RouteOverviewOutlinePromptDelete = "DELETE /api/v1/assistant/overview-outline/prompt-config"
)

func init() {
	Routes = append(Routes, RouteOverviewOutline, RouteOverviewOutlineNodeAdd, RouteOverviewOutlineNodeEdit,
		RouteOverviewOutlineNodeAck, RouteOverviewOutlineNodeUnack, RouteOverviewOutlineNodeClear,
		RouteOverviewOutlineNodeRestore, RouteOverviewOutlineClearRead, RouteOverviewOutlineIngest,
		RouteOverviewOutlinePromptGet, RouteOverviewOutlinePromptPut, RouteOverviewOutlinePromptDelete)
}

// OutlineNodeKind is a node's level: a group, a subgroup, or one of the two kinds of item (a question settled in a
// conversation, or a reference to a task). The manager and the table's CHECK refuse any other value.
type OutlineNodeKind string

const (
	OutlineKindGroup    OutlineNodeKind = "group"
	OutlineKindSubgroup OutlineNodeKind = "subgroup"
	OutlineKindQuestion OutlineNodeKind = "question"
	OutlineKindTaskRef  OutlineNodeKind = "task_ref"
)

// Valid says whether k is one of the four kinds.
func (k OutlineNodeKind) Valid() bool {
	switch k {
	case OutlineKindGroup, OutlineKindSubgroup, OutlineKindQuestion, OutlineKindTaskRef:
		return true
	}
	return false
}

// Leaf says whether k is an item (a question or a task reference) rather than a group or subgroup.
func (k OutlineNodeKind) Leaf() bool { return k == OutlineKindQuestion || k == OutlineKindTaskRef }

// OutlineSourceKind is where a node came from: a task or a conversation.
type OutlineSourceKind string

const (
	OutlineSourceTask OutlineSourceKind = "task"
	OutlineSourceChat OutlineSourceKind = "chat"
)

// Valid says whether s is one of the two sources.
func (s OutlineSourceKind) Valid() bool { return s == OutlineSourceTask || s == OutlineSourceChat }

// OutlineNodeStatus is where a node's question or task stands.
type OutlineNodeStatus string

const (
	OutlineStatusConcluded  OutlineNodeStatus = "concluded"
	OutlineStatusInProgress OutlineNodeStatus = "in_progress"
	OutlineStatusBlocked    OutlineNodeStatus = "blocked"
	OutlineStatusInterrupt  OutlineNodeStatus = "interrupted"
)

// Valid says whether s is one of the four statuses.
func (s OutlineNodeStatus) Valid() bool {
	switch s {
	case OutlineStatusConcluded, OutlineStatusInProgress, OutlineStatusBlocked, OutlineStatusInterrupt:
		return true
	}
	return false
}

// The outline's other vocabularies: views, groupings, day buckets and the global prompt scope.
const (
	// Views are the five tabs: all, unread (concluded and not acknowledged), read, active_blocked (in progress,
	// blocked or interrupted) and cleared.
	OutlineViewAll           = "all"
	OutlineViewUnread        = "unread"
	OutlineViewRead          = "read"
	OutlineViewActiveBlocked = "active_blocked"
	OutlineViewCleared       = "cleared"

	OutlineGroupByDirection = "direction"
	OutlineGroupByDay       = "day"

	// Day buckets of group_by=day, relative to the caller's time zone.
	OutlineDayToday     = "today"
	OutlineDayYesterday = "yesterday"
	OutlineDayEarlier   = "earlier"

	// OutlinePromptScopeGlobal is the default prompt scope; any other scope is a direction id.
	OutlinePromptScopeGlobal = "global"
)

// PurposeOverviewOutline is the model use the outline's automatic extraction runs on (models.PurposeOverviewOutline,
// listed under Sorting; internal/assistant/overviewoutline/trigger.go). The owner may switch it off (PurposeCanDisable).
const PurposeOverviewOutline = "overview.outline"

// OutlineNodeID names one outline node.
type OutlineNodeID string

// OutlineNode is one outline row. Read (acknowledged at the current revision) and Cleared are derived by the manager;
// clients never compute them from the timestamps, which are zero (and left out) when the state is off. AckedAt is the
// last acknowledgement and may outlive Read when a later conclusion raised the revision. Children are filled only in the tree answer of GET /overview-outline.
type OutlineNode struct {
	ID                   OutlineNodeID          `json:"id"`
	DirectionID          wireids.ConversationID `json:"direction_id"`
	ParentID             OutlineNodeID          `json:"parent_id,omitempty"`
	SortOrder            int64                  `json:"sort_order"`
	ActivityDate         string                 `json:"activity_date"`
	Kind                 OutlineNodeKind        `json:"kind"`
	SourceKind           OutlineSourceKind      `json:"source_kind"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary,omitempty"`
	Status               OutlineNodeStatus      `json:"status"`
	SourceConversationID wireids.ConversationID `json:"source_conversation_id,omitempty"`
	SourceMessageAnchor  string                 `json:"source_message_anchor,omitempty"`
	SourceTodoID         wireids.TodoID         `json:"source_todo_id,omitempty"`
	Revision             int64                  `json:"revision"`
	Read                 bool                   `json:"read"`
	AckedAt              time.Time              `json:"acked_at,omitzero"`
	Cleared              bool                   `json:"cleared"`
	ClearedAt            time.Time              `json:"cleared_at,omitzero"`
	UserAdded            bool                   `json:"user_added"`
	UserLocked           bool                   `json:"user_locked"`
	UpdatedAt            time.Time              `json:"updated_at"`
	Children             []OutlineNode          `json:"children,omitempty"`
}

// OutlineSection is one block of the answer: a direction (group_by=direction) or a day bucket (group_by=day).
type OutlineSection struct {
	Key   string        `json:"key"`
	Label string        `json:"label,omitempty"`
	Nodes []OutlineNode `json:"nodes"`
}

// OutlineCounts are the per-view leaf counts of the same scope, so every tab shows a badge from one read.
type OutlineCounts struct {
	All           int `json:"all"`
	Unread        int `json:"unread"`
	Read          int `json:"read"`
	ActiveBlocked int `json:"active_blocked"`
	Cleared       int `json:"cleared"`
}

// OutlineAnswer is the answer of GET /api/v1/assistant/overview-outline.
type OutlineAnswer struct {
	DirectionID wireids.ConversationID `json:"direction_id,omitempty"`
	GroupBy     string                 `json:"group_by"`
	View        string                 `json:"view"`
	Today       string                 `json:"today"`
	Sections    []OutlineSection       `json:"sections"`
	Counts      OutlineCounts          `json:"counts"`
}

// OutlineNodeAdd is the body of POST /nodes ("+ Add to outline"). The node is user_added and user_locked.
// ParentID may name a group or subgroup; GroupTitle instead finds or creates a top-level group of that title.
type OutlineNodeAdd struct {
	DirectionID          wireids.ConversationID `json:"direction_id"`
	ParentID             OutlineNodeID          `json:"parent_id,omitempty"`
	GroupTitle           string                 `json:"group_title,omitempty"`
	Kind                 OutlineNodeKind        `json:"kind,omitempty"`
	SourceKind           OutlineSourceKind      `json:"source_kind,omitempty"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary,omitempty"`
	Status               OutlineNodeStatus      `json:"status,omitempty"`
	SourceConversationID wireids.ConversationID `json:"source_conversation_id,omitempty"`
	SourceMessageAnchor  string                 `json:"source_message_anchor,omitempty"`
	SourceTodoID         wireids.TodoID         `json:"source_todo_id,omitempty"`
}

// OutlineNodeEdit is the body of PATCH /nodes/{id}: rename, re-summarize, move or reorder any level. Every edit
// locks the node so automatic summarization never overwrites it. ParentID "" with MoveToRoot moves to the top level.
type OutlineNodeEdit struct {
	Title      *string            `json:"title,omitempty"`
	Summary    *string            `json:"summary,omitempty"`
	Status     *OutlineNodeStatus `json:"status,omitempty"`
	ParentID   *OutlineNodeID     `json:"parent_id,omitempty"`
	SortOrder  *int64             `json:"sort_order,omitempty"`
	Kind       *OutlineNodeKind   `json:"kind,omitempty"`
	MoveToRoot bool               `json:"move_to_root,omitempty"`
}

// OutlineClearRead is the body of POST /clear-read; an empty direction clears read leaves in every direction.
type OutlineClearRead struct {
	DirectionID *wireids.ConversationID `json:"direction_id,omitempty"`
}

// OutlineCandidate is one extractor result: a self-contained, conclusion-first line under a group path.
type OutlineCandidate struct {
	SourceKey            string                 `json:"source_key"`
	Group                string                 `json:"group"`
	Subgroup             string                 `json:"subgroup,omitempty"`
	Kind                 OutlineNodeKind        `json:"kind,omitempty"`
	SourceKind           OutlineSourceKind      `json:"source_kind,omitempty"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary,omitempty"`
	Status               OutlineNodeStatus      `json:"status"`
	ActivityDate         string                 `json:"activity_date,omitempty"`
	SourceConversationID wireids.ConversationID `json:"source_conversation_id,omitempty"`
	SourceMessageAnchor  string                 `json:"source_message_anchor,omitempty"`
	SourceTodoID         wireids.TodoID         `json:"source_todo_id,omitempty"`
}

// OutlineIngest is the body of POST /ingest: one direction's incremental extractor output.
type OutlineIngest struct {
	DirectionID wireids.ConversationID `json:"direction_id"`
	Candidates  []OutlineCandidate     `json:"candidates"`
}

// OutlineIngestResult says what the merge did; Protected counts candidates skipped because the owner added or
// edited the node they would have changed.
type OutlineIngestResult struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Reopened  int `json:"reopened"`
	Unchanged int `json:"unchanged"`
	Protected int `json:"protected"`
}

// OutlinePromptConfig is the answer of GET /prompt-config and the body of PUT /prompt-config. Inherited says the
// scope has no row of its own and shows its fallback, and then UpdatedAt is zero (left out). EffectivePrompt is the
// full prompt the extractor uses: the built-in rules, the global rules and, for a direction with rules of its own, those.
type OutlinePromptConfig struct {
	Scope                  string    `json:"scope"`
	CustomInstructions     string    `json:"custom_instructions"`
	RequireExplicitSubject bool      `json:"require_explicit_subject"`
	Inherited              bool      `json:"inherited,omitempty"`
	InheritedFrom          string    `json:"inherited_from,omitempty"`
	UpdatedAt              time.Time `json:"updated_at,omitzero"`
	EffectivePrompt        string    `json:"effective_prompt,omitempty"`
}
