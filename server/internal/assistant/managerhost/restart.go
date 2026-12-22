package managerhost

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/managerconf"
	"github.com/nwverse/persona/server/internal/rpc"
)

// DeployService is the deploy mode of an installed background service (assistant.DeployService).
const DeployService = "service"

// RestartSupervised reports whether the installed service supervisor will bring the manager back after a restart.
// A hub child is stopped only by the hub itself; PID 1 in Docker has no supervisor to restart it. The installed launch
// agents are KeepAlive, and matching the label excludes Terminal and unrelated services.
func RestartSupervised(id, deploy string, pid int) bool {
	if deploy == "child" {
		return false
	}
	if identity.HasServiceSupervisor() || deploy == "docker" && pid == 1 {
		return true
	}
	label := os.Getenv("XPC_SERVICE_NAME")
	return deploy == DeployService && (label == managerconf.LaunchdLabel(id) || label == compat.LegacyManagerLabel(id))
}

// AnswerRestart handles manager.restart on the authenticated Hub bus. restart is the only process-control method;
// every other method goes to answer. stop is nil when this manager is not supervised, which answers not_supervised.
func AnswerRestart(ctx context.Context, method string, params json.RawMessage, answer func(context.Context, string, json.RawMessage) (any, error), stop func()) (any, error) {
	if method != assistantwire.MethodManagerRestart {
		return answer(ctx, method, params)
	}
	if stop == nil {
		return nil, &rpc.Error{Code: assistantwire.CodeNotSupervised, Message: i18n.T(i18n.En, "hub-manager_restart.not_supervised")}
	}
	time.AfterFunc(300*time.Millisecond, stop) // allow the restart receipt to leave the bus first
	return buswire.None{}, nil
}
