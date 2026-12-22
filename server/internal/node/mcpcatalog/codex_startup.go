package mcpcatalog

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/toolfold"
)

// DefaultCodexStartupWait bounds the wait before a turn. It is longer than the
// startup_timeout_sec the node gives Codex, so Codex's own verdict arrives first.
const DefaultCodexStartupWait = 65 * time.Second

// DefaultCodexReloadWait is the budget of the wait after a reload, apart from the first.
const DefaultCodexReloadWait = 45 * time.Second

// DefaultCodexLegacyGrace is how long an app-server without the status list may stay
// silent before the turn goes ahead unchecked.
const DefaultCodexLegacyGrace = 10 * time.Second

// deliveredNone is the wire value sessionexec.DeliveredNone: nothing reached the runtime.
const deliveredNone = "none"

const codexStartupNotification = "mcpServer/startupStatus/updated"

// MissingSpaceTools returns the required Space tools absent from tools, bare or prefixed.
func MissingSpaceTools(tools []string) []string {
	return toolfold.MissingSpaceTools(tools, PersonaToolPrefix)
}

// Unavailable says why a conversation cannot start a turn with its Persona tools.
type Unavailable struct {
	// reason is "startup_failed", "startup_timeout" or "missing_tools".
	reason  string
	missing []string
	detail  string
}

func (u *Unavailable) Error() string {
	if len(u.missing) > 0 {
		return u.reason + ": " + strings.Join(u.missing, ", ")
	}
	return u.reason + ": " + u.detail
}

// Event is the structured log line of this failure.
func (u *Unavailable) Event(runtime string, space bool) string {
	return fmt.Sprintf("event=persona_mcp_unavailable runtime=%s space=%t reason=%s missing=%s detail=%q",
		runtime, space, u.reason, strings.Join(u.missing, ","), u.detail)
}

// Caller sends one request to the Codex app-server.
type Caller func(ctx context.Context, method string, params, out any) error

// CodexStartup tracks the Persona MCP server of one Codex app-server connection.
// Its zero value is unarmed and never blocks: the connection configured no such server.
type CodexStartup struct {
	// wait, reloadWait and legacyGrace override the defaults above.
	wait, reloadWait, legacyGrace time.Duration

	mu      sync.Mutex
	armed   bool
	space   bool
	logf    func(string, ...any)
	ready   bool
	status  string
	detail  string
	changed chan struct{}
	// heard is set once any startup notification arrived: that app-server reports its servers.
	heard bool
}

// Arm marks the connection as one whose thread was given the Persona MCP server.
// space requires the Space tools; logf receives the structured events.
func (s *CodexStartup) Arm(space bool, logf func(string, ...any)) {
	s.mu.Lock()
	s.armed, s.space, s.logf = true, space, logf
	s.mu.Unlock()
}

// StartTurn sends turn/start only once the Persona tools are there, and returns when it
// sent it, so the wait is not counted as the model's first-token latency.
func (s *CodexStartup) StartTurn(ctx context.Context, thread string, call Caller, params, out any) (time.Time, error) {
	if err := s.Await(ctx, thread, call); err != nil {
		var u *Unavailable
		if !errors.As(err, &u) {
			return time.Time{}, err
		}
		s.mu.Lock()
		space, logf := s.space, s.logf
		s.mu.Unlock()
		if logf != nil {
			logf("%s", u.Event("codex", space))
		}
		// Nothing was sent, so the Hub may offer the message again.
		data, _ := json.Marshal(map[string]any{"delivered": deliveredNone, "reason": u.reason, "missing": u.missing})
		return time.Time{}, &rpc.Error{Code: "persona_tools_" + u.reason, Data: data,
			Message: i18n.T(i18n.From(ctx), "node-codex-assistant.persona_tools_unavailable", i18n.Args{"reason": u.Error()})}
	}
	sentAt := time.Now()
	return sentAt, call(ctx, "turn/start", params, out)
}

