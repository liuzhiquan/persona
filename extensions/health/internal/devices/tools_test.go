package devices

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func extErrorCode(err error) string {
	var target *ext.Error
	if errors.As(err, &target) {
		return target.Code
	}
	return ""
}

func callEnvelope(t *testing.T, tool string, args json.RawMessage, conversation string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(wire.MCPToolCallParams{
		Contribution:   wire.MCPToolName(tool),
		Args:           wire.MCPToolArguments(args),
		ConversationID: wire.ConnectorConversationID(conversation),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func doEnvelope(t *testing.T, tool, requestID string, args json.RawMessage) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(wire.MCPToolDoParams{
		Contribution: wire.MCPToolName(tool),
		Args:         wire.MCPToolArguments(args),
		RequestID:    wire.MCPToolRequestID(requestID),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestToolsRejectUnverifiedSelfReportedAndMismatchedSessions(t *testing.T) {
	env := newTestEnv(t, nil)
	tools := NewTools(env.devices)
	ctx := context.Background()
	raw := callEnvelope(t, ToolTellList, json.RawMessage(`{}`), "")

	if _, err := tools.Call(ctx, VerifiedCaller{}, raw); extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("zero caller: %v code=%q", err, extErrorCode(err))
	}
	otherSpace, _ := BindCaller("install-1", "assistant", "", SourceTool)
	if _, err := tools.Call(ctx, otherSpace, raw); extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("wrong space: %v", err)
	}

	smuggled := callEnvelope(t, ToolTellList, json.RawMessage(`{"session_id":"session-self"}`), "")
	if _, err := tools.Call(ctx, testCaller(t), smuggled); extErrorCode(err) != "invalid_params" {
		t.Fatalf("session in args: %v code=%q", err, extErrorCode(err))
	}
	forgedSource := callEnvelope(t, ToolTellReceive, json.RawMessage(`{"client_id":"client-1","text":"hello","source":"watch"}`), "")
	if _, err := tools.Describe(ctx, testCaller(t), forgedSource); extErrorCode(err) != "invalid_params" {
		t.Fatalf("source in args: %v code=%q", err, extErrorCode(err))
	}

	if _, err := tools.Call(ctx, testCaller(t), callEnvelope(t, ToolTellList, json.RawMessage(`{}`), "conversation-self")); extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("unverified envelope conversation: %v", err)
	}
	bound, _ := BindCaller("install-1", HealthSpaceID, "conversation-1", SourceTool)
	if _, err := tools.Call(ctx, bound, callEnvelope(t, ToolTellList, json.RawMessage(`{}`), "conversation-2")); extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("mismatched conversation: %v", err)
	}
	result, err := tools.Call(ctx, bound, callEnvelope(t, ToolTellList, json.RawMessage(`{}`), "conversation-1"))
	if err != nil || result.Text == "" {
		t.Fatalf("matching verified conversation: %+v %v", result, err)
	}
}

func TestTellWriteRequiresApprovalAndDoIsIdempotent(t *testing.T) {
	env := newTestEnv(t, nil)
	tools := NewTools(env.devices)
	ctx := context.Background()
	args := json.RawMessage(`{"client_id":"client-1","text":"drink water"}`)
	describeRaw := callEnvelope(t, ToolTellReceive, args, "")

	if _, err := tools.Call(ctx, testCaller(t), describeRaw); extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("call on write tool: %v", err)
	}
	description, err := tools.Describe(ctx, testCaller(t), describeRaw)
	if err != nil || strings.TrimSpace(description.Summary) == "" {
		t.Fatalf("describe=%+v err=%v", description, err)
	}
	if counts, _ := env.store.TellCounts(ctx); counts.Total() != 0 {
		t.Fatalf("describe had a side effect: %+v", counts)
	}

	doRaw := doEnvelope(t, ToolTellReceive, "request-1", args)
	if _, err := tools.Do(ctx, testCaller(t), doRaw); extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("unapproved do: %v code=%q", err, extErrorCode(err))
	}
	if counts, _ := env.store.TellCounts(ctx); counts.Total() != 0 {
		t.Fatalf("unapproved do wrote: %+v", counts)
	}

	first, err := tools.Do(ctx, approvedCaller(t, "request-1"), doRaw)
	if err != nil || first.Text == "" {
		t.Fatalf("approved do: %+v %v", first, err)
	}
	second, err := tools.Do(ctx, approvedCaller(t, "request-1"), doRaw)
	if err != nil || second.Text != first.Text {
		t.Fatalf("replayed do: %+v %v", second, err)
	}
	if counts, _ := env.store.TellCounts(ctx); counts.Received != 1 {
		t.Fatalf("do replay created entries: %+v", counts)
	}

	changed := doEnvelope(t, ToolTellReceive, "request-1", json.RawMessage(`{"client_id":"client-1","text":"different"}`))
	if _, err := tools.Do(ctx, approvedCaller(t, "request-1"), changed); extErrorCode(err) != "conflict" {
		t.Fatalf("same request id changed args: %v code=%q", err, extErrorCode(err))
	}
}

