package readonlyreport

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/proto"
)

const ServerName = "persona_reports"

// PeerRefusalMessage is returned to a local socket caller that is not the
// verified same-user personad mcp reporting helper.
const PeerRefusalMessage = "Read-only reporting calls require the verified local personad mcp reporting helper"

// SupportedPlatform reports whether a local read-only Codex start can hand
// reporting to the node through the sandbox-external persona_reports MCP
// server. Linux and macOS enforce Codex's kernel read-only sandbox; Windows
// keeps its restricted-socket reporting path.
func SupportedPlatform(goos string) bool {
	return goos == "linux" || goos == "darwin"
}

// UnavailableReason explains why a read-only Codex start gets no local
// reporting channel; "" means it gets one. An explicit --remote app-server,
// directly or through a managed launcher, runs its MCP servers off this
// machine. An external launch-exec hook receives the complete launch
// environment and may wrap the process, so a session-scoped reporting token is
// never attached while that hook is active.
func UnavailableReason(goos string, readOnly bool, binary string, directRemote, managedRemote, hookActive bool) string {
	switch {
	case !readOnly:
		return "not_read_only"
	case !SupportedPlatform(goos):
		return "unsupported_platform"
	case binary == "":
		return "missing_node_binary"
	case directRemote:
		return "remote_app_server"
	case managedRemote:
		return "managed_remote_app_server"
	case hookActive:
		return "launch_hook_active"
	default:
		return ""
	}
}

// Args returns the Codex config overrides for a directly launched read-only
// thread. The token reaches only the reporting helper through env_vars; model
// shell commands receive an empty value through shell_environment_policy.
// Codex rejects unannotated MCP calls under read-only with approval policy
// never, so each allowlisted reporting tool is approved individually.
func Args(binary string) []string {
	command, _ := json.Marshal(binary)
	enabledTools, _ := json.Marshal(assistantwire.ReadonlyReportToolNames)
	args := []string{
		"-c", "mcp_servers.persona_reports.command=" + string(command),
		"-c", `mcp_servers.persona_reports.args=["mcp"]`,
		"-c", `mcp_servers.persona_reports.env={PERSONA_TOOL_SET="readonly_reports",PERSONA_ASSISTANT="0",PERSONA_SESSION_ID="",PERSONA_A2A_TOKEN="",PERSONA_MCP_EXCLUDE_A2A="0"}`,
		"-c", `mcp_servers.persona_reports.env_vars=["PERSONA_HOME","` + nodeclient.ReadonlyReportTokenEnv + `"]`,
		"-c", `mcp_servers.persona_reports.enabled_tools=` + string(enabledTools),
	}
	for _, name := range assistantwire.ReadonlyReportToolNames {
		args = append(args, "-c", "mcp_servers.persona_reports.tools."+name+`.approval_mode="approve"`)
	}
	return append(args, "-c", `shell_environment_policy.set.`+nodeclient.ReadonlyReportTokenEnv+`=""`)
}

// AddThreadConfig adds the same scoped reporting MCP server, per-tool
// approvals, and shell token clearing to a prepared shared-daemon thread/start
// config. The session-lifetime, reusable token rides in the reporting server's
// own environment because the shared app-server does not share the pane's
// process environment; model shell commands still receive an empty token
// through shell_environment_policy.
func AddThreadConfig(params map[string]any, binary, home, token string) {
	if params == nil || token == "" {
		return
	}
	config, _ := params["config"].(map[string]any)
	if config == nil {
		config = map[string]any{}
		params["config"] = config
	}
	env := map[string]string{
		"PERSONA_TOOL_SET":                assistantwire.ReadonlyReportsToolSet,
		"PERSONA_ASSISTANT":               "0",
		"PERSONA_SESSION_ID":              "",
		"PERSONA_A2A_TOKEN":               "",
		"PERSONA_MCP_EXCLUDE_A2A":         "0",
		nodeclient.ReadonlyReportTokenEnv: token,
	}
	if home != "" {
		env["PERSONA_HOME"] = home
	}
	config["mcp_servers.persona_reports.command"] = binary
	config["mcp_servers.persona_reports.args"] = []string{"mcp"}
	config["mcp_servers.persona_reports.env"] = env
	config["mcp_servers.persona_reports.enabled_tools"] = slices.Clone(assistantwire.ReadonlyReportToolNames)
	for _, name := range assistantwire.ReadonlyReportToolNames {
		config["mcp_servers.persona_reports.tools."+name+".approval_mode"] = "approve"
	}
	config["shell_environment_policy.set."+nodeclient.ReadonlyReportTokenEnv] = ""
}

