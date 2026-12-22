package toolfold

import "slices"

// spaceRequiredTools are the Persona tools every Space conversation starts with, on every runtime.
var spaceRequiredTools = [...]string{"kb_search", "kb_get", "decisions_query"}

// MissingSpaceTools returns the required Space tools absent from names, which may carry prefix.
//
// Space and Main catalogs fold decisions_query behind the discovery pair and keep the others direct. The compact
// Leader surface (recognised by its direct leader_progress) folds all three behind the pair, where they stay
// reachable through persona_tools_search and persona_tool_call, so nothing is missing there.
func MissingSpaceTools(names []string, prefix string) []string {
	has := func(name string) bool {
		return slices.Contains(names, name) || slices.Contains(names, prefix+name)
	}
	folded := has("persona_tools_search") && has("persona_tool_call")
	if folded && has("leader_progress") {
		return nil
	}
	var missing []string
	for _, name := range spaceRequiredTools {
		if !has(name) && !(folded && name == "decisions_query") {
			missing = append(missing, name)
		}
	}
	return missing
}
