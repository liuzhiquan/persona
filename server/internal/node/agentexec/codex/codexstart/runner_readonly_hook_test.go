package codexstart_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	"github.com/nwverse/persona/server/internal/nodeclient"
)

func TestExecWithHookRefusesReadonlyReportToken(t *testing.T) {
	token := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name string
		env  []string
	}{{
		name: "inherited environment",
		env: []string{
			"PATH=/usr/bin",
			"PERSONA_LAUNCH_EXEC_HOOK=/opt/hooks/launch-hook",
			nodeclient.ReadonlyReportTokenEnv + "=" + token,
		},
	}, {
		name: "start file explicit environment",
		env: []string{
			"PATH=/usr/bin",
			"PERSONA_LAUNCH_EXEC_HOOK=/opt/hooks/launch-hook",
		},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			hookCalled := false
			probeCalled := false
			ports := codexstart.RunnerPorts{
				HookConfigured: func(env []string) bool { return true },
				HookEnvVar:     "PERSONA_LAUNCH_EXEC_HOOK",
				HookApply: func(context.Context, string, string, string, string, []string, []string, string, string, string) (string, []string, []string, bool, error) {
					hookCalled = true
					return "", nil, nil, false, errors.New("hook must not run with a reporting token")
				},
				ProbeNoDaemon: func(context.Context, string, []string) bool {
					probeCalled = true
					return true
				},
			}
			explicit := []string(nil)
			if tc.name == "start file explicit environment" {
				explicit = []string{nodeclient.ReadonlyReportTokenEnv + "=" + token}
			}
			_, _, _, _, err := codexstart.ExecWithHook(context.Background(), "/usr/bin/codex", []string{"codex"}, tc.env, explicit, ports)
			var startErr *codexstart.ReadonlyReportStartError
			if !errors.As(err, &startErr) || startErr.Reason() != "launch_hook_active" {
				t.Fatalf("ExecWithHook error = %v, want ReadonlyReportStartError(launch_hook_active)", err)
			}
			if hookCalled {
				t.Fatal("external launch hook received the launch environment")
			}
			if probeCalled {
				t.Fatal("Codex probe ran before refusing the token-bearing launch")
			}
		})
	}
}

func TestRunStartFileRefusesReadonlyReportTokenBeforeLaunchHook(t *testing.T) {
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	token := strings.Repeat("b", 64)
	hookCalled := false
	probeCalled := false
	ports := codexstart.RunnerPorts{
		NodeDataDir:    func() string { return "" },
		OpGuardActive:  func(string) bool { return false },
		StartProgram:   func(path string, _ bool, env []string) (string, []string, error) { return path, env, nil },
		GuardSymlinks:  func(context.Context, []string, []string, string, string) error { return nil },
		HookConfigured: func([]string) bool { return true },
		HookEnvVar:     "PERSONA_LAUNCH_EXEC_HOOK",
		HookApply: func(context.Context, string, string, string, string, []string, []string, string, string, string) (string, []string, []string, bool, error) {
			hookCalled = true
			return "", nil, nil, false, errors.New("hook must not run with a reporting token")
		},
		ProbeNoDaemon: func(context.Context, string, []string) bool {
			probeCalled = true
			return true
		},
	}
	err := codexstart.RunStartFile(codexstart.StartFile{
		Argv:                []string{"codex", "--version"},
		ReadonlyReportToken: token,
	}, true, ports)
	var startErr *codexstart.ReadonlyReportStartError
	if !errors.As(err, &startErr) || startErr.Reason() != "launch_hook_active" {
		t.Fatalf("RunStartFile error = %v, want ReadonlyReportStartError(launch_hook_active)", err)
	}
	if hookCalled {
		t.Fatal("external launch hook ran for a token-bearing start file")
	}
	if probeCalled {
		t.Fatal("Codex probe ran for a token-bearing start file")
	}
}
