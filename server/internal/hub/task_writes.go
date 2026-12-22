package hub

import (
	"net/http"
	"slices"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/routeowner"
	"github.com/nwverse/persona/server/internal/i18n"
)

// taskWriteRelay follows the Task detail selector. Each command and its receipt
// belong to one Manager, including when there are other connected Managers.
func (h *Hub) taskWriteRelay(pattern string) http.HandlerFunc {
	kind := todoReceiptRoutes[pattern]
	inbox := slices.Contains(assistantwire.TaskInboxRoutes, pattern)
	decisionLater := pattern == assistantwire.RouteTaskDecisionLater || pattern == assistantwire.RouteTaskUndoDecisionLater
	var relay http.HandlerFunc = func(w http.ResponseWriter, r *http.Request) {
		id := managerOfContext(r)
		targets := h.taskTargets(w, []string{id}, true)
		if len(targets) == 0 {
			return
		}
		if (inbox && !targets[0].inbox) || (decisionLater && !targets[0].decisionLater) {
			writeErrCode(w, http.StatusConflict, assistantwire.CodeTaskContractsUnavailable, i18n.Err("assistant-task_reads.contracts_unavailable"))
			return
		}
		r = withTaskConnection(r, targets[0])
		if kind == todoAnswerOp || kind == todoCreateOp && r.Header.Get("X-Persona-Op-Id") != "" {
			h.forwardSend(w, r, id)
			return
		}
		h.forwardHTTP(w, r, id)
	}
	if slices.Contains(storedTerminalTexts, pattern) {
		relay = h.withoutTerminalControls(relay)
	}
	if kind != "" {
		relay = h.withTodoReceipt(kind, relay)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		by := h.byRequest
		if routeowner.TodoOwnerRoute(pattern) {
			by = h.byTodo
		}
		if id, ok := h.owner(w, r, by); ok {
			relay(w, withManager(r, id))
		}
	}
}
