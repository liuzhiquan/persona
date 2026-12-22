package mcpcatalog

import (
	"slices"
	"sync/atomic"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// RequiresSpaceTools reports whether a conversation must start with the Space tools: one in a
// Space that is no Inbox or guest conversation, and no scheduled routine or narrower tool set
// (a supervision round), whose catalogs are partial by design.
func RequiresSpaceTools(inSpace, inbox, guest bool, routine, toolSet string) bool {
	return inSpace && !inbox && !guest && routine == "" && toolSet == ""
}

// ObserveStart checks the tool list a runtime started with. A Space conversation
// lacking a required tool is logged, marked for rebuild and given a notice to show.
func (g *MissingGuard) ObserveStart(id string, tools []string, eligible, space bool, logf func(string, ...any)) string {
	label := id[:min(len(id), 8)]
	if eligible && space {
		if missing := MissingSpaceTools(tools); len(missing) > 0 {
			u := &Unavailable{reason: "missing_tools", missing: missing}
			logf("assistant %s: %s action=rebuild_on_idle", label, u.Event("claude", true))
			g.Observe(id, nil, true)
			return i18n.T(i18n.Default, "node-codex-assistant.persona_tools_unavailable", i18n.Args{"reason": u.Error()})
		}
	}
	if g.Observe(id, tools, eligible) {
		logf("assistant %s: event=missing_persona_mcp persona_tools=0 action=rebuild_on_idle", label)
	}
	return ""
}

// SwapTools stores id's sorted startup tools and returns how they differ from the
// last start; a first start differs in nothing. The caller holds the map's lock.
func SwapTools(last *map[string][]string, id string, tools []string) (added, gone []string) {
	tools = slices.Sorted(slices.Values(tools))
	if *last == nil {
		*last = map[string][]string{}
	}
	before, known := (*last)[id]
	(*last)[id] = tools
	if !known {
		return nil, nil
	}
	return DiffTools(before, tools)
}

// TurnNotice carries a startup problem to the turn's result, so it is never silent.
type TurnNotice struct{ text atomic.Pointer[string] }

// Set replaces the notice; "" clears it.
func (t *TurnNotice) Set(text string) { t.text.Store(&text) }

// Wrap adds the notice to a turn that reports no failure of its own.
func (t *TurnNotice) Wrap(failure, kind string) (string, string) {
	if text := t.text.Load(); failure == "" && text != nil && *text != "" {
		return *text, proto.TurnErrorUser
	}
	return failure, kind
}
