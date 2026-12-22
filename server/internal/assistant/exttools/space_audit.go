package exttools

import (
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/toolfold"
)

// AuditSpaceCatalog logs a Space conversation's final catalog that lacks a required
// tool, whatever runtime asked for it, and returns tools unchanged. audit is false
// for coding Agents and narrowed tool sets, whose catalogs are partial by design;
// space is only asked for when a required tool is missing. It runs on the list the
// caller finally gets, after visibility filtering and on a denied discovery's fallback.
func AuditSpaceCatalog(logf func(string, ...any), audit bool, space func() string, tools []proto.Tool) []proto.Tool {
	if !audit {
		return tools
	}
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	if missing := toolfold.MissingSpaceTools(names, ""); len(missing) > 0 && space() != "" {
		logf("assistant: event=persona_mcp_unavailable runtime=hub space=true reason=missing_tools missing=%s", strings.Join(missing, ","))
	}
	return tools
}
