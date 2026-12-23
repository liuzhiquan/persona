package managerhost

import (
	"testing"

	"github.com/nwverse/persona/server/internal/managerconf"
)

func TestManagerRestartSupervised(t *testing.T) {
	const id = "m-123abc"
	for _, tc := range []struct {
		name, deploy, override, invocation, label string
		pid                                       int
		supervised                                bool
	}{
		{name: "service flag alone", deploy: DeployService, pid: 42},
		{name: "systemd", deploy: DeployService, pid: 42, invocation: "service", supervised: true},
		{name: "installed launch agent", deploy: DeployService, pid: 42, label: managerconf.LaunchdLabel(id), supervised: true},
		{name: "terminal", deploy: DeployService, pid: 42, label: "0"},
		{name: "another launch agent", deploy: DeployService, pid: 42, label: managerconf.LaunchdLabel("other")},
		{name: "Docker main process", deploy: "docker", pid: 1, supervised: true},
		{name: "manual shell in Docker", deploy: "docker", pid: 42},
		{name: "explicit supervisor", deploy: "external", pid: 42, override: "1", supervised: true},
		{name: "child of a supervised hub", deploy: "child", pid: 42, override: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PERSONA_SUPERVISED", tc.override)
			t.Setenv("INVOCATION_ID", tc.invocation)
			t.Setenv("XPC_SERVICE_NAME", tc.label)
			if got := RestartSupervised(id, tc.deploy, tc.pid); got != tc.supervised {
				t.Errorf("supervised = %v, want %v", got, tc.supervised)
			}
		})
	}
}
