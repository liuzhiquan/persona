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

// Closed vocabularies of the outline. Unknown values are rejected by the manager and by the table's CHECKs.
const (
	OutlineKindGroup    = "group"
	OutlineKindSubgroup = "subgroup"
	OutlineKindQuestion = "question"
	OutlineKindTaskRef  = "task_ref"

	OutlineSourceTask = "task"
	OutlineSourceChat = "chat"

	OutlineStatusConcluded  = "concluded"
	OutlineStatusInProgress = "in_progress"
	OutlineStatusBlocked    = "blocked"
	OutlineStatusInterrupt  = "interrupted"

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

// OutlineNodeID names one outline node.
type OutlineNodeID string

// OutlineNode is one outline row. Read is derived by the manager (acknowledged at the current revision); clients
// never compute it. Children are filled only in the tree answer of GET /overview-outline.
type OutlineNode struct {
	ID                   OutlineNodeID          `json:"id"`
	DirectionID          wireids.ConversationID `json:"direction_id"`
	ParentID             OutlineNodeID          `json:"parent_id,omitempty"`
	SortOrder            int64                  `json:"sort_order"`
	ActivityDate         string                 `json:"activity_date"`
	Kind                 string                 `json:"kind"`
	SourceKind           string                 `json:"source_kind"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary,omitempty"`
	Status               string                 `json:"status"`
	SourceConversationID wireids.ConversationID `json:"source_conversation_id,omitempty"`
	SourceMessageAnchor  string                 `json:"source_message_anchor,omitempty"`
	SourceTodoID         wireids.TodoID         `json:"source_todo_id,omitempty"`
	Revision             int64                  `json:"revision"`
	Read                 bool                   `json:"read"`
	AckedAt              *time.Time             `json:"acked_at,omitempty"`
	ClearedAt            *time.Time             `json:"cleared_at,omitempty"`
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
	Kind                 string                 `json:"kind,omitempty"`
	SourceKind           string                 `json:"source_kind,omitempty"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary,omitempty"`
	Status               string                 `json:"status,omitempty"`
	SourceConversationID wireids.ConversationID `json:"source_conversation_id,omitempty"`
	SourceMessageAnchor  string                 `json:"source_message_anchor,omitempty"`
	SourceTodoID         wireids.TodoID         `json:"source_todo_id,omitempty"`
}

// OutlineNodeEdit is the body of PATCH /nodes/{id}: rename, re-summarize, move or reorder any level. Every edit
// locks the node so automatic summarization never overwrites it. ParentID "" with MoveToRoot moves to the top level.
type OutlineNodeEdit struct {
	Title      *string        `json:"title,omitempty"`
	Summary    *string        `json:"summary,omitempty"`
	Status     *string        `json:"status,omitempty"`
	ParentID   *OutlineNodeID `json:"parent_id,omitempty"`
	SortOrder  *int64         `json:"sort_order,omitempty"`
	Kind       *string        `json:"kind,omitempty"`
	MoveToRoot bool           `json:"move_to_root,omitempty"`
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
	Kind                 string                 `json:"kind,omitempty"`
	SourceKind           string                 `json:"source_kind,omitempty"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary,omitempty"`
	Status               string                 `json:"status"`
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
// scope has no row of its own and shows its fallback; EffectivePrompt is the full prompt the extractor would use.
type OutlinePromptConfig struct {
	Scope                  string     `json:"scope"`
	CustomInstructions     string     `json:"custom_instructions"`
	RequireExplicitSubject bool       `json:"require_explicit_subject"`
	Inherited              bool       `json:"inherited,omitempty"`
	InheritedFrom          string     `json:"inherited_from,omitempty"`
	UpdatedAt              *time.Time `json:"updated_at,omitempty"`
	EffectivePrompt        string     `json:"effective_prompt,omitempty"`
}
