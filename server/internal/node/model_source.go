package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/modelhttp/sourceproxy"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
)

const modelSourceEnv = sourceproxy.ModelSourceEnv

func withAgyModelSource(ctx context.Context, src modelhttp.Source) context.Context {
	return sourceproxy.WithSource(ctx, src)
}
func modelRunSource(purpose string) modelhttp.Source { return sourceproxy.BackgroundSource(purpose) }
func sourceSession(source modelhttp.Source, id string) modelhttp.Source {
	return modelswitch.SourceSession(source, id)
}
func (n *Node) sourceProxyLazy() *sourceproxy.Lazy {
	if n == nil {
		return nil
	}
	return &n.gates().sp
}
func (n *Node) existingSourceProxy() *sourceproxy.Lazy {
	if gp := n.existingGates(); gp != nil {
		return &gp.sp
	}
	return nil
}
func (n *Node) withSessionAgySource(ctx context.Context, id string) context.Context {
	if sourceproxy.SourceFrom(ctx).Role == "" && id != "" && n.state != nil {
		if st, ok := n.state.get(id); ok && st.ModelSource.Role != "" {
			return sourceproxy.WithSource(ctx, sourceSession(st.ModelSource, id))
		}
	}
	return ctx
}
func assistantModelSource(e modelExecution) modelhttp.Source {
	return modelswitch.ResolveAssistantModelSource(e.Source, e.IsMain, e.Strict, e.Origin)
}

// sourceClaudeSettings writes only Persona's generated settings. The effective launcher's
// header value (settings before process environment) is merged instead of overwritten.
func (n *Node) sourceClaudeSettings(ctx context.Context, launcher, cwd, settings, profile string, source modelhttp.Source) (string, error) {
	var policyErr error
	settings, policyErr = n.claudePowerShellStartSettings(ctx, launcher, cwd, settings)
	if policyErr != nil {
		return "", policyErr
	}
	return n.sourceClaudeSettingsFor(ctx, launcher, cwd, settings, profile, source, false)
}

func (n *Node) sourceClaudeSettingsFor(ctx context.Context, launcher, cwd, settings, profile string, source modelhttp.Source, guest bool) (string, error) {
	if os.Getenv(modelhttp.SourceHostsEnv) == "" {
		return settings, nil
	}
	var probe Probe
	if managed, ok := n.managedLauncher(launcher); ok {
		probe = Probe{Env: providerEnv(managed, "", "", false), Args: managed.Args}
	} else {
		if nativeHerdrCoreHost(n.startKind(ctx)) {
			return settings, nil // no verified profile endpoint; never probe a POSIX rc file for this launch
		}
		var err error
		probe, err = n.keptProbe(ctx, launcher)
		if err != nil {
			return settings, nil // no verified endpoint: do not guess from the launcher's name
		}
	}
	if dir := probe.Env["CLAUDE_CONFIG_DIR"]; profile == "" && dir != "" {
		profile = dir
	}
	if profile == "" {
		profile = n.primaryClaudeDir()
	}
	var own map[string]any
	if arg := settingsArg(probe.Args); arg != "" {
		var err error
		own, err = readLauncherSettings(arg, cwd, n.home)
		if err != nil {
			return settings, nil // a dynamic/missing settings file makes the endpoint unknown
		}
	}
	mine := map[string]any{}
	if settings != "" {
		var err error
		mine, err = readLauncherSettings(settings, cwd, n.home)
		if err != nil {
			return "", errors.New("cannot read generated model-source settings")
		}
	}
	merged := mine
	if guest {
		// Never re-inject unfiltered owner launcher settings (hooks, permissions, plugins, outputStyle, statusLine)
		// into a guest settings file; keep only Persona's sanitized guest settings and update the source env keys.
	} else {
		merged = mergeClaudeSettings(own, mine)
	}
	bundle, _ := json.Marshal(map[string]any{"merged": merged, "own": own, "mine": mine})
	layers, shell := claudeEnvLayers(probe, settingsArg(probe.Args), profile, cwd, n.home)
	// Persona's final settings precede the launcher's; administrator policy still precedes ours.
	raw, applied, err := modelswitch.BuildClaudeSourceSettings(bundle, guest, layers, shell, len(claudeManagedEnvLayers()), source)
	if err != nil || !applied {
		return settings, err
	}
	return writeSettings(n.dir, "model-source-"+filepath.Base(cwd)+"-"+newUUID()+".json", raw)
}
