package integration_test

import (
	"context"
	"net/http"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/healthhost"
)

// Health is opt-in since #38778, and the Health space refuses without the module's layer. These tests resolve Health
// space targets, not Health itself, so a no-op layer stands in for the module (as the larkhost spy in
// target_resolve_test.go does for Lark); linking all modules here would provide larkhost twice.
type noopHealthLayer struct{}

func (noopHealthLayer) Items(context.Context) ([]string, error) { return nil, nil }
func (noopHealthLayer) CardAction(context.Context, healthhost.CardAction) (healthhost.CardResult, error) {
	return healthhost.CardResult{}, nil
}
func (noopHealthLayer) WorkoutReceived(context.Context, assistantwire.StrengthWorkout) error {
	return nil
}
func (noopHealthLayer) WorkoutReport(context.Context, string, string) (assistantwire.StrengthReportPrompt, bool, error) {
	return assistantwire.StrengthReportPrompt{}, false, nil
}
func (noopHealthLayer) StrengthAtlasChanged(context.Context)                      {}
func (noopHealthLayer) Routes(func(pattern string, fn http.HandlerFunc))          {}
func (noopHealthLayer) Tool(context.Context, healthhost.ToolCall) (string, error) { return "", nil }
func (noopHealthLayer) ReminderLoop(context.Context)                              {}

func init() {
	healthhost.Provide(healthhost.ModuleID, func(healthhost.Host) healthhost.Layer { return noopHealthLayer{} })
}
