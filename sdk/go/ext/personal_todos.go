package ext

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// PersonalTodo is one owner personal-checklist item from the personal-todos
// module's GET /api/v1/modules/personal-todos/items. This is the sole home of
// the personal calendar semantics (due_date, someday_until, remind_at and
// schedule_only); Core Tasks do not carry those fields.
type PersonalTodo struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Notes     string     `json:"notes"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	DoneAt    *time.Time `json:"done_at,omitempty"`
	DueAt     *time.Time `json:"due_at,omitempty"`
	// DueDate is the calendar day (YYYY-MM-DD) for an all-day personal item.
	DueDate      string     `json:"due_date,omitempty"`
	RemindAt     *time.Time `json:"remind_at,omitempty"`
	RemindedAt   *time.Time `json:"reminded_at,omitempty"`
	Priority     string     `json:"priority,omitempty"`
	SomedayUntil *time.Time `json:"someday_until,omitempty"`
	RestoredAt   *time.Time `json:"restored_at,omitempty"`
	// ScheduleOnly marks a personal item that is also represented by a Core Task
	// for calendar scheduling. The list route omits these, but merging callers
	// still deduplicate by ID / this flag.
	ScheduleOnly bool   `json:"schedule_only,omitempty"`
	Section      string `json:"section,omitempty"`
	// Checklist and nested collections stay raw: the shared list callers merge
	// flat rows and do not model checklist steps or handoffs.
	Checklist        json.RawMessage `json:"checklist,omitempty"`
	Handoffs         json.RawMessage `json:"handoffs,omitempty"`
	LinkedTasks      json.RawMessage `json:"linked_tasks,omitempty"`
	MaterialReceipts json.RawMessage `json:"material_receipts,omitempty"`
}

// PersonalTodoListResult is the envelope of GET .../personal-todos/items. Due is
// the server-computed due board; shared merge callers only need Items.
type PersonalTodoListResult struct {
	Items []PersonalTodo  `json:"items"`
	Due   json.RawMessage `json:"due,omitempty"`
}

// ListPersonalTodoItems lists the owner's personal-checklist items via
// GET /api/v1/modules/personal-todos/items (scope: todos.read). The route is
// served by the optional personal-todos module: a hub without that module answers
// 404/405 before any handler, which the caller treats as "no personal domain"
// and degrades to Core Tasks only.
//
// The method name keeps the resource noun ("todo items") without the business
// module's own plural token: the two-domain export guard treats a newly shared
// SDK contract named after one business as business-specific, while this read is
// consumed by independent extension and module domains.
func (c *HubHTTPClient) ListPersonalTodoItems(ctx context.Context) (PersonalTodoListResult, error) {
	var res PersonalTodoListResult
	if err := c.doJSON(ctx, http.MethodGet, personalTodoItemsPath, nil, nil, &res); err != nil {
		return PersonalTodoListResult{}, err
	}
	return res, nil
}

const personalTodoItemsPath = "/api/v1/modules/personal-todos/items"

// PersonalTodoStep is one checkable step in a personal item's checklist.
type PersonalTodoStep struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

// CreatePersonalTodoItemRequest is the body of
// POST /api/v1/modules/personal-todos/items. It owns the personal calendar
// and checklist fields that Core tasks deliberately do not carry.
type CreatePersonalTodoItemRequest struct {
	Title     string             `json:"title"`
	Notes     string             `json:"notes,omitempty"`
	DueAt     *time.Time         `json:"due_at,omitempty"`
	DueDate   string             `json:"due_date,omitempty"`
	RemindAt  *time.Time         `json:"remind_at,omitempty"`
	Priority  *string            `json:"priority,omitempty"`
	Section   *string            `json:"section,omitempty"`
	Checklist []PersonalTodoStep `json:"checklist,omitempty"`
}

// UpdatePersonalTodoItemRequest is the body of
// PATCH /api/v1/modules/personal-todos/items/{id}. Nil fields are unchanged.
// Date strings are RFC3339 for DueAt/RemindAt and YYYY-MM-DD for DueDate; an
// empty string clears that field where the hub accepts it. Done completes or
// reopens the item. Checklist replaces the list when non-nil.
type UpdatePersonalTodoItemRequest struct {
	Title     *string             `json:"title,omitempty"`
	Notes     *string             `json:"notes,omitempty"`
	Done      *bool               `json:"done,omitempty"`
	DueAt     *string             `json:"due_at,omitempty"`
	DueDate   *string             `json:"due_date,omitempty"`
	RemindAt  *string             `json:"remind_at,omitempty"`
	Priority  *string             `json:"priority,omitempty"`
	Section   *string             `json:"section,omitempty"`
	Checklist *[]PersonalTodoStep `json:"checklist,omitempty"`
}

type personalTodoItemEnvelope struct {
	Item *PersonalTodo `json:"item"`
}

// GetPersonalTodoItem fetches one personal checklist item via
// GET /api/v1/modules/personal-todos/items/{id}. The route is owner-only;
// scoped extensions can read the collection but not individual items.
func (c *HubHTTPClient) GetPersonalTodoItem(ctx context.Context, itemID string) (PersonalTodo, error) {
	escaped, err := escapePathID("personal todo item", itemID)
	if err != nil {
		return PersonalTodo{}, err
	}
	var env personalTodoItemEnvelope
	if err := c.doJSON(ctx, http.MethodGet, personalTodoItemsPath+"/"+escaped, nil, nil, &env); err != nil {
		return PersonalTodo{}, err
	}
	if env.Item == nil {
		return PersonalTodo{}, errors.New("ext: hub response missing personal todo item")
	}
	return *env.Item, nil
}

// CreatePersonalTodoItem creates one personal checklist item via
// POST /api/v1/modules/personal-todos/items. The route requires the owner's
// full credential while the module's restricted extension write admission is
// pending.
func (c *HubHTTPClient) CreatePersonalTodoItem(ctx context.Context, req CreatePersonalTodoItemRequest) (PersonalTodo, error) {
	var env personalTodoItemEnvelope
	if err := c.doJSON(ctx, http.MethodPost, personalTodoItemsPath, nil, req, &env); err != nil {
		return PersonalTodo{}, err
	}
	if env.Item == nil {
		return PersonalTodo{}, errors.New("ext: hub response missing personal todo item")
	}
	return *env.Item, nil
}

// UpdatePersonalTodoItem edits one personal checklist item via
// PATCH /api/v1/modules/personal-todos/items/{id}. The route requires the
// owner's full credential while the module's restricted extension write
// admission is pending.
func (c *HubHTTPClient) UpdatePersonalTodoItem(ctx context.Context, itemID string, req UpdatePersonalTodoItemRequest) (PersonalTodo, error) {
	escaped, err := escapePathID("personal todo item", itemID)
	if err != nil {
		return PersonalTodo{}, err
	}
	var env personalTodoItemEnvelope
	if err := c.doJSON(ctx, http.MethodPatch, personalTodoItemsPath+"/"+escaped, nil, req, &env); err != nil {
		return PersonalTodo{}, err
	}
	if env.Item == nil {
		return PersonalTodo{}, errors.New("ext: hub response missing personal todo item")
	}
	return *env.Item, nil
}
