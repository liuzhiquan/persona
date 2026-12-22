package projection

import "github.com/nwverse/persona/server/internal/assistantwire"

// PlannedRun is who a launch the manager resolved names, or nil for one without a computer or an engine. What a plan only
// asked for does not count: a launcher may carry the owner's own name, which says no engine.
func PlannedRun(launch *assistantwire.ResolvedLaunchWire) *assistantwire.TaskPlannedRun {
	if launch == nil || launch.Machine == "" || launch.Runtime == "" {
		return nil
	}
	return &assistantwire.TaskPlannedRun{
		MachineID: launch.Machine, Runtime: assistantwire.TaskRuntimeName(launch.Runtime), Model: assistantwire.TaskModelName(launch.Model),
	}
}