func TestWorkoutToolSubmitsAndReadsReceipt(t *testing.T) {
	env := newTestEnv(t, func(options *Options) { options.Tasks = newFakeWorkoutTasks() })
	tools := NewTools(env.devices)
	ctx := context.Background()
	report := testWorkoutReport("workout-tool-1")
	args, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	doRaw := doEnvelope(t, ToolWorkoutReport, "workout-request-1", args)
	if _, err := tools.Do(ctx, approvedCaller(t, "workout-request-1"), doRaw); err != nil {
		t.Fatalf("workout do: %v", err)
	}

	lookupArgs, _ := json.Marshal(WorkoutReceiptArgs{WorkoutID: report.ID})
	result, err := tools.Call(ctx, testCaller(t), callEnvelope(t, ToolWorkoutReceipt, lookupArgs, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, `"found":true`) || !strings.Contains(result.Text, report.ID) {
		t.Fatalf("receipt result: %s", result.Text)
	}
}

func TestDescribeApprovalSummariesAreLocalizedAndUTF8Safe(t *testing.T) {
	env := newTestEnv(t, nil)
	tools := NewTools(env.devices)
	ctx := context.Background()
	longText := strings.Repeat("健康", 200)
	tellArgs, _ := json.Marshal(TellReceiveArgs{ClientID: "client-1", Text: longText})
	workoutArgs, _ := json.Marshal(WorkoutReportArgs{WorkoutReport: testWorkoutReport("workout-describe-1")})
	fragments := map[string]string{
		"en":      "approved conversation pipeline",
		"ja":      "承認済みの会話パイプライン",
		"zh-Hans": "已批准的对话流程",
	}
	workoutFragments := map[string]string{
		"en":      "after approval",
		"ja":      "承認後",
		"zh-Hans": "批准后",
	}
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		caller := testCaller(t).WithLocale(lang)
		tellDescription, err := tools.Describe(ctx, caller, callEnvelope(t, ToolTellReceive, tellArgs, ""))
		if err != nil {
			t.Fatalf("%s tell describe: %v", lang, err)
		}
		if !utf8.ValidString(tellDescription.Summary) || !strings.Contains(tellDescription.Summary, "…") {
			t.Fatalf("%s tell summary is not safely truncated: %q", lang, tellDescription.Summary)
		}
		if !strings.Contains(tellDescription.Summary, fragments[lang]) {
			t.Fatalf("%s tell summary was not localized: %q", lang, tellDescription.Summary)
		}
		wantTell := tr(lang, "approval.tell_receive", "text", previewText(longText, 240))
		if tellDescription.Summary != wantTell {
			t.Fatalf("%s tell summary=%q, want %q", lang, tellDescription.Summary, wantTell)
		}

		workoutDescription, err := tools.Describe(ctx, caller, callEnvelope(t, ToolWorkoutReport, workoutArgs, ""))
		if err != nil {
			t.Fatalf("%s workout describe: %v", lang, err)
		}
		if !strings.Contains(workoutDescription.Summary, workoutFragments[lang]) {
			t.Fatalf("%s workout summary was not localized: %q", lang, workoutDescription.Summary)
		}
	}
}

func TestDeviceQueryToolDoesNotHideOfflineAsEmpty(t *testing.T) {
	env := newTestEnv(t, nil)
	tools := NewTools(env.devices)
	ctx := context.Background()
	args, _ := json.Marshal(DevicesQueryArgs{Kind: "records"})
	env.transport.SetDevices([]Device{testDevice("phone-selected", false, PermissionGranted)})
	_, err := tools.Call(ctx, testCaller(t), callEnvelope(t, ToolDevicesQuery, args, ""))
	if extErrorCode(err) != "unavailable" {
		t.Fatalf("offline query error=%v code=%q", err, extErrorCode(err))
	}
	statusArgs, _ := json.Marshal(DevicesQueryArgs{Kind: "status"})
	result, err := tools.Call(ctx, testCaller(t), callEnvelope(t, ToolDevicesQuery, statusArgs, ""))
	if err != nil || !strings.Contains(result.Text, `"availability":"offline"`) {
		t.Fatalf("status result=%s err=%v", result.Text, err)
	}
}
