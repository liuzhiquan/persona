package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec/codex"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// codexCapability is the closed capability level set; the canonical value type
// and mode classification live in the node-free codex leaf.
type codexCapability = codex.Capability

var (
	codexCapReadOnly  = codex.CapabilityReadOnly
	codexCapWorkspace = codex.CapabilityWorkspace
	codexCapFull      = codex.CapabilityFull
)

const (
	codexReadOnlyNetworkProfile = codex.ReadOnlyNetworkProfile
	codexReadOnlySandboxConfig  = codex.ReadOnlySandboxConfig
	codexReadOnlyDefaultPermCfg = codex.ReadOnlyDefaultPermCfg
	codexReadOnlyExtendsCfg     = codex.ReadOnlyExtendsCfg
	codexReadOnlyNetworkCfg     = codex.ReadOnlyNetworkCfg
)

type codexCapabilitySpec struct {
	approval      string
	threadSandbox string
	turnType      string
	networkAccess bool
	writableRoots bool
}

var codexCapabilityTable = map[codexCapability]codexCapabilitySpec{
	codexCapReadOnly: {
		approval:      "never",
		threadSandbox: "read-only",
		turnType:      "readOnly",
		networkAccess: true,
	},
	codexCapWorkspace: {
		approval:      "on-request",
		threadSandbox: "workspace-write",
		turnType:      "workspaceWrite",
		networkAccess: false,
		writableRoots: true,
	},
	codexCapFull: {
		approval:      "never",
		threadSandbox: "danger-full-access",
		turnType:      "dangerFullAccess",
	},
}

// codexLegacyWorkspaceSpec preserves the existing untrusted/network-open
// workspace-write semantics for legacy "default" and "acceptEdits" modes while
// unified capability levels route through codexCapabilityTable.
var codexLegacyWorkspaceSpec = codexCapabilitySpec{
	approval:      "untrusted",
	threadSandbox: "workspace-write",
	turnType:      "workspaceWrite",
	networkAccess: true,
	writableRoots: true,
}

func codexCapabilitySpecFor(level codexCapability) codexCapabilitySpec {
	if spec, ok := codexCapabilityTable[level]; ok {
		return spec
	}
	return codexCapabilityTable[codexCapReadOnly]
}

// codexCapabilityOfMode classifies a unified capability level or legacy
// permission_mode string into its Codex capability level.
func codexCapabilityOfMode(mode string) (codexCapability, bool) {
	return codex.CapabilityOfMode(mode)
}

// codexModeIsReadOnly reports whether mode maps to the Codex readonly capability.
func codexModeIsReadOnly(mode string) bool {
	return codex.ModeIsReadOnly(mode)
}

// codexPolicySpec resolves a unified capability level or legacy permission mode
// to its Codex thread/turn sandbox and approval specification.
func codexPolicySpec(mode string) codexCapabilitySpec {
	switch mode {
	case codexCapReadOnly.Name(), "read-only", proto.ModePlan:
		return codexCapabilitySpecFor(codexCapReadOnly)
	case codexCapWorkspace.Name(), "auto":
		return codexCapabilitySpecFor(codexCapWorkspace)
	case codexCapFull.Name(), proto.ModeBypass:
		return codexCapabilitySpecFor(codexCapFull)
	default:
		return codexLegacyWorkspaceSpec
	}
}

// sandboxPolicy builds the Codex app-server turn/start sandboxPolicy payload.
// Read-only turns never carry writableRoots, even if memDir is provided.
func (s codexCapabilitySpec) sandboxPolicy(memDir string) map[string]any {
	switch s.turnType {
	case "readOnly":
		return map[string]any{"type": "readOnly", "networkAccess": s.networkAccess}
	case "dangerFullAccess":
		return map[string]any{"type": "dangerFullAccess"}
	default:
		roots := []string{}
		if s.writableRoots && memDir != "" {
			roots = append(roots, memDir)
		}
		return map[string]any{
			"type":                "workspaceWrite",
			"writableRoots":       roots,
			"networkAccess":       s.networkAccess,
			"excludeTmpdirEnvVar": false,
			"excludeSlashTmp":     false,
		}
	}
}

