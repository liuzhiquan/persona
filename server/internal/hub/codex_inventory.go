package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

type codexSaveEntry struct {
	mu      sync.Mutex // serializes PutSetting writes for this machine
	pending bool
	cfg     proto.CodexConfig
	home    string
	gen     uint64
}

func codexInventoryKey(machine string) string { return "codex_inventory/" + machine }

func (h *Hub) codexSaveEntryOf(mid string) *codexSaveEntry {
	h.codexPendingMu.Lock()
	defer h.codexPendingMu.Unlock()
	if h.codexPending == nil {
		h.codexPending = map[string]*codexSaveEntry{}
	}
	e := h.codexPending[mid]
	if e == nil {
		e = &codexSaveEntry{}
		h.codexPending[mid] = e
	}
	return e
}

func (m *Machine) codexConfig(ctx context.Context) proto.CodexConfig {
	var cfg proto.CodexConfig
	if m.hub.store != nil {
		_, _ = m.hub.store.Setting(ctx, codexInventoryKey(m.cfg.ID), &cfg)
	}
	if m.cfg.CodexDiscovery != nil {
		cfg.Discovery = m.cfg.CodexDiscovery
	}
	for _, h := range m.cfg.CodexHomes {
		if !slices.Contains(cfg.Homes, h) {
			cfg.Homes = append(cfg.Homes, h)
		}
	}
	for _, s := range m.cfg.CodexServers {
		i := slices.IndexFunc(cfg.Servers, func(v proto.CodexServer) bool { return v.ID == s.ID })
		if i >= 0 {
			cfg.Servers[i] = s
		} else {
			cfg.Servers = append(cfg.Servers, s)
		}
	}
	return proto.PruneCodexConfigForBlocked(cfg, m.nodeHome(), m.blockedCodexDirs(ctx))
}

// codexInventoryHanded: the node's current connection, as its manager reports it, is the one the hub handed the kept
// inventory to (devices.connected, machineConnected's codex). A node's registry starts empty on every connection and
// gets the kept inventory only then; a report from before (a node before this check waited for it, node
// codex_registry.go rememberCodex) would store that empty registry over what the hub kept: the threads the user joined,
// the other homes and the app-servers. A machine the hub connects itself (no manager reports it) is taken as handed.
func (m *Machine) codexInventoryHanded() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.managed || m.connected && !m.hookedAt.IsZero() && m.hookedAt.Equal(m.connectedAt)
}

func (m *Machine) rememberCodexInventory(raw json.RawMessage) {
	if m.hub.store == nil {
		return
	}
	var cfg proto.CodexConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return
	}
	h := m.hub
	e := h.codexSaveEntryOf(m.cfg.ID)
	home := m.nodeHome()
	h.codexPendingMu.Lock()
	e.cfg = cfg
	e.home = home
	e.pending = true
	e.gen++
	h.codexPendingMu.Unlock()
	h.flushCodexInventory(m.cfg.ID, e)
}

func (h *Hub) flushCodexInventory(mid string, e *codexSaveEntry) {
	if h.store == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for {
		h.codexPendingMu.Lock()
		if !e.pending {
			h.codexPendingMu.Unlock()
			return
		}
		cfg := e.cfg
		home := e.home
		gen := e.gen
		e.pending = false
		h.codexPendingMu.Unlock()
		if !h.quiesce.beginOrDefer(func() {
			h.codexPendingMu.Lock()
			if e.gen == gen {
				e.pending = true
			}
			h.codexPendingMu.Unlock()
		}) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var blocked []string
		if _, err := h.store.Setting(ctx, codexDirsBlockedKey(mid), &blocked); err != nil {
			h.logf("[%s] remember Codex inventory: read blocked dirs: %v", mid, err)
			cancel()
			h.quiesce.end()
			continue
		}
		if home == "" {
			if m := h.localMachine(mid); m != nil {
				home = m.nodeHome()
			}
		}
		cfg = proto.PruneCodexConfigForBlocked(cfg, home, proto.CleanCodexDirPatterns(blocked))
		// Updates come from this authenticated node, not public endpoint URLs. The node never reports credentials.
		if err := h.store.PutSetting(ctx, codexInventoryKey(mid), cfg); err != nil {
			h.logf("[%s] remember Codex inventory: %v", mid, err)
		}
		cancel()
		h.quiesce.end()
	}
}

