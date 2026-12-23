package startplan

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestApplyProjectsVisitorMarkAndLeavesOwnerUnmarked(t *testing.T) {
	makeDst := func(resume string) assistantwire.AgentStartParams {
		return assistantwire.AgentStartParams{
			MachineID: "box",
			Params:    map[string]any{"resume_session_id": resume, "launcher": "claude"},
			Plan: &assistantwire.AgentStartIntent{
				AgentStartSelection: assistantwire.AgentStartSelection{Launcher: "claude", AgentType: "claude"},
				ResumeSessionID:     assistantwire.AgentStartIntent{}.ResumeSessionID,
			},
		}
	}

	vis := makeDst("vis-agent")
	vis.Plan.ResumeSessionID = "vis-agent"
	if err := Apply(vis, assistantwire.AgentStartPlan{
		MachineID:           "box",
		Visitor:             true,
		AgentStartSelection: assistantwire.AgentStartSelection{Launcher: "claude", AgentType: "claude"},
	}); err != nil {
		t.Fatalf("Apply(visitor): %v", err)
	}
	if vis.Params["visitor"] != true {
		t.Fatalf("visitor plan did not set params[visitor]=true: %+v", vis.Params)
	}

	owner := makeDst("owner-agent")
	owner.Plan.ResumeSessionID = "owner-agent"
	if err := Apply(owner, assistantwire.AgentStartPlan{
		MachineID:           "box",
		AgentStartSelection: assistantwire.AgentStartSelection{Launcher: "claude", AgentType: "claude"},
	}); err != nil {
		t.Fatalf("Apply(owner): %v", err)
	}
	if _, has := owner.Params["visitor"]; has {
		t.Fatalf("owner plan unexpectedly set params[visitor]: %+v", owner.Params)
	}
}
