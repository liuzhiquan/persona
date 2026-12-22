package ext

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// TaskListFilter selects Core Task phases on GET /api/v1/tasks. The zero value
// includes every phase.
type TaskListFilter string

const (
	TaskListFilterAll      TaskListFilter = ""
	TaskListFilterActive   TaskListFilter = "active"
	TaskListFilterNeedsYou TaskListFilter = "needs_you"
	TaskListFilterClosed   TaskListFilter = "closed"
)

// TaskSummary is one flat Core Task row as GET /api/v1/tasks returns it. Core
// Tasks are the curated AI-execution and supervision projection; standalone
// personal checklist items live in PersonalTodo instead. IDs are plain strings
// on the external SDK contract; the hub types them internally.
type TaskSummary struct {
	ID      string `json:"id"`
	Manager string `json:"manager"`
	Title   string `json:"title"`
	Phase   string `json:"phase"`
	// UpdatedAt orders the keyset pages (most recently updated first).
	UpdatedAt time.Time `json:"updated_at"`
	// Wait, Idle and RolePipeline stay raw because the shared read callers only
	// need the flat fields; keeping them raw preserves the full contract without
	// modeling the nested projection trees in the public SDK.
	Wait         json.RawMessage `json:"wait,omitempty"`
	Idle         json.RawMessage `json:"idle,omitempty"`
	RolePipeline json.RawMessage `json:"role_pipeline,omitempty"`
	// CreatedAt is absent (zero) when the stored row carries no creation time.
	CreatedAt time.Time `json:"created_at,omitzero"`
	// DoneAt is zero while open or when completion time is not stored.
	DoneAt time.Time `json:"done_at,omitzero"`
	// CancelledAt is zero unless the task was cancelled.
	CancelledAt time.Time `json:"cancelled_at,omitzero"`
	// DueAt is the Core task due time; zero when none is set. Personal
	// calendar due_date/someday/remind fields live on PersonalTodo.
	DueAt time.Time `json:"due_at,omitzero"`
	// Project is the project slug; empty when the task belongs to none.
	Project string `json:"project,omitempty"`
	// EffectiveDirectionID / Name are the resolved direction pair. The hub blanks
	// both for extension-role tokens.
	EffectiveDirectionID   string `json:"effective_direction_id,omitempty"`
	EffectiveDirectionName string `json:"effective_direction_name,omitempty"`
	// AskPending reports an open ask awaiting the owner.
	AskPending bool `json:"ask_pending,omitempty"`
}

// TaskListCounts are server-computed counts over the visible tasks before
// pagination. NeedsYou is part of open.
type TaskListCounts struct {
	Open     int `json:"open"`
	Closed   int `json:"closed"`
	NeedsYou int `json:"needs_you"`
}

// TaskOwnerRowsHeader marks a /api/v1/tasks answer that honored
// include=owner_rows. Older peers ignore the unknown parameter and answer the
// default-pure set without the header; a caller that needs standalone concern
// and ask rows must then fall back to the complete /api/v1/todos ledger.
const TaskOwnerRowsHeader = "X-Persona-Tasks-Owner-Rows"

// TaskIncludeOwnerRows is the include value requesting owner-only interaction rows.
const TaskIncludeOwnerRows = "owner_rows"

// ListTasksOptions configures one page of GET /api/v1/tasks. Leave Limit zero to
// use the hub default (50); the hub caps Limit at 200. Cursor is the NextCursor
// of the previous page of the same query.
type ListTasksOptions struct {
	Filter TaskListFilter
	Query  string
	Limit  int
	Cursor string
	// OwnerRows requests include=owner_rows: standalone concerns and expired ask
	// questions that the default pure Core list omits. The response's
	// OwnerRowsIncluded reports whether the hub actually honored the request.
	OwnerRows bool
}

// TaskListResult is one page of GET /api/v1/tasks. NextCursor is empty on the
// last page.
type TaskListResult struct {
	Tasks      []TaskSummary  `json:"tasks"`
	Counts     TaskListCounts `json:"counts"`
	NextCursor string         `json:"next_cursor,omitempty"`
	// OwnerRowsIncluded is true only when the server marked the answer as
	// honoring include=owner_rows. It is never decoded from the JSON body.
	OwnerRowsIncluded bool `json:"-"`
}

