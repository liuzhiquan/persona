package models

import (
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/assistant/dispatchcap"
)

// Independent defaults for background work that would otherwise ride on the main conversation's model (#38845).
// Both purposes inherit the main conversation's record until the owner gives them a binding of their own, so a hub
// that never sets them resolves exactly as before, and setting them never reads or writes the main record.
const (
	// PurposeScheduleDefault is the default model of a scheduled task (a follow-up or a routine) that names no tier,
	// launcher, model or effort of its own.
	PurposeScheduleDefault = dispatchcap.PurposeScheduleDefault
	// PurposeWorkoutReport is the model of the automatic post-workout analysis, a scheduled task in the Health space.
	PurposeWorkoutReport = dispatchcap.PurposeWorkoutReport
	// WorkoutTaskIDPrefix starts the id of every automatic workout report task (assistant/workouts).
	WorkoutTaskIDPrefix = "workout-"
)

// TaskDefaultPurpose is the purpose whose record a scheduled task's model follows until the task is given its own:
// the workout analysis for a workout report, the scheduled-task default for every other task.
func TaskDefaultPurpose(taskID string) string {
	if strings.HasPrefix(taskID, WorkoutTaskIDPrefix) {
		return PurposeWorkoutReport
	}
	return PurposeScheduleDefault
}

// SettingsModelGroupIDs returns the model-config purposes exposed through persona_settings (model_config.<id>).
func SettingsModelGroupIDs() []string {
	return append(slices.Clone(BackgroundModelGroupIDs), PurposeLarkAgent, PurposeLarkxGuest, PurposeScheduleDefault, PurposeWorkoutReport)
}

// IsConversationModelGroup reports whether id uses the conversation-override persona_settings contract:
// sparse {provider, model, effort} edits, a provider string, or null to revert to Conversation defaults.
func IsConversationModelGroup(id string) bool {
	return id == PurposeLarkAgent || id == PurposeLarkxGuest || id == PurposeScheduleDefault || id == PurposeWorkoutReport
}

// taskBaselinePurpose says whether parent is a purpose a scheduled task's baseline may come from.
func taskBaselinePurpose(parent string) bool {
	return parent == "assistant" || parent == PurposeScheduleDefault || parent == PurposeWorkoutReport
}
