package cursor

import (
	"fmt"
	"strings"

	"github.com/nwverse/persona/server/internal/agentjson"
)

// cursorAssistantRecoveryState describes why a Cursor assistant session could not be
// transparently rebound after a restart and what safe recovery action is available.
type cursorAssistantRecoveryState struct {
	Reason         string
	Message        string
	StalePID       int
	CanCloseReload bool
}

func (r cursorAssistantRecoveryState) active() bool {
	return strings.TrimSpace(r.Reason) != ""
}

func (r cursorAssistantRecoveryState) wireMap() agentjson.Object {
	m := agentjson.Object{
		"reason":            r.Reason,
		"message":           r.Message,
		"can_close_reload":  r.CanCloseReload,
		"needs_new_session": !r.CanCloseReload,
	}
	if r.StalePID > 1 {
		m["stale_pid"] = r.StalePID
	}
	return m
}

// AssistantRecoveryState is shared with the node, which owns the recovery table.
type AssistantRecoveryState = cursorAssistantRecoveryState

func (r cursorAssistantRecoveryState) Active() bool { return r.active() }

func cursorAssistantRecoveryMessage(reason string, pid int) (msg string, canCloseReload bool) {
	switch reason {
	case "start_mark_mismatch":
		return fmt.Sprintf("Previous Cursor assistant worker binding failed process start-mark verification (pid %d may have been reused). Close or exit any old worker to cold-reload, or start a new chat.", pid), false
	case "lineage_mismatch":
		return fmt.Sprintf("Previous Cursor assistant worker (pid %d) is outside this node's process tree after restart. Exit the old worker to cold-reload, or start a new chat.", pid), false
	case "cwd_mismatch", "record_invalid":
		return "Persisted Cursor assistant binding metadata was invalid or modified. Close the session to cold-reload, or start a new chat.", true
	case "ordinary_worker_conflict":
		return "This Cursor session is currently running as an ordinary Cursor worker and cannot be hot-upgraded to an assistant session. Close the worker to cold-reload, or start a new chat.", true
	case "external_worker_unverified":
		return fmt.Sprintf("Cursor assistant session store is held by unverified process pid %d. Exit that process to cold-reload, or start a new chat.", pid), false
	default:
		return "Cursor assistant binding could not be safely verified after restart. Close the session to cold-reload, or start a new chat.", false
	}
}

func AssistantRecoveryMessage(reason string, pid int) (msg string, canCloseReload bool) {
	return cursorAssistantRecoveryMessage(reason, pid)
}