// ListTasks lists Core Tasks visible to this caller via GET /api/v1/tasks
// (scope: todos.read). The list is keyset paginated: page through NextCursor
// until it is empty to read the complete set.
func (c *HubHTTPClient) ListTasks(ctx context.Context, opts ListTasksOptions) (TaskListResult, error) {
	if opts.Limit < 0 {
		return TaskListResult{}, errors.New("ext: limit must be non-negative")
	}
	var q url.Values
	if opts.Filter != "" || opts.Query != "" || opts.Limit > 0 || opts.Cursor != "" || opts.OwnerRows {
		q = url.Values{}
		if opts.Filter != "" {
			q.Set("filter", string(opts.Filter))
		}
		if opts.Query != "" {
			q.Set("q", opts.Query)
		}
		if opts.Limit > 0 {
			q.Set("limit", strconv.Itoa(opts.Limit))
		}
		if opts.Cursor != "" {
			q.Set("cursor", opts.Cursor)
		}
		if opts.OwnerRows {
			q.Set("include", TaskIncludeOwnerRows)
		}
	}
	var res TaskListResult
	headers, err := c.doJSONHeaders(ctx, http.MethodGet, "/api/v1/tasks", q, nil, &res)
	if err != nil {
		return TaskListResult{}, err
	}
	res.OwnerRowsIncluded = headers.Get(TaskOwnerRowsHeader) == "1"
	return res, nil
}

// Task is one Core AI-execution task as GET /api/v1/tasks/{id} and the task
// write receipts return it. It embeds the list projection and adds the detail
// and lifecycle scalars that are not part of every list row. Personal calendar
// fields live on PersonalTodo instead.
type Task struct {
	TaskSummary
	Notes           string                     `json:"notes"`
	DoneBy          string                     `json:"done_by,omitempty"`
	DoneReason      string                     `json:"done_reason,omitempty"`
	CancelledReason string                     `json:"cancelled_reason,omitempty"`
	ReopenedAt      *time.Time                 `json:"reopened_at,omitempty"`
	SeenAt          *time.Time                 `json:"seen_at,omitempty"`
	StartError      string                     `json:"start_error,omitempty"`
	ExternalRun     *wire.TodoEventExternalRun `json:"external_run,omitempty"`
}

// CreateTaskRequest is the body of POST /api/v1/tasks (scope: todos.write).
// It deliberately contains only Core task fields: personal due_date, remind_at
// and checklist fields belong to CreatePersonalTodoItem.
type CreateTaskRequest struct {
	Title       string                     `json:"title"`
	Notes       string                     `json:"notes,omitempty"`
	Project     *string                    `json:"project,omitempty"`
	Kind        string                     `json:"kind,omitempty"`
	DueAt       *time.Time                 `json:"due_at,omitempty"`
	Priority    string                     `json:"priority,omitempty"`
	Audience    string                     `json:"audience,omitempty"`
	DirectionID string                     `json:"direction_id,omitempty"`
	Responsible *wire.TodoEventResponsible `json:"responsible,omitempty"`
}

// UpdateTaskRequest is the body of PATCH /api/v1/tasks/{id} (scope:
// todos.write). Nil pointer fields are left unchanged. Set a string pointer to
// "" (or After to an empty slice) to clear that field; set ClearResponsible to
// true to send `"responsible": null`.
type UpdateTaskRequest struct {
	Title            *string                    `json:"title,omitempty"`
	Notes            *string                    `json:"notes,omitempty"`
	Done             *bool                      `json:"done,omitempty"`
	Project          *string                    `json:"project,omitempty"`
	PartOf           *string                    `json:"part_of,omitempty"`
	After            *[]string                  `json:"after,omitempty"`
	DueAt            *string                    `json:"due_at,omitempty"`
	Priority         *string                    `json:"priority,omitempty"`
	Audience         *string                    `json:"audience,omitempty"`
	DirectionID      *string                    `json:"direction_id,omitempty"`
	Responsible      *wire.TodoEventResponsible `json:"responsible,omitempty"`
	ClearResponsible bool                       `json:"-"`
}

// MarshalJSON serializes UpdateTaskRequest, emitting `"responsible": null` when
// ClearResponsible is true.
func (r UpdateTaskRequest) MarshalJSON() ([]byte, error) {
	if r.ClearResponsible && r.Responsible != nil {
		return nil, errors.New("ext: UpdateTaskRequest cannot both set Responsible and ClearResponsible")
	}
	type plain UpdateTaskRequest
	if !r.ClearResponsible {
		return json.Marshal(plain(r))
	}
	return json.Marshal(struct {
		plain
		Responsible json.RawMessage `json:"responsible"`
	}{plain: plain(r), Responsible: json.RawMessage("null")})
}

// TaskOutcomeRequest records an extension outcome on a Core task via
// POST /api/v1/tasks/{id}/decisions (scope: todos.write). Ref makes replays
// with the same question idempotent.
type TaskOutcomeRequest struct {
	Question string `json:"question"`
	Choice   string `json:"choice"`
	Reason   string `json:"reason,omitempty"`
	Ref      string `json:"ref,omitempty"`
}

// TaskDecision is one stored decision row on a task.
type TaskDecision struct {
	ID            string    `json:"id"`
	TodoID        string    `json:"todo_id"`
	Question      string    `json:"question"`
	Choice        string    `json:"choice"`
	Reason        string    `json:"reason"`
	Source        string    `json:"source"`
	SourceMachine string    `json:"source_machine"`
	SourceSession string    `json:"source_session"`
	SourceMessage string    `json:"source_message"`
	SupersedesID  string    `json:"supersedes_id"`
	SupersededBy  string    `json:"superseded_by"`
	CreatedAt     time.Time `json:"created_at"`
}