// cliReadOnlyArgs returns the Codex CLI flags enforcing the mapped sandbox and
// approval policy on terminal launches. For networked read-only turns, passing
// `-c sandbox_mode="read-only"` with the `:read-only` permissions profile and
// `network.enabled=true` (instead of `--sandbox read-only`, which overrides
// `default_permissions` and disables network access) enforces kernel-denied
// disk writes with loopback reporting and HTTPS reads from turn 1.
func (s codexCapabilitySpec) cliReadOnlyArgs() []string {
	if s.turnType == "readOnly" && s.networkAccess {
		return []string{
			"-c", codexReadOnlySandboxConfig,
			"-c", codexReadOnlyDefaultPermCfg,
			"-c", codexReadOnlyExtendsCfg,
			"-c", codexReadOnlyNetworkCfg,
			"--ask-for-approval", s.approval,
		}
	}
	return []string{"--sandbox", s.threadSandbox, "--ask-for-approval", s.approval}
}

const codexReadOnlyNetworkConfigAllBits = codex.ReadOnlyNetworkConfigAllBits

// codexReadOnlyNetworkConfigBit identifies one of the exact `-c` overrides
// emitted by cliReadOnlyArgs for networked read-only starts.
func codexReadOnlyNetworkConfigBit(raw string) uint8 {
	return codex.ReadOnlyNetworkConfigBit(raw)
}

// codexHasReadOnlyNetworkArgs recognizes the complete CLI profile while allowing
// independent model/effort overrides. Permission selectors or conflicting
// permission overrides cannot be mistaken for that profile.
func codexHasReadOnlyNetworkArgs(argv []string) bool {
	return codex.HasReadOnlyNetworkArgs(argv, codexValueFlags)
}

// codexStartHasReadOnlyNetworkConfig reports whether thread/start params carry
// Persona's networked read-only permissions profile in params["config"].
func codexStartHasReadOnlyNetworkConfig(params map[string]any) bool {
	cfg, _ := params["config"].(map[string]any)
	if cfg == nil {
		return false
	}
	mode, _ := cfg["sandbox_mode"].(string)
	defPerm, _ := cfg["default_permissions"].(string)
	return mode == "read-only" && defPerm == codexReadOnlyNetworkProfile
}

// A live thread's policy is not the user's config. Only native, restorable
// workspace policies can be raised; never infer permission from a rollout.
type codexPolicyReply struct {
	ApprovalPolicy json.RawMessage `json:"approvalPolicy"`
	Reviewer       string          `json:"approvalsReviewer"`
	Sandbox        json.RawMessage `json:"sandbox"`
	Profile        json.RawMessage `json:"activePermissionProfile"`
	Permissions    json.RawMessage `json:"permissions"`
}

type codexNativePolicy struct {
	approval string
	sandbox  map[string]any
}

func (p codexNativePolicy) matches(target codexNativePolicy) bool {
	got, _ := json.Marshal(p.sandbox)
	want, _ := json.Marshal(target.sandbox)
	return p.approval == target.approval && bytes.Equal(got, want)
}

func (p codexNativePolicy) mode() string {
	switch p.sandbox["type"] {
	case "workspaceWrite":
		if p.approval == "on-request" || p.approval == "untrusted" {
			return proto.ModeDefault
		}
	case "dangerFullAccess":
		if p.approval == "never" {
			return proto.ModeBypass
		}
	}
	return ""
}

func (r codexPolicyReply) native(raw json.RawMessage) codexNativePolicy {
	var p codexNativePolicy
	if r.Permissions != nil || r.Reviewer != "user" || json.Unmarshal(r.ApprovalPolicy, &p.approval) != nil || json.Unmarshal(raw, &p.sandbox) != nil {
		return codexNativePolicy{}
	}
	// A partial sandbox cannot be restored without guessing its defaults.
	switch p.mode() {
	case proto.ModeDefault:
		roots, ok := p.sandbox["writableRoots"].([]any)
		if !ok || len(p.sandbox) != 5 {
			return codexNativePolicy{}
		}
		for _, root := range roots {
			if path, ok := root.(string); !ok || path == "" {
				return codexNativePolicy{}
			}
		}
		for _, key := range []string{"networkAccess", "excludeTmpdirEnvVar", "excludeSlashTmp"} {
			if _, ok := p.sandbox[key].(bool); !ok {
				return codexNativePolicy{}
			}
		}
	case proto.ModeBypass:
		if len(p.sandbox) != 1 {
			return codexNativePolicy{}
		}
	default:
		return codexNativePolicy{}
	}
	if len(r.Profile) > 0 && string(r.Profile) != "null" {
		var profile struct {
			ID      string
			Extends *string
		}
		if json.Unmarshal(r.Profile, &profile) != nil || profile.Extends != nil || !(profile.ID == ":workspace" && p.mode() == proto.ModeDefault || profile.ID == ":danger-full-access" && p.mode() == proto.ModeBypass) {
			return codexNativePolicy{}
		}
	}
	return p
}