// Observe records an app-server notification and logs a Persona startup failure.
func (s *CodexStartup) Observe(method string, params json.RawMessage) {
	if method != codexStartupNotification {
		return
	}
	var p struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(params, &p) != nil || p.Name != "persona" {
		return
	}
	failed := p.Status == "failed" || p.Status == "cancelled"
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.detail, s.heard = p.Status, p.Error, true
	if failed {
		s.ready = false
		if s.logf != nil {
			s.logf("event=persona_mcp_status runtime=codex status=%s space=%t detail=%q", p.Status, s.space, p.Error)
		}
	}
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

func (s *CodexStartup) snapshot() (status, detail string, changed <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	return s.status, s.detail, s.changed
}

type codexServerStatus struct {
	Name          string                     `json:"name"`
	RuntimeStatus string                     `json:"runtimeStatus"`
	Tools         map[string]json.RawMessage `json:"tools"`
	ToolsError    string                     `json:"toolsError"`
}

// rpcCoded is implemented by the app-server's JSON-RPC error.
type rpcCoded interface{ RPCCode() int }

const methodNotFound = -32601

// listVerdict classifies a failed mcpServerStatus/list. An app-server without the
// method (legacy) still reports readiness by notification; any other error, such as
// an exited process or a broken pipe, ends the wait at once.
func listVerdict(err error) (legacy bool, fatal error) {
	var coded rpcCoded
	if errors.As(err, &coded) && coded.RPCCode() == methodNotFound {
		return true, nil
	}
	return false, &Unavailable{reason: "startup_failed", detail: err.Error()}
}

// Await returns once the Persona MCP server of thread is ready, reloading a failed
// or empty server once with a budget of its own. In a Space it also requires the
// Space tools in the listed catalog. A cancelled parent ctx is returned as it is.
func (s *CodexStartup) Await(parent context.Context, thread string, call Caller) error {
	s.mu.Lock()
	armed, space, ready, wait, reloadWait, grace := s.armed, s.space, s.ready, s.wait, s.reloadWait, s.legacyGrace
	logf := s.logf
	s.mu.Unlock()
	if !armed || ready {
		return nil
	}
	wait = cmp.Or(wait, DefaultCodexStartupWait)
	reloadWait = cmp.Or(reloadWait, DefaultCodexReloadWait)
	grace = cmp.Or(grace, DefaultCodexLegacyGrace)
	deadline := time.Now().Add(wait)
	legacyUntil := time.Now().Add(min(grace, wait))
	tick := time.NewTimer(time.Second)
	defer tick.Stop()
	reloaded := false
	for {
		ctx, cancel := context.WithDeadline(parent, deadline)
		var res struct {
			Data []codexServerStatus `json:"data"`
		}
		// Codex answers this once the thread's server has finished starting.
		listErr := call(ctx, "mcpServerStatus/list", map[string]any{
			"threadId": thread, "serverName": "persona", "detail": "toolsAndAuthOnly"}, &res)
		expired := ctx.Err() != nil
		cancel()
		if err := parent.Err(); err != nil {
			return err
		}
		status, detail, changed := s.snapshot()
		s.mu.Lock()
		heard := s.heard
		s.mu.Unlock()
		if expired {
			return &Unavailable{reason: "startup_timeout", detail: firstText(detail, "status="+status)}
		}
		legacy := false
		if listErr != nil {
			var fatal error
			if legacy, fatal = listVerdict(listErr); fatal != nil {
				return fatal
			}
		}
		var server codexServerStatus
		if i := slices.IndexFunc(res.Data, func(v codexServerStatus) bool { return v.Name == "persona" }); listErr == nil && i >= 0 {
			server = res.Data[i]
		}
		var missing []string
		if len(server.Tools) > 0 && space {
			names := make([]string, 0, len(server.Tools))
			for name := range server.Tools {
				names = append(names, name)
			}
			missing = MissingSpaceTools(names)
		}
		notified := status == "failed" || status == "cancelled"
		empty := (server.RuntimeStatus == "connected" || server.RuntimeStatus == "ready") && len(server.Tools) == 0
		failed := server.RuntimeStatus == "failed" || server.RuntimeStatus == "cancelled" || server.ToolsError != "" ||
			len(server.Tools) == 0 && notified || empty
		switch {
		case failed && !reloaded:
			reloaded = true
			// Clear the old verdict and watch for the next one before asking, so the
			// answer to the reload cannot be lost.
			s.mu.Lock()
			s.status, s.detail = "", ""
			s.mu.Unlock()
			s.snapshot()
			rctx, rcancel := context.WithTimeout(parent, reloadWait)
			err := call(rctx, "config/mcpServer/reload", nil, nil)
			rcancel()
			if perr := parent.Err(); perr != nil {
				return perr
			}
			if err != nil {
				return &Unavailable{reason: "startup_failed", detail: firstText(server.ToolsError, detail, err.Error())}
			}
			deadline = time.Now().Add(reloadWait)
			legacyUntil = time.Now().Add(min(grace, reloadWait))
			continue
		case failed:
			return &Unavailable{reason: "startup_failed", detail: firstText(server.ToolsError, detail, "no tools")}
		case len(missing) > 0:
			return &Unavailable{reason: "missing_tools", missing: missing}
		// An app-server without the status list still reports readiness by notification.
		case len(server.Tools) > 0 || legacy && status == "ready":
			s.mu.Lock()
			s.ready = true
			s.mu.Unlock()
			return nil
		case legacy && !heard && !time.Now().Before(legacyUntil):
			// An app-server that has neither the list nor the notification cannot be checked.
			if logf != nil {
				logf("event=persona_mcp_unverified runtime=codex space=%t reason=legacy_app_server", space)
			}
			s.mu.Lock()
			s.ready = true
			s.mu.Unlock()
			return nil
		}
		// Poll slowly while the list is answered; a legacy app-server only notifies.
		if !tick.Stop() {
			select {
			case <-tick.C:
			default:
			}
		}
		pause := min(time.Second, time.Until(deadline))
		if legacy && !heard {
			pause = min(pause, time.Until(legacyUntil))
		}
		tick.Reset(max(pause, time.Millisecond))
		select {
		case <-changed:
		case <-tick.C:
		case <-parent.Done():
			return parent.Err()
		}
		if !time.Now().Before(deadline) {
			status, detail, _ = s.snapshot()
			return &Unavailable{reason: "startup_timeout", detail: firstText(detail, "status="+status)}
		}
	}
}

func firstText(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