// LaunchHookGuard keeps the session-scoped reporting token out of an external
// launch-exec hook even if a stale launch environment still carries it.
func LaunchHookGuard(env []string) error {
	for _, kv := range env {
		if name, _, ok := strings.Cut(kv, "="); ok && name == nodeclient.ReadonlyReportTokenEnv {
			return codexstart.NewReadonlyReportStartError("launch_hook_active", errors.New("local read-only reporting token cannot cross the external launch hook; start without the hook or without local reporting"))
		}
	}
	return nil
}

// AllowedTool normalizes a wire tool name and reports whether the eight-tool
// read-only reporting allowlist permits it.
func AllowedTool(name string) bool {
	return assistantwire.IsReadonlyReportTool(compat.MCPToolIdentity(name))
}

// FilterTools keeps only allowlisted reporting tools in tools, clears generic
// loading marks and returns a new slice.
func FilterTools(tools []proto.Tool) []proto.Tool {
	return assistantwire.ReadonlyReportTools(tools, compat.MCPToolIdentity)
}

// PreparedStatusReply parses mcpServerStatus/list for persona_reports.
type PreparedStatusReply struct {
	statuses []preparedServerStatus
}

type preparedServerStatus struct {
	name          string
	runtimeStatus string
	toolsError    string
	tools         map[string]json.RawMessage
}

func (r *PreparedStatusReply) UnmarshalJSON(data []byte) error {
	var wire struct {
		Data []struct {
			Name          string                     `json:"name"`
			RuntimeStatus string                     `json:"runtimeStatus"`
			Tools         map[string]json.RawMessage `json:"tools"`
			ToolsError    string                     `json:"toolsError"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	r.statuses = r.statuses[:0]
	for _, item := range wire.Data {
		r.statuses = append(r.statuses, preparedServerStatus{
			name: item.Name, runtimeStatus: item.RuntimeStatus, toolsError: item.ToolsError, tools: item.Tools,
		})
	}
	return nil
}

// Check decides whether the prepared persona_reports channel is ready. Before
// the grant is bound the discovery query has no session, so a production Hub
// omits session-scoped tools such as expand_event (and may omit scope-gated
// A2A tools). Readiness therefore requires the session-independent reporting
// tools and rejects unauthorized tools; execution still enforces the full
// eight-tool allowlist and session authentication.
func (r PreparedStatusReply) Check() error {
	for _, status := range r.statuses {
		if status.name != ServerName {
			continue
		}
		if status.runtimeStatus != "connected" {
			return errors.New("persona_reports MCP server runtime status is \"" + status.runtimeStatus + "\", want connected")
		}
		if status.toolsError != "" {
			return errors.New("persona_reports MCP server tool discovery failed: " + status.toolsError)
		}
		for _, name := range []string{"report_to_supervisor", "todo_decisions", "todo_repositories_get"} {
			if _, ok := status.tools[name]; !ok {
				return errors.New("persona_reports MCP server is missing required tool \"" + name + "\"")
			}
		}
		for name := range status.tools {
			if !assistantwire.IsReadonlyReportTool(name) {
				return errors.New("persona_reports MCP server exposed unauthorized tool \"" + name + "\"")
			}
		}
		return nil
	}
	return errors.New("persona_reports MCP server is not loaded for the prepared thread")
}
