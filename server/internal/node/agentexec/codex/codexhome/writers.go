package codexhome

import (
	"maps"
	"runtime"
	"slices"
)

// WriterSnapshot identifies the discovery used by one session list. The
// registry protects it with the same lock as the process and rollout maps.
type WriterSnapshot struct {
	scan       uint64
	incomplete bool
}

// Incomplete reports whether a list sampled now lacks complete writer evidence:
// the last scan failed or was reconfigured, the first scan has not finished
// (scan 0 while one is pending), or the snapshot changed during the list. A
// routine rescan in flight does not retire the last complete snapshot; its
// result is applied only by Finish, which drops a superseded scan.
func (s WriterSnapshot) Incomplete(latest uint64, listed *WriterSnapshot) bool {
	return s.incomplete || s.scan == 0 && latest != 0 || listed != nil && *listed != s
}

// ReplacedBy reports a complete snapshot transition. A list built from the
// older complete snapshot can be retried against the newer one. Incomplete
// evidence remains a fail-closed condition and is never treated as a retry.
func (s WriterSnapshot) ReplacedBy(next WriterSnapshot) bool {
	return !s.incomplete && !next.incomplete && s.scan != next.scan
}

type WriterScan = writerScan
type writerScan struct {
	scan                    uint64
	Holders, Endpoints      map[string]string
	CanQuit, Stdio, Desktop map[string]bool
	Procs                   map[string]int
	Homes                   []string
}

func NewWriterScan(seq uint64) WriterScan {
	return writerScan{scan: seq, Holders: map[string]string{}, Endpoints: map[string]string{}, CanQuit: map[string]bool{}, Stdio: map[string]bool{}, Desktop: map[string]bool{}, Procs: map[string]int{}}
}

// Observe counts even excluded homes, so they cannot be pruned while running.
func (w *writerScan) Observe(home string, blocked, desktop bool, endpoint string) {
	w.Procs[home]++
	if !slices.Contains(w.Homes, home) {
		w.Homes = append(w.Homes, home)
	}
	if blocked {
		return
	}
	if desktop {
		w.Desktop[home] = true
	}
	if endpoint == "stdio://" {
		w.Stdio[home] = true
	}
}

func (w writerScan) Hold(id, home, endpoint string, terminal bool) {
	if endpoint == "" {
		w.Holders[id] = "Codex"
	} else {
		w.Holders[id] = "app-server"
	}
	if shared := ResolvedEndpoint(home, endpoint, ControlEndpoint(home)); shared != "" {
		w.Endpoints[id] = shared
	}
	old, seen := w.CanQuit[id]
	w.CanQuit[id] = (!seen || old) && endpoint == "" && runtime.GOOS != "windows" && terminal
}

// Finish only accepts the latest discovery. Partial scans can retain evidence
// against takeover, never old endpoints, pane bindings or permission to quit.
func (w writerScan) Finish(latest uint64, complete bool, previous map[string]string, stdio, desktop map[string]bool, procs map[string]int) (WriterSnapshot, bool) {
	if latest != w.scan {
		return WriterSnapshot{}, false
	}
	if !complete {
		for id, holder := range previous {
			if w.Holders[id] == "" {
				w.Holders[id] = holder
			}
		}
		for id := range w.Holders {
			w.CanQuit[id] = false
		}
		maps.Copy(w.Stdio, stdio)
		maps.Copy(w.Desktop, desktop)
		for home, count := range procs {
			w.Procs[home] = max(count, w.Procs[home])
		}
	}
	return WriterSnapshot{scan: w.scan, incomplete: !complete}, true
}
