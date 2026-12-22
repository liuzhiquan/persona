package node

import (
	"encoding/json"
	"errors"

	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/secgate/inboxpolicy"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	originInbox = "inbox"
	// inboxLarkRefusal is deliberately actionable: the model has a supported way to finish its turn without sending.
	inboxLarkRefusal = "Inbox conversations cannot make outbound Lark calls directly; use inbox_suggest so the owner can confirm the action."
	// inboxMemoryWriteRefusal tells an Inbox AI twin to record durable conclusions in the knowledge base instead of
	// shared auto-memory, without blocking on an approval card (#21454).
	inboxMemoryWriteRefusal = "Inbox conversations do not write to shared auto-memory; record conclusions in the knowledge base with kb_update instead."
)

// inboxPermissionMode accepts only the manager's dedicated AI-twin field. The pure rule lives
// in inboxpolicy; this wrapper preserves the node call sites.
func inboxPermissionMode(configured, current string, keepCurrent bool) string {
	return inboxpolicy.PermissionMode(configured, current, keepCurrent)
}

// assistantOrigin is the manager-recorded origin for a model call. Session state covers Claude from before process
// start and every resumed conversation; the process record covers Codex while its proc-* key is becoming a thread id.
func (n *Node) assistantOrigin(id string) string {
	origin, _ := n.assistantOriginCwd(id)
	return origin
}

