package panebind

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/modelhttp/sourceproxy"
	"github.com/nwverse/persona/server/internal/proto"
)

// ApplyChannelSource rewrites ch's GOOGLE_GEMINI_BASE_URL through l when allowlisted,
// returning a shallow copy with the rewritten env and worker scope.
func ApplyChannelSource(l *sourceproxy.Lazy, ch *ChannelSpec, source modelhttp.Source) *ChannelSpec {
	if ch == nil {
		return nil
	}
	env, scope, ok := sourceproxy.ApplyLazyMap(l, ch.Env, source)
	if !ok {
		return ch
	}
	out := *ch
	out.Env, out.Scope = env, scope
	return &out
}

// NewChannelSpecFromEnvList builds a ChannelSpec from a KEY=VALUE environment slice.
func NewChannelSpecFromEnvList(id, rev string, rawEnv []string) *ChannelSpec {
	envMap := make(map[string]string, len(rawEnv)+1)
	for _, kv := range rawEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			envMap[k] = v
		}
	}
	return NewChannelSpec(id, rev, envMap)
}

// ResolveAgyPaneStartModel resolves a requested Antigravity model and effort against catalog rows.
func ResolveAgyPaneStartModel(model, effort, managedModel string, cachedRows []proto.AgentModel, fetchCatalog func() ([]proto.AgentModel, error)) (string, error) {
	model, effort = strings.TrimSpace(model), strings.TrimSpace(effort)
	if model == "" && effort != "" {
		model = strings.TrimSpace(managedModel)
	}
	if model == "" {
		return model, nil
	}
	_, suffix, hasSuffix := proto.SplitModelEffortSuffix(proto.TrimModelWindow(model))
	verify := hasSuffix && effort != "" && !strings.EqualFold(effort, "auto") && !strings.EqualFold(suffix, effort)
	rows := cachedRows
	if (verify || len(rows) == 0 && !hasSuffix) && fetchCatalog != nil {
		fetched, err := fetchCatalog()
		if err != nil && verify {
			return "", fmt.Errorf("verify Antigravity model %q at effort %q: %w", model, effort, err)
		}
		rows = fetched
	}
	match := proto.ResolveCatalogModelEffort(rows, model, effort, proto.CatalogResolveOptions{AllowDefaultEffort: true})
	if match.Matched {
		return match.ConcreteModel, nil
	}
	if verify || match.EffortUnsupported {
		return "", fmt.Errorf("Antigravity model %q does not offer effort %q", model, effort)
	}
	return model, nil
}

// AgyCatalogIsOrchestrator reports whether val names an Orchestrator model in catalog.
func AgyCatalogIsOrchestrator(val string, catalog []proto.AgentModel) bool {
	s := strings.TrimSpace(val)
	if s == "" {
		return false
	}
	if proto.IsOrchestratorModelID(s) {
		return true
	}
	for _, m := range catalog {
		if strings.EqualFold(m.ID, s) || strings.EqualFold(m.Name, s) {
			return proto.IsOrchestratorModelID(m.ID)
		}
	}
	return false
}

// AgyResolveRoleName maps an orchestrator role model identifier to its display name in catalog.
func AgyResolveRoleName(val string, catalog []proto.AgentModel) string {
	s := strings.TrimSpace(val)
	if s == "" {
		return ""
	}
	for _, m := range catalog {
		if strings.EqualFold(m.ID, s) || strings.EqualFold(m.Name, s) {
			return cmp.Or(m.Name, m.ID)
		}
	}
	return s
}

// AgyResolveRoleID maps an orchestrator role model display name to its model ID in catalog.
func AgyResolveRoleID(val string, catalog []proto.AgentModel) string {
	s := strings.TrimSpace(val)
	if s == "" {
		return ""
	}
	for _, m := range catalog {
		if strings.EqualFold(m.ID, s) || strings.EqualFold(m.Name, s) {
			return cmp.Or(m.ID, m.Name)
		}
	}
	return s
}

// AgyOrchestratorSettingsMap builds the orchestrator settings map for an Antigravity launch.
func AgyOrchestratorSettingsMap(orch *proto.OrchestratorConfig, catalog []proto.AgentModel) map[string]string {
	n := orch.Normalized()
	if n == nil {
		return nil
	}
	out := map[string]string{}
	if n.Planner != "" {
		out["planner"] = AgyResolveRoleName(n.Planner, catalog)
	}
	if n.Executor != "" {
		out["executor"] = AgyResolveRoleName(n.Executor, catalog)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type agyLaunchSettings struct {
	ModelProvider string            `json:"modelProvider,omitempty"`
	Orchestrator  map[string]string `json:"orchestrator,omitempty"`
}

// AgyLaunchSettingsJSON encodes an inline `--settings` JSON payload combining modelProvider and orchestrator roles.
func AgyLaunchSettingsJSON(provider string, orch *proto.OrchestratorConfig, catalog []proto.AgentModel) string {
	om := AgyOrchestratorSettingsMap(orch, catalog)
	if provider == "" && len(om) == 0 {
		return ""
	}
	b, _ := json.Marshal(agyLaunchSettings{ModelProvider: provider, Orchestrator: om})
	return string(b)
}

type agyOrchestratorFile struct {
	Orchestrator struct {
		Planner  string `json:"planner"`
		Executor string `json:"executor"`
	} `json:"orchestrator"`
}

// ParseAgyOrchestratorJSON resolves orchestrator planner/executor ids from an Antigravity settings.json payload.
func ParseAgyOrchestratorJSON(data []byte, models []proto.AgentModel) *proto.OrchestratorConfig {
	var parsed agyOrchestratorFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil
	}
	resolve := func(raw string) string {
		s := strings.TrimSpace(raw)
		if s == "" || AgyCatalogIsOrchestrator(s, models) {
			return ""
		}
		id := AgyResolveRoleID(s, models)
		if AgyCatalogIsOrchestrator(id, models) {
			return ""
		}
		return id
	}
	return (&proto.OrchestratorConfig{
		Planner:  resolve(parsed.Orchestrator.Planner),
		Executor: resolve(parsed.Orchestrator.Executor),
	}).Normalized()
}
