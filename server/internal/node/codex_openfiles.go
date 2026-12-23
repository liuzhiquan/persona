package node

import "github.com/nwverse/persona/server/internal/node/codexrewrite"

func scanOpenRollouts(processes []codexProcess) (map[int][]string, bool) {
	pids := make([]int, 0, len(processes))
	for _, p := range processes {
		if p.pid > 0 {
			pids = append(pids, p.pid)
		}
	}
	return codexrewrite.ScanOpenRollouts(pids, func() (map[int][]string, bool) { return scanOpenRolloutsOS(processes) })
}

func (n *Node) writersIncomplete(pass *codexListPass) bool {
	if n.codices == nil {
		return false
	}
	r := n.codices
	r.mu.Lock()
	defer r.mu.Unlock()
	if pass == nil {
		return r.writers.Incomplete(r.writerScan, nil)
	}
	return r.writers.Incomplete(r.writerScan, pass.writers)
}

func (n *Node) writerSnapshotReplaced(pass *codexListPass) bool {
	if n.codices == nil || pass == nil || pass.writers == nil {
		return false
	}
	n.codices.mu.Lock()
	defer n.codices.mu.Unlock()
	return pass.writers.ReplacedBy(n.codices.writers)
}
