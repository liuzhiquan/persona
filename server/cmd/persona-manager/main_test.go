package main

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/depguard"
)

// The manager's program links none of the hub's own packages (its server, its edge, its command line and the web app
// it serves, push and the relay's), on every platform the guards check (docs/server/server.md "Programs"). The
// manager talks to the hub over the bus only. HubOwn is prefix-matched, so an extracted internal/hub subpackage is
// rejected here as well without being listed separately.
func TestPersonaManagerDoesNotLinkTheHub(t *testing.T) {
	for _, target := range depguard.Platforms {
		goos, goarch, _ := strings.Cut(target, "/")
		for _, dep := range depguard.Deps(t, ".", goos, goarch) {
			if depguard.IsHubOwn(dep) {
				t.Errorf("persona-manager (%s) links %s, the hub's", target, dep)
			}
		}
	}
}

// controlPlaneRoots are the manager's control-plane package trees. The whole persona-manager program embeds the local
// node (persona-manager node: nodecmd -> node -> internal/node/agentexec/...), so its full dependency closure
// legitimately contains the device plane; the execution-root isolation guard therefore checks these control-plane
// closures instead. TestPersonaManagerDoesNotLinkTheHub still guards the whole binary against the hub's packages.
var controlPlaneRoots = []string{
	"internal/assistant/...",
	"internal/manager/...",
	"internal/managercli/...",
	"internal/devices/...",
	"internal/extmgr/...",
}

// TestPersonaManagerDoesNotLinkTheNodeAgentExecRoot pins the Wave 10 (#33387) device-plane boundary. W10-1 sinks the
// agentexec execution domain under internal/node/<domain>; the descriptor facts themselves live in the plane-neutral
// Shared leaf internal/agentdesc, which the control plane (assistant/models) links directly. The manager embeds the
// local node (persona-manager node) and therefore its whole binary still links the legacy top-level internal/agentexec
// contract and the re-homed internal/node/agentexec execution root through nodecmd -> node. The control plane itself
// must never link internal/node/agentexec, directly or through a non-Shared leaf, so this guard walks the
// control-plane package closures on every platform.
func TestPersonaManagerDoesNotLinkTheNodeAgentExecRoot(t *testing.T) {
	for _, target := range depguard.Platforms {
		goos, goarch, _ := strings.Cut(target, "/")
		deps := depguard.PatternDeps(t, ".", controlPlaneRoots, goos, goarch)
		var linksSharedDesc bool
		for _, dep := range deps {
			if depguard.ManagerForbiddenDeviceDep(dep) {
				t.Errorf("persona-manager control plane (%s) links %s, the re-homed device execution root %s: "+
					"reach agent descriptors through the Shared internal/agentdesc leaf instead",
					target, dep, depguard.NodeAgentExecRoot)
			}
			if dep == "internal/agentdesc" {
				linksSharedDesc = true
			}
		}
		if !linksSharedDesc {
			t.Errorf("persona-manager control plane (%s) does not link the Shared internal/agentdesc descriptor leaf: "+
				"the control-plane descriptor path must stay on the plane-neutral leaf", target)
		}
	}
}