type codexThreadPermissions struct {
	current, workspace codexNativePolicy
	picked             string // Assistant mode confirmed on this connection, not an inherited launch default.
	revision           uint64
	changed            chan struct{}
	uncertain          bool
	supported          bool
}

func (p *codexThreadPermissions) settings(reply codexPolicyReply, sandbox json.RawMessage) {
	if reply.Sandbox != nil { // A settings event must have exactly one sandbox representation.
		sandbox = nil
	}
	p.observe(reply, sandbox)
}

func (p *codexThreadPermissions) observe(reply codexPolicyReply, sandbox json.RawMessage) {
	p.current = reply.native(sandbox)
	if p.current.mode() == proto.ModeDefault && !p.uncertain && p.changed == nil {
		p.workspace = p.current
	}
	p.revision++
	if p.changed != nil {
		close(p.changed)
		p.changed = nil
	}
}

func (p codexThreadPermissions) target(mode string) codexNativePolicy {
	if mode == proto.ModeDefault && p.workspace.mode() == proto.ModeDefault {
		return p.workspace
	}
	// A thread first seen in full access has no previous workspace policy.
	// Use the restricted workspace (network off), never the launcher's flags.
	spec := codexCapabilitySpecFor(codexCapWorkspace)
	if mode == proto.ModeBypass {
		spec = codexCapabilitySpecFor(codexCapFull)
	}
	sandbox := spec.sandboxPolicy("")
	if mode == proto.ModeDefault {
		sandbox["excludeTmpdirEnvVar"], sandbox["excludeSlashTmp"] = true, true
	}
	return codexNativePolicy{approval: spec.approval, sandbox: sandbox}
}

// A missing response, unsupported server, or managed requirements cannot
// establish that changing both directions is permitted.
func (c *codexConn) unmanagedPermissions(ctx context.Context) bool {
	call, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var reply struct {
		Requirements json.RawMessage `json:"requirements"`
	}
	return c.call(call, "configRequirements/read", map[string]any{}, &reply) == nil && string(reply.Requirements) == "null"
}

// With just threadId this method changes no field. A successful empty
// response proves method availability only, never a policy change.
func (c *codexConn) supportsThreadSettings(ctx context.Context, thread string) bool {
	call, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var reply map[string]json.RawMessage
	return thread != "" && c.call(call, "thread/settings/update", map[string]any{"threadId": thread}, &reply) == nil && reply != nil && len(reply) == 0
}

func (c *codexRemote) checkPermissionSupport(ctx context.Context, t remoteThread) {
	if t.permissions.current.mode() == "" || t.parent != "" || !c.wire.unmanagedPermissions(ctx) || !c.wire.supportsThreadSettings(ctx, t.id) {
		return
	}
	c.mu.Lock()
	if cur, ok := c.threads[t.id]; ok && c.ready && cur.joined && !c.settingsUnsupported && cur.permissions.revision == t.permissions.revision {
		cur.permissions.supported = true
		c.threads[t.id] = cur
		c.unmanaged = true
	}
	c.mu.Unlock()
}

func (c *codexRemote) refreshPermissionSupport(ctx context.Context) bool {
	ok := c.wire.unmanagedPermissions(ctx)
	c.mu.Lock()
	ok = ok && !c.settingsUnsupported
	changed := c.unmanaged != ok
	c.unmanaged = ok
	c.mu.Unlock()
	if changed {
		c.n.notifyCodex()
	}
	return ok
}

func (n *Node) codexPermissionEligible(id string, t remoteThread) bool {
	if !t.permissions.supported || !t.joined || t.provisional || t.parent != "" || t.archived || t.plan != nil || strings.Contains(id, subagentSep) || t.permissions.current.mode() == "" {
		return false
	}
	if n.state != nil {
		st, _ := n.state.get(id)
		if st.DispatchReadonly || st.Guest != nil || st.IsSubagent || st.IsMain || st.Origin == originInbox || codexModeIsReadOnly(st.AppMode) {
			return false
		}
	}
	return true
}

