package donealert

import "github.com/nwverse/persona/server/internal/proto"

// ChildrenRunning reports whether root has a running Codex child among the sessions list returns. Codex children are
// separate sessions, unlike Claude's embedded subagents. The caller supplies the machine's listed sessions and the
// background-running rule, keeping this package independent of fleet storage.
func ChildrenRunning(root proto.Session, list func(keep func(*proto.Session) bool) []proto.Session, backgroundRunning func(proto.Session) bool) bool {
	if CompletionChild(root) {
		return false
	}
	// Only the running children are copied out of the machine's list; of each row only its parent is kept, the last
	// row of an id counting (a parent no row names is "", as is one whose row has none).
	parentOf := map[string]string{}
	running := list(func(sess *proto.Session) bool {
		if sess.ParentSessionID != "" {
			parentOf[sess.SessionID] = sess.ParentSessionID
		} else {
			delete(parentOf, sess.SessionID)
		}
		return sess.SessionID != root.SessionID && CompletionChild(*sess) &&
			(sess.Status == proto.StatusWorking || sess.Status == proto.StatusBlocked || backgroundRunning(*sess))
	})
	for _, child := range running {
		if child.RootSessionID == root.SessionID {
			return true
		}
		seen := map[string]bool{child.SessionID: true}
		for parent := child.ParentSessionID; parent != "" && !seen[parent]; parent = parentOf[parent] {
			if parent == root.SessionID {
				return true
			}
			seen[parent] = true
		}
	}
	return false
}
