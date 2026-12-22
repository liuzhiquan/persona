package orcahost_test

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/orca"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/orcahost"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/orcahost/orcaisotest"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/orcahost/orcawire"
	"github.com/nwverse/persona/server/internal/orcart"
	"github.com/nwverse/persona/server/internal/orcart/orcarttest"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type bookBridgeLocal struct {
	book *orca.Book
}

func (l *bookBridgeLocal) NoteChat(orcaID, agent, provider, title string, tree orcahost.Worktree, updated int64, now time.Time) (string, string, int64) {
	e := l.book.Note(orca.Entry{
		Orca:     orcaID,
		Agent:    agent,
		Provider: provider,
		Cwd:      tree.Path,
		Space:    tree.WorktreeID,
		Branch:   tree.Branch,
		Parent:   orca.Parent(tree.WorktreeID, tree.ParentWorktreeID),
		Title:    title,
		Updated:  updated,
	}, now)
	return e.Persona, e.Title, e.Updated
}

func (l *bookBridgeLocal) AppendClosed(rows []*orcawire.SessionRow, open map[string]bool, orcaOf map[string]string, closed map[string]bool, now time.Time) []*orcawire.SessionRow {
	for _, e := range l.book.Closed(open, orcaOf, now) {
		rows = append(rows, orca.ClosedRow(e))
		orcaOf[e.Persona] = e.Orca
		closed[e.Persona] = true
	}
	return rows
}

func (l *bookBridgeLocal) ChatAgent(orcaID string) string {
	e, _ := l.book.Entry(orcaID)
	return e.Agent
}

func (l *bookBridgeLocal) Flush()                                 { l.book.Flush(time.Now(), true) }
func (l *bookBridgeLocal) ForgetChat(orcaID string)               { l.book.Forget(orcaID) }
func (l *bookBridgeLocal) PublishChats(map[string]string)         {}
func (l *bookBridgeLocal) PublishBotHomes(*orcahost.BotHomes)     {}
func (l *bookBridgeLocal) Preview(s string) string                { return s }
func (l *bookBridgeLocal) Images([]proto.Image) ([]string, error) { return nil, nil }
func (l *bookBridgeLocal) ToolSummary(string, json.RawMessage) string {
	return ""
}
func (l *bookBridgeLocal) ReadonlyStartUnsupported() error { return nil }
func (l *bookBridgeLocal) RealPath(p string) string        { return p }
func (l *bookBridgeLocal) LauncherModelLimit() int         { return 200 }
func (l *bookBridgeLocal) StartPrefix() string             { return orca.StartPrefix }
func (l *bookBridgeLocal) StartID(id string) string        { return id }

func waitUntil(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", desc)
		case <-ticker.C:
		}
	}
}

