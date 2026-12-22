package devices

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Tool contribution IDs are ready for the later manifest/integration sheet;
// this slice does not edit persona-extension.json.
const (
	ToolDevicesQuery   = "health_devices_query"
	ToolTellList       = "health_tell_list"
	ToolTellReceive    = "health_tell_receive"
	ToolWorkoutReceipt = "health_workout_receipt"
	ToolWorkoutReport  = "health_workout_report"
)

// ToolDescriptor describes one strongly typed dispatch entry.
type ToolDescriptor struct {
	Name     string `json:"name"`
	ReadOnly bool   `json:"read_only"`
	Summary  string `json:"summary"`
}

// ToolCatalog returns the package's tool set in stable order.
func ToolCatalog() []ToolDescriptor {
	return []ToolDescriptor{
		{Name: ToolDevicesQuery, ReadOnly: true, Summary: "Read one explicitly selected Health phone's availability, summaries, records, changes or workouts."},
		{Name: ToolTellList, ReadOnly: true, Summary: "List received, delivered and executed Health told entries."},
		{Name: ToolTellReceive, ReadOnly: false, Summary: "Receive the owner's Health sentence into the inbox; delivery still follows the normal conversation approval path."},
		{Name: ToolWorkoutReceipt, ReadOnly: true, Summary: "Look up one workout receipt or list retained receipts."},
		{Name: ToolWorkoutReport, ReadOnly: false, Summary: "Submit an aggregate workout report with deterministic idempotent receipt handling."},
	}
}

func toolReadOnly(name string) (bool, bool) {
	for _, descriptor := range ToolCatalog() {
		if descriptor.Name == name {
			return descriptor.ReadOnly, true
		}
	}
	return false, false
}

// DevicesQueryArgs is the typed argument shape for health_devices_query.
// Session, source and approval fields are intentionally absent and rejected by
// the strict decoder.
type DevicesQueryArgs struct {
	DeviceID string     `json:"device_id,omitempty"`
	Kind     string     `json:"kind,omitempty"`
	Types    []DataType `json:"types,omitempty"`
	Start    string     `json:"start,omitempty"`
	End      string     `json:"end,omitempty"`
	Limit    int        `json:"limit,omitempty"`
	Cursor   string     `json:"cursor,omitempty"`
}

// TellListArgs lists the inbox or opens one entry.
type TellListArgs struct {
	ID     string `json:"id,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// TellReceiveArgs contains only what the owner's sentence needs.
type TellReceiveArgs struct {
	ClientID string `json:"client_id"`
	Text     string `json:"text"`
}

// WorkoutReceiptArgs looks up one ID or pages the receipt list.
type WorkoutReceiptArgs struct {
	WorkoutID string `json:"workout_id,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
}

// WorkoutReportArgs embeds the strongly typed aggregate report.
type WorkoutReportArgs struct {
	WorkoutReport
}

type devicesQueryOutput struct {
	Kind         string          `json:"kind"`
	Availability Availability    `json:"availability,omitempty"`
	Devices      []Device        `json:"devices,omitempty"`
	Summaries    []Summary       `json:"summaries,omitempty"`
	Records      []Record        `json:"records,omitempty"`
	Changes      []Change        `json:"changes,omitempty"`
	Workouts     []WorkoutReport `json:"workouts,omitempty"`
	NextCursor   string          `json:"next_cursor,omitempty"`
	HasMore      bool            `json:"has_more,omitempty"`
	Total        int             `json:"total,omitempty"`
}

type tellListOutput struct {
	Tell       *Tell      `json:"tell,omitempty"`
	Items      []Tell     `json:"items,omitempty"`
	Count      TellCounts `json:"counts"`
	NextCursor string     `json:"next_cursor,omitempty"`
	HasMore    bool       `json:"has_more,omitempty"`
}

type workoutReceiptOutput struct {
	Receipt    *WorkoutReceipt  `json:"receipt,omitempty"`
	Found      bool             `json:"found"`
	Items      []WorkoutReceipt `json:"items,omitempty"`
	Total      int              `json:"total,omitempty"`
	NextCursor string           `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more,omitempty"`
}

type doneWrite struct {
	argsHash string
	result   wire.MCPToolCallResult
}

// Tools serves mcp_tools.call, describe and do after the integration supplies
// a VerifiedCaller. It never decodes session context from arguments.
type Tools struct {
	devices *Devices

	doMu sync.Mutex
	done map[string]doneWrite
}

// NewTools constructs the typed dispatcher.
func NewTools(devices *Devices) *Tools {
	return &Tools{devices: devices, done: make(map[string]doneWrite)}
}