// TaskOutcomeResult is the response of POST /api/v1/tasks/{id}/decisions.
type TaskOutcomeResult struct {
	Decision TaskDecision `json:"decision"`
	Inserted bool         `json:"inserted"`
}

// TaskExternalRunResult is the response of PUT and DELETE
// /api/v1/tasks/{id}/external-run.
type TaskExternalRunResult struct {
	Task    Task `json:"task"`
	Changed bool `json:"changed"`
}

type taskEnvelope struct {
	Task *Task `json:"task"`
}

// GetTask fetches one Core task and its detail scalars via
// GET /api/v1/tasks/{id} (scope: todos.read). Use GetPersonalTodoItem for an
// item from the personal-todos domain.
func (c *HubHTTPClient) GetTask(ctx context.Context, taskID string) (Task, error) {
	escaped, err := escapePathID("task", taskID)
	if err != nil {
		return Task{}, err
	}
	var env taskEnvelope
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/tasks/"+escaped, nil, nil, &env); err != nil {
		return Task{}, err
	}
	if env.Task == nil {
		return Task{}, errors.New("ext: hub response missing task")
	}
	return *env.Task, nil
}

// CreateTask creates a Core AI-execution task via POST /api/v1/tasks
// (scope: todos.write).
func (c *HubHTTPClient) CreateTask(ctx context.Context, req CreateTaskRequest) (Task, error) {
	var env taskEnvelope
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/tasks", nil, req, &env); err != nil {
		return Task{}, err
	}
	if env.Task == nil {
		return Task{}, errors.New("ext: hub response missing task")
	}
	return *env.Task, nil
}

// UpdateTask edits a Core task via PATCH /api/v1/tasks/{id}
// (scope: todos.write).
func (c *HubHTTPClient) UpdateTask(ctx context.Context, taskID string, req UpdateTaskRequest) (Task, error) {
	escaped, err := escapePathID("task", taskID)
	if err != nil {
		return Task{}, err
	}
	var env taskEnvelope
	if err := c.doJSON(ctx, http.MethodPatch, "/api/v1/tasks/"+escaped, nil, req, &env); err != nil {
		return Task{}, err
	}
	if env.Task == nil {
		return Task{}, errors.New("ext: hub response missing task")
	}
	return *env.Task, nil
}

// RecordTaskOutcome writes an extension outcome decision on a Core task via
// POST /api/v1/tasks/{id}/decisions (scope: todos.write). Extensions may only
// write outcomes; the SDK sends source "outcome".
func (c *HubHTTPClient) RecordTaskOutcome(ctx context.Context, taskID string, req TaskOutcomeRequest) (TaskOutcomeResult, error) {
	escaped, err := escapePathID("task", taskID)
	if err != nil {
		return TaskOutcomeResult{}, err
	}
	body := struct {
		Question string `json:"question"`
		Choice   string `json:"choice"`
		Reason   string `json:"reason,omitempty"`
		Source   string `json:"source"`
		Ref      string `json:"ref,omitempty"`
	}{
		Question: req.Question,
		Choice:   req.Choice,
		Reason:   req.Reason,
		Source:   "outcome",
		Ref:      req.Ref,
	}
	var res TaskOutcomeResult
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/tasks/"+escaped+"/decisions", nil, body, &res); err != nil {
		return TaskOutcomeResult{}, err
	}
	return res, nil
}

// SetTaskExternalRun links or updates an external workflow run on a Core task
// via PUT /api/v1/tasks/{id}/external-run (scope: todos.write).
func (c *HubHTTPClient) SetTaskExternalRun(ctx context.Context, taskID string, run wire.TodoEventExternalRun) (TaskExternalRunResult, error) {
	escaped, err := escapePathID("task", taskID)
	if err != nil {
		return TaskExternalRunResult{}, err
	}
	var res TaskExternalRunResult
	if err := c.doJSON(ctx, http.MethodPut, "/api/v1/tasks/"+escaped+"/external-run", nil, run, &res); err != nil {
		return TaskExternalRunResult{}, err
	}
	return res, nil
}

// ClearTaskExternalRun unlinks any external workflow run from a Core task via
// DELETE /api/v1/tasks/{id}/external-run (scope: todos.write).
func (c *HubHTTPClient) ClearTaskExternalRun(ctx context.Context, taskID string) (TaskExternalRunResult, error) {
	escaped, err := escapePathID("task", taskID)
	if err != nil {
		return TaskExternalRunResult{}, err
	}
	var res TaskExternalRunResult
	if err := c.doJSON(ctx, http.MethodDelete, "/api/v1/tasks/"+escaped+"/external-run", nil, nil, &res); err != nil {
		return TaskExternalRunResult{}, err
	}
	return res, nil
}
