package projection

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestPlannedRunNamesAResolvedLaunchOnly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		launch *assistantwire.ResolvedLaunchWire
		want   *assistantwire.TaskPlannedRun
	}{
		{"no launch", nil, nil},
		{"no computer", &assistantwire.ResolvedLaunchWire{Runtime: "claude", Model: "example-model"}, nil},
		{"no engine", &assistantwire.ResolvedLaunchWire{Machine: "example-computer", LegacyLauncher: "work"}, nil},
		{"no model", &assistantwire.ResolvedLaunchWire{Machine: "example-computer", Runtime: "codex"},
			&assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "codex"}},
		{"all three", &assistantwire.ResolvedLaunchWire{Machine: "example-computer", Runtime: "claude", Model: "example-model"},
			&assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "claude", Model: "example-model"}},
	} {
		got := PlannedRun(tc.launch)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
