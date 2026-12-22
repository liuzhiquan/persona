// Package codexrewrite resolves Codex CLI in-place rewrite/fork thread chains
// and rollout UUIDs without touching Node locks or host state.
//
//persona:layer library
package codexrewrite

import (
	"strings"

	"github.com/nwverse/persona/server/internal/usagemeter"
)

const (
	maxRewriteDepth = 16
	maxRewriteNodes = 64
)

// IsUUID reports whether id is a canonical 36-byte hexadecimal UUID.
func IsUUID(id string) bool { return usagemeter.IsCodexUUID(id) }

// RolloutID extracts the thread UUID from a rollout filename, before any
// _<segment UUID> continuation suffix, or returns "" when absent.
func RolloutID(path string) string { return usagemeter.CodexRolloutID(path) }

// Resolve follows a Codex in-place rewrite/fork chain starting from startID.
//
// childrenOf returns non-subagent rollout IDs whose forked_from_id equals parent,
// newest first. parentOf returns the non-subagent forked_from_id of id (or "").
// pathOf returns the rollout path for a thread ID (or ""). taken reports whether
// another pane already owns the thread. processHolds reports whether the pane's
// live Codex process holds the thread open and whether process descriptors were
// readable.
//
// It returns the deepest verified descendant (id, path) and the ordered slice of
// skipped ancestors (empty when startID is kept).
func Resolve(
	startID, startPath, hookThread, boundThread string,
	childrenOf func(parent string) []string,
	parentOf func(id string) string,
	pathOf func(id string) string,
	taken func(id string) bool,
	processHolds func(id, path string) (held, readable bool),
) (id, path string, ancestors []string) {
	if startID == "" {
		return startID, startPath, nil
	}
	rootChildren := childrenOf(startID)
	hookOther := hookThread != "" && hookThread != startID
	boundOther := boundThread != "" && boundThread != startID
	if len(rootChildren) == 0 && !hookOther && !boundOther {
		return startID, startPath, nil
	}

	curID, curPath := startID, startPath
	var baseAncestors []string

	// A fresh Codex hook on a non-taken descendant confirms the rewrite immediately,
	// even before the periodic rollout snapshot indexes the new file.
	if hookOther && !taken(hookThread) {
		if chain, ok := ancestryTo(hookThread, startID, parentOf); ok {
			if p := pathOf(hookThread); p != "" {
				curID, curPath, baseAncestors = hookThread, p, chain
				if len(childrenOf(curID)) == 0 {
					return curID, curPath, baseAncestors
				}
			}
		}
	}

	// Search the descendant subtree under curID for the deepest (and newest at
	// equal depth) non-taken thread actively held open by this pane's Codex process.
	bestID, bestPath := curID, curPath
	bestAncestors := baseAncestors
	bestDepth := len(baseAncestors)
	anyReadable := false

	type frame struct {
		id        string
		ancestors []string
	}
	visited := map[string]bool{curID: true}
	for _, anc := range baseAncestors {
		visited[anc] = true
	}
	queue := make([]frame, 0, 8)
	enqueueChildren := func(parent string, anc []string) {
		if len(anc) >= maxRewriteDepth {
			return
		}
		var kids []string
		if parent == startID && len(baseAncestors) == 0 {
			kids = rootChildren
		} else {
			kids = childrenOf(parent)
		}
		for _, child := range kids {
			if child == "" || visited[child] || len(visited) >= maxRewriteNodes {
				continue
			}
			visited[child] = true
			nextAnc := make([]string, len(anc)+1)
			copy(nextAnc, anc)
			nextAnc[len(anc)] = parent
			queue = append(queue, frame{id: child, ancestors: nextAnc})
		}
	}
	enqueueChildren(curID, baseAncestors)

	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if !taken(f.id) {
			if p := pathOf(f.id); p != "" {
				held, readable := processHolds(f.id, p)
				if readable {
					anyReadable = true
				}
				if held && len(f.ancestors) > bestDepth {
					bestID, bestPath, bestAncestors, bestDepth = f.id, p, f.ancestors, len(f.ancestors)
				}
			}
		}
		enqueueChildren(f.id, f.ancestors)
	}
	if bestID != startID {
		return bestID, bestPath, bestAncestors
	}

	// Without readable process FD evidence (or before the snapshot lists the child),
	// preserve a prior same-pane binding to a verified descendant unless a fresh
	// hook explicitly contradicts it.
	if !anyReadable && boundOther && (hookThread == "" || hookThread == boundThread) && !taken(boundThread) {
		if chain, ok := ancestryTo(boundThread, startID, parentOf); ok {
			if p := pathOf(boundThread); p != "" {
				held, readable := processHolds(boundThread, p)
				if held || !readable {
					return boundThread, p, chain
				}
			}
		}
	}
	return startID, startPath, nil
}

// ancestryTo walks parentOf upward from child to ancestor, returning the
// top-down slice [ancestor, ..., parent(child)] when reachable.
func ancestryTo(child, ancestor string, parentOf func(string) string) ([]string, bool) {
	if child == "" || ancestor == "" || child == ancestor || parentOf == nil {
		return nil, false
	}
	seen := map[string]bool{child: true}
	var rev []string
	cur := child
	for range maxRewriteDepth {
		parent := parentOf(cur)
		if parent == "" || seen[parent] {
			return nil, false
		}
		rev = append(rev, parent)
		if parent == ancestor {
			for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
				rev[i], rev[j] = rev[j], rev[i]
			}
			return rev, true
		}
		seen[parent] = true
		cur = parent
	}
	return nil, false
}

// TitleName extracts the thread's name from a Codex pane title
// ("<name> | <directory>"; either part may be cut short with "..."), returning
// a matcher for names in session_index.jsonl and whether a name was present.
func TitleName(title string) (name string, match func(string) bool, ok bool) {
	i := strings.LastIndex(title, " | ")
	if i <= 0 {
		return "", nil, false
	}
	name = strings.TrimSpace(title[:i])
	// Codex adds this state prefix while a question is open; it is not part of the thread's name.
	name = strings.TrimPrefix(name, "[ . ] Action Required | ")
	name = strings.TrimPrefix(name, "[ ! ] Action Required | ")
	cut := strings.TrimSuffix(strings.TrimSuffix(name, "..."), "…")
	return name, func(t string) bool { return t == name || (cut != name && strings.HasPrefix(t, cut)) }, true
}

// MatchesAncestorTitle reports whether a terminal title matcher matches the
// current or former name of any rewritten ancestor thread.
func MatchesAncestorTitle(
	ancestors []string,
	match func(string) bool,
	titleOf func(string) string,
	formerlyNamed func(string, func(string) bool) bool,
) bool {
	if match == nil {
		return false
	}
	for _, anc := range ancestors {
		if titleOf != nil {
			if t := titleOf(anc); t != "" && match(t) {
				return true
			}
		}
		if formerlyNamed != nil && formerlyNamed(anc, match) {
			return true
		}
	}
	return false
}
