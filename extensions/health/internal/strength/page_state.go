package strength

import (
	"encoding/json"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// pageState is the feature-local half of the opaque page state. The root owns
// routing and sees the leading "page" field; unknown fields written by newer
// clients are ignored here but are not preserved when this page re-encodes.
type pageState struct {
	Page     string `json:"page,omitempty"`
	Exercise string `json:"exercise,omitempty"`
	Workout  string `json:"workout,omitempty"`
	Draft    string `json:"draft,omitempty"`
	Days     int    `json:"days,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	// Rev accepts the legacy strength.edit spelling.
	Rev    int64  `json:"rev,omitempty"`
	Op     string `json:"op,omitempty"`
	Warmup bool   `json:"warmup,omitempty"`
}

func parsePageState(raw string) (pageState, error) {
	state := pageState{Page: "strength", Days: 30}
	if len(raw) > healthapi.MaxStateBytes {
		return state, healthapi.ErrInvalidState
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			return state, healthapi.ErrInvalidState
		}
	}
	switch state.Page {
	case "", "strength", "strength.overview", "strength.home":
		state.Page = "strength"
	case "strength.exercises", "strength.exercise":
		if state.Page == "strength.exercise" {
			if !validRecordID(state.Exercise, 128) {
				return state, healthapi.ErrInvalidState
			}
		}
	case "strength.workouts", "strength.workout":
		if state.Page == "strength.workout" && !validRecordID(state.Workout, 128) {
			return state, healthapi.ErrInvalidState
		}
	case "strength.plans":
	case "strength.report":
	case "strength.draft", "strength.edit":
		state.Page = "strength.draft"
		if !validRecordID(state.Draft, 128) {
			return state, healthapi.ErrInvalidState
		}
	default:
		return state, healthapi.ErrInvalidState
	}
	if state.Days != 30 && state.Days != 90 && state.Days != 365 {
		state.Days = 30
	}
	if state.Revision == 0 && state.Rev != 0 {
		state.Revision = state.Rev
	}
	if state.Revision < 0 {
		return state, healthapi.ErrInvalidState
	}
	if state.Op != "" && !validCommandID(CommandID(state.Op)) {
		return state, healthapi.ErrInvalidState
	}
	return state, nil
}

func encodePageState(state pageState) (string, error) {
	state.Rev = 0
	if state.Page == "" || state.Page == "strength.overview" || state.Page == "strength.home" {
		state.Page = "strength"
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(raw) > healthapi.MaxStateBytes {
		return "", healthapi.ErrInvalidState
	}
	return string(raw), nil
}

func stateWith(page string) pageState {
	return pageState{Page: page, Days: 30}
}