func TestOrcaBotChatTitlesDoNotCollide(t *testing.T) {
	const (
		sideID   = "orca_side_s1"
		sideUUID = "11111111-2222-4333-8444-555555555555"
		tabID    = "orca_tab_t1"
		tabUUID  = "22222222-3333-4444-8555-666666666666"
		botName  = "mybot"
		folder   = "/home/example/.orca/bots/mybot"
	)
	o := orcaisotest.NewBots(t)
	o.Fake.SetStatus(map[string]any{"capabilities": orcaisotest.ControlsCaps})

	var (
		mu              sync.Mutex
		sideCustomTitle string
		homeID          = orcaisotest.BotHome
		homeClosed      bool
		rows            = map[string]*orcawire.SessionRow{}
		botChatCalls    atomic.Int64
	)
	providers := map[string]string{
		orcaisotest.BotHome:    orcaisotest.BotHomeUUID,
		orcaisotest.BotRun:     orcaisotest.BotRunUUID,
		orcaisotest.BotNewHome: orcaisotest.BotNewHomeUUID,
		sideID:                 sideUUID,
		tabID:                  tabUUID,
	}
	updateTrees := func() {
		mu.Lock()
		closed := homeClosed
		mu.Unlock()
		agents := []any{}
		if !closed {
			agents = append(agents, orcarttest.Params{
				"paneKey":          "structured-agent-session-" + orcaisotest.BotHome + ":aa",
				"agentType":        "claude",
				"state":            "done",
				"conversationName": botName,
				"updatedAt":        1795756239063,
			})
		}
		agents = append(agents,
			orcarttest.Params{
				"paneKey":          "structured-agent-session-" + sideID + ":ss",
				"agentType":        "claude",
				"state":            "done",
				"conversationName": botName,
				"updatedAt":        1795756239000,
			},
			orcarttest.Params{
				"paneKey":          "structured-agent-session-" + orcaisotest.BotRun + ":bb",
				"agentType":        "claude",
				"state":            "done",
				"conversationName": "Look around",
				"updatedAt":        1795751550629,
			},
			orcarttest.Params{
				"paneKey":          "structured-agent-session-" + orcaisotest.BotNewHome + ":cc",
				"agentType":        "claude",
				"state":            "done",
				"conversationName": botName,
				"updatedAt":        1795751550000,
			},
		)
		o.Fake.SetWorktrees(orcarttest.Params{
			"worktreeId": orcaisotest.BotWorktree,
			"path":       folder,
			"branch":     "",
			"hostId":     "local",
			"agents":     agents,
		})
	}
	updateTrees()

	o.Fake.Handle("agentSession.history", func(p orcarttest.Params) any {
		session, _ := p["sessionId"].(string)
		provider, ok := providers[session]
		if !ok {
			return orcarttest.Fail{Code: "agent_session_identity_required"}
		}
		return map[string]any{
			"ok": true,
			"page": map[string]any{
				"sessionId": session,
				"epoch":     "epoch-1",
				"fence":     7,
				"working":   false,
				"items":     []any{},
				"hasOlder":  false,
				"hasNewer":  false,
				"window":    map[string]any{},
			},
			"providerSession": map[string]any{"key": "session_id", "id": provider},
		}
	})
	o.Fake.Handle("bots.roster", func(orcarttest.Params) any {
		return map[string]any{"bots": []any{
			map[string]any{"id": orcaisotest.BotID, "name": botName, "agent": "claude", "paused": false, "linked": []any{}},
		}}
	})
	o.Fake.Handle("bots.chats", func(orcarttest.Params) any {
		botChatCalls.Add(1)
		mu.Lock()
		curHome := homeID
		mu.Unlock()
		chats := []any{
			map[string]any{"id": curHome, "title": "Home", "lastActivityAt": 1795756238978, "home": true, "closed": false},
			map[string]any{"id": sideID, "title": "Fix login bug", "lastActivityAt": 1795756238000, "home": false, "closed": false},
		}
		if curHome != orcaisotest.BotHome {
			chats = append(chats, map[string]any{"id": orcaisotest.BotHome, "title": "Home", "lastActivityAt": 1795756000000, "home": true, "closed": true})
		}
		return map[string]any{"bot": botName, "chats": chats}
	})
	o.Fake.Handle("session.tabs.listAll", func(orcarttest.Params) any {
		mu.Lock()
		curHome := homeID
		curCustom := sideCustomTitle
		mu.Unlock()
		sideTab := map[string]any{"type": "agent-session", "sessionId": sideID, "agent": "claude", "title": "Fix login bug"}
		if curCustom != "" {
			sideTab["customTitle"] = curCustom
		}
		return map[string]any{"snapshots": []any{
			map[string]any{"worktree": orcaisotest.BotWorktree, "tabs": []any{
				map[string]any{"type": "agent-session", "sessionId": curHome, "agent": "claude", "title": "Home"},
				sideTab,
				map[string]any{"type": "agent-session", "sessionId": tabID, "agent": "claude", "title": "Refactor parser"},
			}},
		}}
	})
	o.Fake.Handle("agentSession.rename", func(p orcarttest.Params) any {
		if p["sessionId"] == sideID {
			if name, ok := p["name"].(string); ok {
				mu.Lock()
				sideCustomTitle = name
				mu.Unlock()
			}
		}
		return map[string]any{"name": p["name"], "applied": true}
	})

	bridgeConn, hostConn := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	hostPeer := rpc.New("n", hostConn)
	hostPeer.OnRequest = func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"ok": true}, nil
	}
	hostPeer.OnEvent = func(event string, params json.RawMessage) {
		if event != "runtime.sessions" {
			return
		}
		var push struct {
			Sessions []*orcawire.SessionRow `json:"sessions"`
		}
		if json.Unmarshal(params, &push) != nil {
			return
		}
		next := make(map[string]*orcawire.SessionRow, len(push.Sessions))
		for _, r := range push.Sessions {
			next[string(r.SessionID)] = r
		}
		mu.Lock()
		rows = next
		mu.Unlock()
	}

	hostDone := make(chan error, 1)
	go func() { hostDone <- hostPeer.Serve(ctx, hostConn) }()

	bridge := orcahost.NewBridge(&orcart.Client{MetaPath: o.Fake.MetaPath}, bridgeConn, &bookBridgeLocal{book: orca.OpenBook("")}, t.Logf)
	bridgeDone := make(chan error, 1)
	go func() {
		bridgeDone <- bridge.Run(ctx, "test", "inst", 30*time.Millisecond, 30*time.Millisecond, 50*time.Millisecond)
	}()

	t.Cleanup(func() {
		cancel()
		_ = bridgeConn.Close()
		_ = hostConn.Close()
		<-bridgeDone
		<-hostDone
	})

	snapshot := func() map[string]*orcawire.SessionRow {
		mu.Lock()
		defer mu.Unlock()
		return rows
	}

	waitUntil(t, "distinct bot chat titles", func() bool {
		r := snapshot()
		home, ok1 := r[orcaisotest.BotHomeUUID]
		side, ok2 := r[sideUUID]
		run, ok3 := r[orcaisotest.BotRunUUID]
		tab, ok4 := r[tabUUID]
		return ok1 && ok2 && ok3 && ok4 &&
			home.Title == "Home" &&
			side.Title == "Fix login bug" &&
			run.Title == "Look around" &&
			tab.Title == "Refactor parser"
	})

	var okReply map[string]any
	if err := hostPeer.Call(ctx, "session.rename", map[string]any{"session_id": sideUUID, "title": "Renamed task"}, &okReply); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "renamed side chat", func() bool {
		r, ok := snapshot()[sideUUID]
		return ok && r.Title == "Renamed task"
	})

	postRenameTrees := o.Fake.Count("worktree.ps")
	postRenameBotChats := botChatCalls.Load()
	waitUntil(t, "post-rename worktree.ps and bots.chats refreshes", func() bool {
		return o.Fake.Count("worktree.ps") >= postRenameTrees+3 &&
			botChatCalls.Load() >= postRenameBotChats+2
	})
	if r := snapshot()[sideUUID]; r == nil || r.Title != "Renamed task" {
		got := ""
		if r != nil {
			got = r.Title
		}
		t.Fatalf("side chat title reverted to %q after refresh", got)
	}

	mu.Lock()
	homeID = orcaisotest.BotNewHome
	homeClosed = true
	mu.Unlock()
	updateTrees()
	waitUntil(t, "reset home chat keeps titles", func() bool {
		r := snapshot()
		oldHome, ok1 := r[orcaisotest.BotHomeUUID]
		newHome, ok2 := r[orcaisotest.BotNewHomeUUID]
		return ok1 && ok2 && oldHome.Status == proto.StatusOffline && oldHome.Title == "Home" && newHome.Title == "Home"
	})
}