func (n *Node) codexPermissionRow(s *proto.Session, t remoteThread, unmanaged bool) {
	if s.Capabilities == nil || !s.Capabilities.Send || s.IsSubagent || !n.codexPermissionEligible(s.SessionID, t) {
		return
	}
	s.PermissionMode = t.permissions.current.mode()
	if t.permissions.uncertain {
		s.PermissionMode = ""
		if unmanaged {
			s.Capabilities.PermissionModes = proto.PermissionModeSetOf(proto.ModeDefault)
		}
		return
	}
	if unmanaged {
		s.Capabilities.PermissionModes = proto.PermissionModeSetOf(proto.ModeDefault, proto.ModeBypass)
	}
}

func codexPermissionUnavailable(ctx context.Context) error {
	return refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.session_modes_unavailable"), map[string]any{"delivered": "none"})
}

func codexSettingsUnknown(ctx context.Context) error {
	return refusal(proto.CodeModesCodexUnconfirmed, i18n.T(i18n.From(ctx), "rpc-errors.modes_partial_failed"), map[string]any{"delivered": deliveredUnknown})
}

// thread/settings/update is for subsequent turns, never turn/settings/update
// or an answer to a pending request. Its empty result precedes application;
// only a fresh matching thread/settings/updated confirms the policy.
func (n *Node) changeCodexPermission(ctx context.Context, id string, c *codexRemote, t remoteThread, mode string, params map[string]any, clearEffort bool) error {
	if mode != proto.ModeDefault && mode != proto.ModeBypass || !n.codexPermissionEligible(id, t) || (t.permissions.uncertain && mode != proto.ModeDefault) || n.isAssistantSession(id) {
		return codexPermissionUnavailable(ctx)
	}
	if guest, _, _, _, _ := n.guestSessionInfo(id, ""); guest || !c.refreshPermissionSupport(ctx) {
		return codexPermissionUnavailable(ctx)
	}
	owner, live, ok := n.codexEffortThreadCtx(ctx, id)
	if !ok || owner != c || live.id != t.id || !n.codexPermissionEligible(id, live) || live.permissions.revision != t.permissions.revision {
		return codexPermissionUnavailable(ctx)
	}
	model, _ := params["model"].(string)
	effort, _ := params["effort"].(string)
	if !t.permissions.uncertain && t.permissions.current.mode() == mode && (model == "" || model == t.model) && (effort == "" || effort == t.effort) && (!clearEffort || t.effort == "") {
		return nil
	}
	target := t.permissions.target(mode)
	params["approvalPolicy"], params["sandboxPolicy"] = target.approval, target.sandbox
	changed := make(chan struct{})
	c.mu.Lock()
	cur, exists := c.threads[t.id]
	if !exists || cur.permissions.revision != t.permissions.revision || !c.ready || !cur.joined || cur.plan != nil {
		c.mu.Unlock()
		return codexPermissionUnavailable(ctx)
	}
	cur.revision++
	cur.permissions.changed = changed
	c.threads[t.id] = cur
	c.mu.Unlock()
	err := c.wire.updateAndWait(ctx, params, changed, c.done)
	c.mu.Lock()
	cur, exists = c.threads[t.id]
	var rejected *codexError
	refused := errors.As(err, &rejected)
	if refused && rejected.Code == -32601 {
		c.settingsUnsupported = true
		c.unmanaged = false
	}
	confirmed := err == nil && exists && c.ready && cur.joined && cur.permissions.revision > t.permissions.revision && cur.permissions.current.matches(target)
	if exists {
		cur.permissions.changed = nil
		if !refused || !cur.permissions.current.matches(t.permissions.current) {
			cur.permissions.uncertain = !confirmed
		}
		cur.revision++
		c.threads[t.id] = cur
	}
	c.mu.Unlock()
	defer n.notifyCodex()
	if refused && !cur.permissions.uncertain {
		return refusal("codex_refused", rejected.Error(), nil)
	}
	if !confirmed {
		return codexSettingsUnknown(ctx)
	}
	if mode == proto.ModeDefault && n.state != nil {
		n.state.update(id, func(st *sessionState) bool {
			if st.AppMode != proto.ModeBypass {
				return false
			}
			st.AppMode = proto.ModeDefault
			return true
		})
	}
	if model != "" && model != cur.model || effort != "" && effort != cur.effort || clearEffort && cur.effort != "" {
		return codexSettingsUnknown(ctx)
	}
	return nil
}

func (c *codexConn) updateAndWait(ctx context.Context, params map[string]any, changed <-chan struct{}, done <-chan struct{}) error {
	if err := c.call(ctx, "thread/settings/update", params, nil); err != nil {
		return err
	}
	select {
	case <-changed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return codexSettingsUnknown(ctx)
	}
}