// Dispatch handles one protocol method. method may be "call" or
// "mcp_tools.call" (likewise describe/do).
func (t *Tools) Dispatch(ctx context.Context, caller VerifiedCaller, method string, raw json.RawMessage) (any, error) {
	if t == nil || t.devices == nil {
		return nil, &ext.Error{Code: "unavailable", Message: "health devices unavailable"}
	}
	if err := t.devices.checkCaller(caller); err != nil {
		return nil, toolError(err)
	}
	switch strings.TrimPrefix(method, ext.MCPToolsNamespace+".") {
	case "call":
		return t.Call(ctx, caller, raw)
	case "describe":
		return t.Describe(ctx, caller, raw)
	case "do":
		return t.Do(ctx, caller, raw)
	default:
		return nil, ext.UnknownMethod(method)
	}
}

// Call handles a read tool. Write tools must go through describe and do.
func (t *Tools) Call(ctx context.Context, caller VerifiedCaller, raw json.RawMessage) (wire.MCPToolCallResult, error) {
	var params wire.MCPToolCallParams
	if err := decodeStrictJSON(raw, &params); err != nil {
		return wire.MCPToolCallResult{}, &ext.Error{Code: "invalid_params", Message: "invalid call envelope"}
	}
	if err := t.verifyEnvelope(caller, string(params.ConversationID)); err != nil {
		return wire.MCPToolCallResult{}, err
	}
	name := string(params.Contribution)
	readOnly, ok := toolReadOnly(name)
	if !ok {
		return wire.MCPToolCallResult{}, ext.NoContribution(name)
	}
	if !readOnly {
		return wire.MCPToolCallResult{}, &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "write tool requires owner approval through describe and do"}
	}
	result, err := t.runRead(ctx, name, json.RawMessage(params.Args))
	if err != nil {
		return wire.MCPToolCallResult{}, toolError(err)
	}
	return result, nil
}

// Describe validates a write invocation and returns the owner-approval card
// text without side effects.
func (t *Tools) Describe(ctx context.Context, caller VerifiedCaller, raw json.RawMessage) (wire.MCPToolDescribeResult, error) {
	var params wire.MCPToolCallParams
	if err := decodeStrictJSON(raw, &params); err != nil {
		return wire.MCPToolDescribeResult{}, &ext.Error{Code: "invalid_params", Message: "invalid describe envelope"}
	}
	if err := t.verifyEnvelope(caller, string(params.ConversationID)); err != nil {
		return wire.MCPToolDescribeResult{}, err
	}
	name := string(params.Contribution)
	readOnly, ok := toolReadOnly(name)
	if !ok {
		return wire.MCPToolDescribeResult{}, ext.NoContribution(name)
	}
	if readOnly {
		return wire.MCPToolDescribeResult{}, &ext.Error{Code: "invalid_params", Message: "read tool does not need approval"}
	}
	summary, err := t.describeWrite(name, json.RawMessage(params.Args))
	if err != nil {
		return wire.MCPToolDescribeResult{}, toolError(err)
	}
	return wire.MCPToolDescribeResult{Summary: summary}, nil
}

// Do executes an approved write once per hub request ID. Replaying the same
// request ID and arguments returns the recorded result; changing arguments is
// a conflict.
func (t *Tools) Do(ctx context.Context, caller VerifiedCaller, raw json.RawMessage) (wire.MCPToolCallResult, error) {
	var params wire.MCPToolDoParams
	if err := decodeStrictJSON(raw, &params); err != nil {
		return wire.MCPToolCallResult{}, &ext.Error{Code: "invalid_params", Message: "invalid do envelope"}
	}
	if err := t.verifyEnvelope(caller, string(params.ConversationID)); err != nil {
		return wire.MCPToolCallResult{}, err
	}
	if !caller.approved || caller.requestID == "" || caller.requestID != string(params.RequestID) {
		return wire.MCPToolCallResult{}, toolError(ErrApproval)
	}
	name := string(params.Contribution)
	readOnly, ok := toolReadOnly(name)
	if !ok {
		return wire.MCPToolCallResult{}, ext.NoContribution(name)
	}
	if readOnly {
		return wire.MCPToolCallResult{}, &ext.Error{Code: "invalid_params", Message: "read tool is handled by call"}
	}
	if strings.TrimSpace(string(params.RequestID)) == "" || len(params.RequestID) > 128 {
		return wire.MCPToolCallResult{}, &ext.Error{Code: "invalid_params", Message: "request_id is required"}
	}
	argsHash := hashToolArgs(name, json.RawMessage(params.Args))

	t.doMu.Lock()
	defer t.doMu.Unlock()
	if prior, ok := t.done[string(params.RequestID)]; ok {
		if prior.argsHash != argsHash {
			return wire.MCPToolCallResult{}, toolError(ErrConflict)
		}
		return prior.result, nil
	}
	result, err := t.runWrite(ctx, caller, name, json.RawMessage(params.Args))
	if err != nil {
		return wire.MCPToolCallResult{}, toolError(err)
	}
	t.done[string(params.RequestID)] = doneWrite{argsHash: argsHash, result: result}
	return result, nil
}

