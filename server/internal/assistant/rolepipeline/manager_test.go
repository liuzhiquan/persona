package rolepipeline

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

type dispatchTestHost struct {
	ManagerHost
	agent     string
	session   string
	active    bool
	nonGit    bool
	resolved  assistantwire.ResolvedLaunchWire
	unhandled bool
}

func (h *dispatchTestHost) Agent(string) (machine, session, agent, cwd string, ok bool) {
	if !h.active {
		return "", "", "", "", false
	}
	return "box", h.session, h.agent, "/non-git", true
}
func (h *dispatchTestHost) Confirmed(context.Context, string, assistantwire.RolePipelineStage) (any, string, string, error) {
	return nil, "", "", nil
}
func (h *dispatchTestHost) NonGit(context.Context, string, any) bool { return h.nonGit }
func (h *dispatchTestHost) ResolveLaunch(context.Context, string, assistantwire.LaunchDraftInput, any) (assistantwire.ResolvedLaunchWire, any, error) {
	return h.resolved, nil, nil
}
func (h *dispatchTestHost) ResolvedLaunchFor(string, string) (assistantwire.ResolvedLaunchWire, bool) {
	return assistantwire.ResolvedLaunchWire{}, false
}
func (h *dispatchTestHost) ObservedMode(string, string) string                   { return "" }
func (h *dispatchTestHost) CheckWorkerMode(string, string, string, string) error { return nil }

func TestPlanStageDispatchNonGitReusesCompatibleProducerWithoutWorktree(t *testing.T) {
	now := time.Now()
	p := testPipeline(t, 2)
	p.State, p.Current = assistantwire.RolePipelineRunning, 1
	p.Stages[1].Worktree = true
	p.StageSessions = []assistantwire.RolePipelineStageSession{
		{StageIndex: 1, MachineID: "box", SessionID: "s1", Agent: "claude", Launcher: "isoline-claude", Cwd: "/non-git", At: now},
	}
	host := &dispatchTestHost{
		agent: "claude", session: "s1", active: true, nonGit: true,
		resolved: assistantwire.ResolvedLaunchWire{Machine: "box", Workdir: "/non-git", Runtime: "claude", LegacyLauncher: "isoline-claude", Capability: "workspace"},
	}
	plan, err := PlanStageDispatch(context.Background(), host, "todo_1", p, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if plan == nil || !plan.Existing || plan.Launch.Worktree || plan.Target.Worktree {
		t.Fatalf("non-Git compatible producer plan = %+v", plan)
	}
	host.active = false
	host.resolved = assistantwire.ResolvedLaunchWire{Machine: "box", Workdir: "/non-git", Runtime: "claude", LegacyLauncher: "isoline-claude", Capability: "workspace"}
	plan, err = PlanStageDispatch(context.Background(), host, "todo_1", p, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if plan == nil || plan.Existing || plan.Launch.Worktree || plan.Target.Worktree {
		t.Fatalf("non-Git fresh worker plan = %+v", plan)
	}
}