// assistantOriginCwd also returns the trusted directory the assistant process started in. A hook's current cwd may
// have changed since then and must not inherit directory-local assumptions made for the original assistant directory.
func (n *Node) assistantOriginCwd(id string) (string, string) {
	if n.state != nil {
		if st, ok := n.state.get(id); ok && st.Origin != "" {
			return st.Origin, st.Cwd
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	read := func(p *assistantProc) (string, string) {
		if p == nil {
			return "", ""
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.origin, p.cwd
	}
	if p := n.processes.Session(id); p != nil {
		return read(p)
	}
	if p := n.processes.Provisional(id); p != nil {
		return read(p)
	}
	if p := n.spare; p != nil && p.id == id {
		return read(p)
	}
	for _, p := range n.processes.Keys() {
		if p != nil && (p.id == id || p.cx != nil && p.cx.key == id) {
			return read(p)
		}
	}
	return "", ""
}

// inboxReadRules lets an Inbox investigation read the owner's installed Skills and knowledge base. Claude Code checks
// both a requested symlink path and its resolved target, so a linked Skills root or direct child Skill needs both rules.
// Nested links keep the usual permission flow. A comma cannot be carried by the comma-joined --allowedTools value.
func (n *Node) inboxReadRules() []string {
	return inboxpolicy.BuildReadRules(n.home, n.dir)
}

// inboxSecretEntry is one secret file/glob or secret directory denied for origin:inbox. The
// node keeps this shape (with unexported fields) for its white-box tests; it maps to
// inboxpolicy.SecretEntry at the rule-engine boundary.
type inboxSecretEntry struct {
	path      string
	directory bool
}

// agySecretNames / agyInboxPolicyDirName are the canonical rule data owned by inboxpolicy.
var agySecretNames = inboxpolicy.AgySecretNames

const agyInboxPolicyDirName = inboxpolicy.AgyInboxPolicyDirName

// inboxRuntimePolicy is the node-computed isolation policy delivered to the verified built-in
// Antigravity companion. It is an alias so JSON field names stay identical.
type inboxRuntimePolicy = inboxpolicy.RuntimePolicy

// inboxOwnSteps is the asking conversation's own spilled-steps exception.
type inboxOwnSteps = inboxpolicy.OwnSteps

// inboxOwnStepsFor grants the exception to a read or in-file search asked by the Antigravity
// conversation itself. Runtime/session parsing stays Node-specific; the path decision is in
// inboxpolicy.
func inboxOwnStepsFor(runtimeID, sessionID, toolName string) inboxOwnSteps {
	return inboxpolicy.BuildOwnSteps(runtimeID == agyRuntimeID, toolName, func() (string, bool) { return agyConversationID(sessionID) })
}

// inboxAgyRoots are the Antigravity CLI data directories whose credentials and Persona policy folders are closed to
// an Inbox conversation: the configured one and the default under the home directory.
func (n *Node) inboxAgyRoots() []string {
	return inboxpolicy.BuildAgyRoots(n.agyDataRoot(), n.home, proto.ExpandHome)
}

// inboxSecretDenyEntries assembles the node-local secret path entries from the hub data dir,
// the home secret lists and the known agent/Antigravity directories. This is the Node field
// extraction the policy core cannot own.
func (n *Node) inboxSecretDenyEntries(includeAgy bool) []inboxSecretEntry {
	claude, codex := n.knownAgentDirs()
	var agyRoots []string
	if includeAgy {
		agyRoots = n.inboxAgyRoots()
	}
	core := inboxpolicy.BuildSecretDenyEntries(inboxpolicy.SecretDenySpec{
		Dir: n.dir, Home: n.home, DataSecrets: identity.DataSecrets, DataCredentialGlobs: identity.DataCredentialGlobs(),
		DataSecretDirs: identity.DataSecretDirs, SecretDirs: secretDirs, SecretFiles: secretFiles,
		AgyManagedProfileDir: identity.AgyManagedProfileDir, ClaudeDirs: claude, ClaudeSecretNames: claudeSecretNames,
		CodexDirs: codex, CodexSecretNames: codexSecretNames, IncludeAgy: includeAgy, AgyRoots: agyRoots,
	})
	entries := make([]inboxSecretEntry, 0, len(core))
	for _, e := range core {
		entries = append(entries, inboxSecretEntry{path: e.Path(), directory: e.Directory()})
	}
	return entries
}

func inboxCoreEntries(entries []inboxSecretEntry) []inboxpolicy.SecretEntry {
	out := make([]inboxpolicy.SecretEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, inboxpolicy.NewSecretEntry(e.path, e.directory))
	}
	return out
}

// inboxSecretDenyRules keeps the bare Inbox Read allow away from credentials. The pure rule
// rendering lives in inboxpolicy.
func (n *Node) inboxSecretDenyRules() []string {
	return inboxpolicy.ReadRulesFromEntries(inboxCoreEntries(n.inboxSecretDenyEntries(false)))
}

// inboxAgySecretDenyPaths extends inboxSecretDenyRules with Antigravity credential/settings
// paths and returns slash-normalized patterns for both companion and node enforcement.
func (n *Node) inboxAgySecretDenyPaths() []string {
	return inboxpolicy.PatternsFromEntries(inboxCoreEntries(n.inboxSecretDenyEntries(true)))
}

func (n *Node) inboxRuntimePolicy(cwds ...string) inboxRuntimePolicy {
	return inboxpolicy.BuildRuntimePolicy(n.inboxAgySecretDenyPaths(), n.inboxSharedMemoryDenyPaths(cwds...))
}

// assistantSharedMemoryDirs returns the assistant's shared auto-memory directories (default profile and any other
// configured profile copies) for the assistant workspace(s) in cwds, n.dir/assistant, and n.home/.persona/assistant.
func (n *Node) assistantSharedMemoryDirs(cwds ...string) []string {
	assistantHome := ""
	if n.home != "" {
		assistantHome = identity.AssistantDir(n.home)
	}
	return inboxpolicy.BuildSharedMemoryDirs(n.dir, assistantHome, cwds, oneMemory, memoryKey, n.memoryDir, n.projectDirs())
}

func (n *Node) inboxSharedMemoryDenyPaths(cwds ...string) []string {
	return inboxpolicy.BuildSharedMemoryDenyPaths(n.assistantSharedMemoryDirs(cwds...))
}

// inboxPolicyEngine builds the pure decision engine bound to this Node's filesystem boundary.
// Node sentinel errors are mapped to the package's fail-closed sentinels so the core can use
// errors.Is without importing internal/node.
func (n *Node) inboxPolicyEngine() *inboxpolicy.Engine {
	return inboxpolicy.NewEngine(
		inboxpolicy.WithHome(n.home),
		inboxpolicy.WithResolver(func(p string) (string, error) {
			real, err := n.realPath(p)
			if err != nil {
				if errors.Is(err, errOffLimits) {
					return real, inboxpolicy.ErrOffLimits
				}
				if errors.Is(err, errTooManyLinks) {
					return real, inboxpolicy.ErrTooManyLinks
				}
				return real, err
			}
			return real, nil
		}),
		inboxpolicy.WithOffLimits(func(p string) error {
			if err := n.offLimits(p); err != nil && errors.Is(err, errOffLimits) {
				return inboxpolicy.ErrOffLimits
			}
			return nil
		}),
		inboxpolicy.WithSecretPatterns(n.inboxAgySecretDenyPaths),
		inboxpolicy.WithAgyRoots(n.inboxAgyRoots),
		inboxpolicy.WithMemoryPatterns(n.inboxSharedMemoryDenyPaths),
	)
}

func (n *Node) isInboxSharedMemoryPath(rawPath, baseCwd string, sessionCwds ...string) bool {
	return n.inboxPolicyEngine().SharedMemoryPath(rawPath, baseCwd, sessionCwds...)
}

func (n *Node) isInboxSharedMemoryWrite(toolName string, toolInput json.RawMessage, baseCwd string, sessionCwds ...string) bool {
	if !inboxpolicy.IsMemoryWriteTool(toolName) {
		return false
	}
	p := workspaceToolPath(toolName, toolInput)
	return p != "" && n.isInboxSharedMemoryPath(p, baseCwd, sessionCwds...)
}

func (n *Node) codexPathsTouchSharedMemory(paths []string, grantRoot, cwd, sessionCwd string) bool {
	for _, p := range paths {
		if n.isInboxSharedMemoryPath(p, cwd, sessionCwd) {
			return true
		}
	}
	return grantRoot != "" && n.isInboxSharedMemoryPath(grantRoot, cwd, sessionCwd)
}

func (n *Node) inboxRuntimePermissionMemoryDenied(toolName string, toolInput json.RawMessage, baseCwd, sessionCwd string) bool {
	return n.inboxPolicyEngine().RuntimePermissionMemoryDenied(toolName, toolInput, baseCwd, sessionCwd)
}

// inboxSecretPathDenied reports whether rawPath (or its resolved symlink target) refers to a credential or secret path
// that origin:inbox conversations must never read or modify.
func (n *Node) inboxSecretPathDenied(rawPath string) bool {
	return n.inboxSecretPathDeniedIn(rawPath, "")
}

// inboxSecretPathDeniedIn is inboxSecretPathDenied resolving relative paths against baseCwd when provided.
func (n *Node) inboxSecretPathDeniedIn(rawPath, baseCwd string) bool {
	return n.inboxSecretPathDeniedWithMode(rawPath, baseCwd, false)
}

func (n *Node) inboxSecretPathDeniedWithMode(rawPath, baseCwd string, recursive bool) bool {
	return n.inboxSecretPathDeniedFor(inboxOwnSteps{}, rawPath, baseCwd, recursive)
}

// inboxSecretPathDeniedFor is inboxSecretPathDeniedWithMode for a caller that knows which conversation asks: own lets
// that conversation read its own spilled tool outputs and nothing else in the policy folder.
func (n *Node) inboxSecretPathDeniedFor(own inboxOwnSteps, rawPath, baseCwd string, recursive bool) bool {
	return n.inboxPolicyEngine().SecretPathDeniedFor(own, rawPath, baseCwd, recursive)
}

func (n *Node) resolveInboxBaseDir(raw, fallbackBase string) ([]string, bool) {
	return n.inboxPolicyEngine().ResolveBaseDir(raw, fallbackBase)
}

func (n *Node) inboxRuntimePermissionSecretDenied(toolName string, toolInput json.RawMessage, baseCwd string) bool {
	return n.inboxRuntimePermissionSecretDeniedFor(inboxOwnSteps{}, toolName, toolInput, baseCwd)
}

// inboxRuntimePermissionSecretDeniedFor is inboxRuntimePermissionSecretDenied with the asking conversation's own
// spilled tool outputs readable (inboxOwnStepsFor decides whether the tool gets that).
func (n *Node) inboxRuntimePermissionSecretDeniedFor(own inboxOwnSteps, toolName string, toolInput json.RawMessage, baseCwd string) bool {
	return n.inboxPolicyEngine().RuntimePermissionSecretDeniedFor(own, toolName, toolInput, baseCwd)
}

// Pure rule functions move to inboxpolicy; these aliases preserve the node package surface and
// the existing white-box call sites and secgate option wiring.
var (
	inboxPathKey                 = inboxpolicy.PathKey
	inboxDecodeFileURI           = inboxpolicy.DecodeFileURI
	inboxJoinUncleaned           = inboxpolicy.JoinUncleaned
	inboxExpandHomeUncleaned     = inboxpolicy.ExpandHomeUncleaned
	inboxLiteralTildePresent     = inboxpolicy.LiteralTildePresent
	inboxUncleanedCandidates     = inboxpolicy.UncleanedCandidates
	inboxSensitiveVirtualRoot    = inboxpolicy.SensitiveVirtualRoot
	inboxPathIsAncestorOfPattern = inboxpolicy.PathIsAncestorOfPattern
	inboxDenyPatternMatches      = inboxpolicy.DenyPatternMatches
	isInboxContentSearchTool     = inboxpolicy.IsContentSearchTool
	isInboxTextEditTool          = inboxpolicy.IsTextEditTool
	isInboxRecursiveSearchTool   = inboxpolicy.IsRecursiveSearchTool
	isInboxFileOrSearchTool      = inboxpolicy.IsFileOrSearchTool
	inboxPatternCheck            = inboxpolicy.PatternCheck
	appendInboxStringOrSlice     = inboxpolicy.AppendStringOrSlice
	collectInboxToolPaths        = inboxpolicy.CollectToolPaths
	inboxOriginalAndResolved     = inboxpolicy.OriginalAndResolved
	inboxReadDenyRule            = inboxpolicy.ReadDenyRule
)

// inboxLarkOutbound says whether a parsed command can make a Lark change or is too opaque to prove read-only. It runs
// before configured allows, bypass-safe bot send/reply, and phone confirmation: none of those is an Inbox confirmation.
func inboxLarkOutbound(cfg proto.AssistantLark, v larkVerdict, command string) bool {
	for _, c := range v.Calls {
		if !larkCallRead(cfg.Gates, c) {
			return true
		}
	}
	if v.CliWrite || v.Unknown {
		return true
	}
	if _, write := gateWrite(cfg.Gates, command); write {
		return true
	}
	// A command substitution or unparsed fragment associated with a gated call cannot be shown to be read-only.
	return (v.Unsure || v.Unparsed) && (len(v.Calls) > 0 || larkCLIRe.MatchString(command))
}