func (t *Tools) verifyEnvelope(caller VerifiedCaller, conversation string) error {
	if err := t.devices.checkCaller(caller); err != nil {
		return toolError(err)
	}
	if err := checkConversation(caller, conversation); err != nil {
		return toolError(err)
	}
	return nil
}

func hashToolArgs(name string, raw json.RawMessage) string {
	sum := sha256.Sum256(append([]byte(name+"\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

func decodeArgs(raw json.RawMessage, dst any) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if err := decodeStrictJSON(raw, dst); err != nil {
		return ErrInvalidQuery
	}
	return nil
}

func (t *Tools) runRead(ctx context.Context, name string, raw json.RawMessage) (wire.MCPToolCallResult, error) {
	switch name {
	case ToolDevicesQuery:
		return t.queryDevices(ctx, raw)
	case ToolTellList:
		return t.listTells(ctx, raw)
	case ToolWorkoutReceipt:
		return t.workoutReceipt(ctx, raw)
	default:
		return wire.MCPToolCallResult{}, ext.NoContribution(name)
	}
}

func (t *Tools) runWrite(ctx context.Context, caller VerifiedCaller, name string, raw json.RawMessage) (wire.MCPToolCallResult, error) {
	switch name {
	case ToolTellReceive:
		var args TellReceiveArgs
		if err := decodeArgs(raw, &args); err != nil {
			return wire.MCPToolCallResult{}, err
		}
		receipt, err := t.devices.tells.Receive(ctx, caller, TellRequest{ClientID: args.ClientID, Text: args.Text})
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		return jsonToolResult(receipt)
	case ToolWorkoutReport:
		var args WorkoutReportArgs
		if err := decodeArgs(raw, &args); err != nil {
			return wire.MCPToolCallResult{}, err
		}
		result, err := t.devices.workouts.Submit(ctx, args.WorkoutReport)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		return jsonToolResult(result)
	default:
		return wire.MCPToolCallResult{}, ext.NoContribution(name)
	}
}

func (t *Tools) describeWrite(name string, raw json.RawMessage) (string, error) {
	switch name {
	case ToolTellReceive:
		var args TellReceiveArgs
		if err := decodeArgs(raw, &args); err != nil {
			return "", err
		}
		text, err := cleanTellText(args.Text)
		if err != nil || !validClientID(strings.TrimSpace(args.ClientID)) {
			return "", ErrInvalidQuery
		}
		preview := text
		if len(preview) > 240 {
			preview = preview[:240] + "…"
		}
		return fmt.Sprintf("Deliver this Health entry through the approved conversation pipeline: %s", preview), nil
	case ToolWorkoutReport:
		var args WorkoutReportArgs
		if err := decodeArgs(raw, &args); err != nil {
			return "", err
		}
		if !validWorkoutID(strings.TrimSpace(args.ID)) {
			return "", ErrInvalidQuery
		}
		return fmt.Sprintf("Record workout report %s and ensure at most one task exists for it after approval.", args.ID), nil
	default:
		return "", ext.NoContribution(name)
	}
}

func (t *Tools) queryDevices(ctx context.Context, raw json.RawMessage) (wire.MCPToolCallResult, error) {
	var args DevicesQueryArgs
	if err := decodeArgs(raw, &args); err != nil {
		return wire.MCPToolCallResult{}, err
	}
	kind := args.Kind
	if kind == "" {
		kind = "status"
	}
	output := devicesQueryOutput{Kind: kind}
	if kind == "status" {
		overview, err := t.devices.Overview(ctx)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		output.Availability = overview.Availability
		output.Devices = overview.Devices
		return jsonToolResult(output)
	}
	q := Query{DeviceID: args.DeviceID, Types: args.Types, Limit: args.Limit, Cursor: args.Cursor}
	var err error
	if q.Start, q.End, err = parseQueryRange(args.Start, args.End); err != nil {
		return wire.MCPToolCallResult{}, err
	}
	switch kind {
	case "summaries":
		page, err := t.devices.Summaries(ctx, q)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		output.Summaries, output.NextCursor, output.HasMore = page.Items, page.NextCursor, page.HasMore
	case "records":
		page, err := t.devices.Records(ctx, q)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		output.Records, output.NextCursor, output.HasMore = page.Items, page.NextCursor, page.HasMore
	case "changes":
		page, err := t.devices.Changes(ctx, q)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		output.Changes, output.NextCursor, output.HasMore = page.Items, page.NextCursor, page.HasMore
	case "workouts":
		page, err := t.devices.DeviceWorkouts(ctx, q)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		output.Workouts, output.NextCursor, output.HasMore = page.Items, page.NextCursor, page.HasMore
	default:
		return wire.MCPToolCallResult{}, ErrInvalidQuery
	}
	return jsonToolResult(output)
}

func parseQueryRange(start, end string) (time.Time, time.Time, error) {
	var startTime, endTime time.Time
	var err error
	if strings.TrimSpace(start) != "" {
		startTime, err = time.Parse(time.RFC3339, start)
		if err != nil {
			return time.Time{}, time.Time{}, ErrInvalidQuery
		}
	}
	if strings.TrimSpace(end) != "" {
		endTime, err = time.Parse(time.RFC3339, end)
		if err != nil {
			return time.Time{}, time.Time{}, ErrInvalidQuery
		}
	}
	return startTime, endTime, nil
}

func (t *Tools) listTells(ctx context.Context, raw json.RawMessage) (wire.MCPToolCallResult, error) {
	var args TellListArgs
	if err := decodeArgs(raw, &args); err != nil {
		return wire.MCPToolCallResult{}, err
	}
	counts, err := t.devices.tells.Counts(ctx)
	if err != nil {
		return wire.MCPToolCallResult{}, err
	}
	output := tellListOutput{Count: counts}
	if strings.TrimSpace(args.ID) != "" {
		tell, ok, err := t.devices.tells.Get(ctx, args.ID)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		if !ok {
			return wire.MCPToolCallResult{}, ErrNotFound
		}
		output.Tell = &tell
		return jsonToolResult(output)
	}
	page, err := t.devices.tells.List(ctx, TellQuery{Limit: args.Limit, Cursor: args.Cursor})
	if err != nil {
		return wire.MCPToolCallResult{}, err
	}
	output.Items, output.NextCursor, output.HasMore = page.Items, page.NextCursor, page.HasMore
	return jsonToolResult(output)
}

func (t *Tools) workoutReceipt(ctx context.Context, raw json.RawMessage) (wire.MCPToolCallResult, error) {
	var args WorkoutReceiptArgs
	if err := decodeArgs(raw, &args); err != nil {
		return wire.MCPToolCallResult{}, err
	}
	output := workoutReceiptOutput{}
	if strings.TrimSpace(args.WorkoutID) != "" {
		receipt, found, err := t.devices.workouts.Reconcile(ctx, args.WorkoutID)
		if err != nil {
			return wire.MCPToolCallResult{}, err
		}
		output.Found = found
		if found {
			output.Receipt = &receipt
		}
		return jsonToolResult(output)
	}
	page, err := t.devices.workouts.List(ctx, WorkoutReceiptQuery{Limit: args.Limit, Cursor: args.Cursor})
	if err != nil {
		return wire.MCPToolCallResult{}, err
	}
	output.Items, output.Total = page.Items, page.Total
	output.NextCursor, output.HasMore = page.NextCursor, page.HasMore
	return jsonToolResult(output)
}

func jsonToolResult(value any) (wire.MCPToolCallResult, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return wire.MCPToolCallResult{}, err
	}
	return wire.MCPToolCallResult{Text: string(raw)}, nil
}

func toolError(err error) error {
	var unavailable *UnavailableError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &unavailable):
		return &ext.Error{Code: "unavailable", Message: string(unavailable.Availability)}
	case errors.Is(err, ErrUnverifiedCaller), errors.Is(err, ErrSpaceMismatch), errors.Is(err, ErrSessionMismatch):
		return &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "verified Health-space caller required"}
	case errors.Is(err, ErrApproval), errors.Is(err, ErrWriteDenied):
		return &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "owner approval required"}
	case errors.Is(err, ErrNoDevice), errors.Is(err, ErrDeviceNotFound), errors.Is(err, ErrDeviceMismatch):
		return &ext.Error{Code: "unavailable", Message: "selected phone unavailable"}
	case errors.Is(err, ErrNotFound):
		return &ext.Error{Code: "not_found", Message: "not found"}
	case errors.Is(err, ErrConflict):
		return &ext.Error{Code: "conflict", Message: "request was already completed with different arguments"}
	case errors.Is(err, ErrInvalidQuery), errors.Is(err, ErrInvalidWrite):
		return &ext.Error{Code: "invalid_params", Message: "invalid parameters"}
	default:
		return tellError(err)
	}
}