func (h *Hub) resumeCodexInventory() {
	if h.store == nil {
		return
	}
	type item struct {
		mid string
		e   *codexSaveEntry
	}
	h.codexPendingMu.Lock()
	var todo []item
	for mid, e := range h.codexPending {
		if e.pending {
			todo = append(todo, item{mid: mid, e: e})
		}
	}
	h.codexPendingMu.Unlock()
	if len(todo) == 0 {
		return
	}
	h.nodeWorkers.Add(1)
	go func() {
		defer h.nodeWorkers.Done()
		for _, it := range todo {
			h.flushCodexInventory(it.mid, it.e)
		}
	}()
}

// Blocked Codex home directories per machine (#24650) are the manager's (devices/codexdirs.go): it keeps the patterns,
// answers GET /api/v1/machines/{mid}/codex-dirs and PUT …/codex-dirs/blocked, and hands them to the node, which keeps
// matching homes out of discovery, hooks, SQLite scans, its Codex inventory and session lists. The hub keeps the
// machine's Codex inventory (codex_inventory.go) and prunes it by the same patterns, read from the same settings row,
// so a report from an older node or the inventory handed back on reconnect never brings a blocked home back. The
// machine's default ~/.codex / legacy_home is never blocked.

func codexDirsBlockedKey(machine string) string { return "codex_dirs_blocked/" + machine }

func (m *Machine) nodeHome() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.info.Home
}

// blockedCodexDirs are the machine's blocked patterns as the manager keeps them (nil when there are none or the read
// failed), for pruning the hub's inventory.
func (m *Machine) blockedCodexDirs(ctx context.Context) []string {
	if m.hub.store == nil {
		return nil
	}
	var out []string
	_, _ = m.hub.store.Setting(ctx, codexDirsBlockedKey(m.cfg.ID), &out)
	return proto.CleanCodexDirPatterns(out)
}

// codexDirsState is what GET /api/v1/machines/{mid}/codex-dirs answers (the manager's, codexdirs.go there).
type codexDirsState struct {
	Dirs    []proto.CodexDir `json:"dirs"`
	Blocked []string         `json:"blocked"`
	Home    string           `json:"home,omitempty"`
	Live    bool             `json:"live"`
}

func (m *Machine) codexDirsState(ctx context.Context) codexDirsState {
	var st codexDirsState
	if err := m.hub.managerHTTP(ctx, m.hub.machineOwner(m.cfg.ID), http.MethodGet, "/api/v1/machines/"+m.cfg.ID+"/codex-dirs", nil, &st); err != nil {
		m.hub.logf("[%s] codex dirs: %v", m.cfg.ID, err)
	}
	return st
}

// readBlockedCodexDirs is codexDirsState's Blocked with the error, for changing the list: a failed read is not "none
// blocked", or the PUT that follows would replace every pattern with just the one changed.
func (m *Machine) readBlockedCodexDirs(ctx context.Context) ([]string, error) {
	var st codexDirsState
	if err := m.hub.managerHTTP(ctx, m.hub.machineOwner(m.cfg.ID), http.MethodGet, "/api/v1/machines/"+m.cfg.ID+"/codex-dirs", nil, &st); err != nil {
		return nil, fmt.Errorf("read blocked codex dirs: %w", err)
	}
	return st.Blocked, nil
}

func (m *Machine) setBlockedCodexDirs(ctx context.Context, patterns []string) error {
	return m.hub.managerHTTP(ctx, m.hub.machineOwner(m.cfg.ID), http.MethodPut, "/api/v1/machines/"+m.cfg.ID+"/codex-dirs/blocked",
		map[string]any{"blocked": patterns}, nil)
}
