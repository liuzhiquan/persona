package orcahost

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/agents"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/orcahost/orcaisotest"
	"github.com/nwverse/persona/server/internal/orcart"
	"github.com/nwverse/persona/server/internal/orcart/orcarttest"
	"github.com/nwverse/persona/server/internal/proto"
)

// agentbot.roster lists the computer's bots from bots.roster with each one's open Home Chat (bots.chats), home folder
// (the worktree its Home Chat runs in) and open items; an Orca that is not running is no bots, not a failure.
func TestAgentBotRosterFindsBotsAndTheirHomeChats(t *testing.T) {
	o := orcaisotest.NewBots(t)
	var roster proto.OrcaBotRoster
	if err := agentBotCall(t, o.Fake, "agentbot.roster", map[string]any{}, &roster); err != nil {
		t.Fatal(err)
	}
	if !roster.Running || len(roster.Bots) != 1 {
		t.Fatalf("roster %+v", roster)
	}
	b := roster.Bots[0]
	if b.BotID != orcaisotest.BotID || b.Name != "Helper" || b.Agent != "claude" || b.Specialty != "Tidies the workspace." ||
		b.HomeSessionID != orcaisotest.BotHome || b.HomeTitle != "Home" || b.Folder != orcaisotest.BotFolder || b.NeedsYou != 1 || b.Open != 1 {
		t.Fatalf("bot %+v", b)
	}
	o.Fake.Stop()
	if err := agentBotCall(t, o.Fake, "agentbot.roster", map[string]any{}, &roster); err != nil {
		t.Fatalf("Orca not running: %v", err)
	}
	if roster.Running || len(roster.Bots) != 0 {
		t.Fatalf("roster without Orca %+v", roster)
	}
}

// A bot bound by its id is read from its open Home Chat, and after the bot started a new Home Chat from the new one,
// never from the closed one; agentbot.items reads its items.
func TestAgentBotHistoryFollowsHomeChatReset(t *testing.T) {
	o := orcaisotest.NewBots(t)
	var page agents.BotPage
	if err := agentBotCall(t, o.Fake, "agentbot.history", agents.BotHistoryRequest{BotID: orcaisotest.BotID, Limit: 5}, &page); err != nil {
		t.Fatal(err)
	}
	if page.SessionID != orcaisotest.BotHome || len(page.Messages) != 1 || page.Messages[0].Blocks[0].Text != "Reply from "+orcaisotest.BotHome {
		t.Fatalf("page %+v", page)
	}
	o.Set(func(o *orcaisotest.Bots) { o.Home = orcaisotest.BotNewHome })
	if err := agentBotCall(t, o.Fake, "agentbot.history", agents.BotHistoryRequest{BotID: orcaisotest.BotID, Limit: 5}, &page); err != nil {
		t.Fatal(err)
	}
	if page.SessionID != orcaisotest.BotNewHome || page.Messages[0].Blocks[0].Text != "Reply from "+orcaisotest.BotNewHome {
		t.Fatalf("after the reset the page came from %q: %+v", page.SessionID, page)
	}
	var items proto.OrcaBotItems
	if err := agentBotCall(t, o.Fake, "agentbot.items", map[string]any{"bot_id": orcaisotest.BotID}, &items); err != nil {
		t.Fatal(err)
	}
	if len(items.Items) != 1 || items.Items[0].ItemID != orcaisotest.BotItemUID || items.Items[0].Question == nil {
		t.Fatalf("items %+v", items)
	}
	if err := agentBotCall(t, o.Fake, "agentbot.history", agents.BotHistoryRequest{BotID: "bot-gone"}, &page); agentBotErrorCode(err) != "not_found" {
		t.Fatalf("an unknown bot: %v", err)
	}
	if err := agentBotCall(t, o.Fake, "agentbot.history", agents.BotHistoryRequest{BotID: orcaisotest.BotID, SessionID: orcaisotest.BotHome}, &page); agentBotErrorCode(err) != "invalid" {
		t.Fatalf("a request naming both a bot and a session: %v", err)
	}
}

// A send naming a bot goes to the exact chat the manager resolved while it is still the bot's Home Chat; once the bot
// started a new one, the send is refused with nothing written, never re-targeted.
func TestAgentBotSendIsPinnedToTheResolvedHomeChat(t *testing.T) {
	o := orcaisotest.NewBots(t)
	var receipt map[string]any
	req := agents.BotSendRequest{BotID: orcaisotest.BotID, SessionID: orcaisotest.BotHome, OperationID: orcart.OperationID(time.UnixMilli(1795756300000), "k1"), Text: "Reply with one word."}
	if err := agentBotCall(t, o.Fake, "agentbot.send", req, &receipt); err != nil || receipt["accepted"] != true {
		t.Fatalf("send %v %v", receipt, err)
	}
	sends := o.Fake.Params("agentSession.send")
	if len(sends) != 1 {
		t.Fatalf("%d writes", len(sends))
	}
	if env, _ := sends[0]["envelope"].(map[string]any); env["sessionId"] != orcaisotest.BotHome {
		t.Fatalf("written to %v", env["sessionId"])
	}
	o.Set(func(o *orcaisotest.Bots) { o.Home = orcaisotest.BotNewHome })
	req.OperationID = orcart.OperationID(time.UnixMilli(1795756400000), "k2")
	if err := agentBotCall(t, o.Fake, "agentbot.send", req, &receipt); agentBotErrorCode(err) != "conflict" {
		t.Fatalf("a send after the reset: %v", err)
	}
	if got := len(o.Fake.Params("agentSession.send")); got != 1 {
		t.Fatalf("the send after the reset wrote (%d writes)", got)
	}
}

// With several decisions the answer is a line each, "<the question's first line, plain> → <answer>".
func TestOrcaItemAnswerSeveralDecisions(t *testing.T) {
	it := proto.OrcaBotItem{ItemID: orcaisotest.BotItemUID, Title: "Find latency wins", Question: &proto.OrcaItemQuestion{EventID: "e4",
		Text:      "Context.\n\n1. " + orcaisotest.BotQuestion + "\n\n2. " + orcaisotest.BotQuestion2,
		Decisions: []proto.OrcaItemDecision{{Question: orcaisotest.BotQuestion, Multi: true}, {Question: orcaisotest.BotQuestion2}}}}
	ix := orcaItemInteraction(orcaisotest.BotHomeUUID, it)
	if len(ix.Questions) != 2 || ix.Questions[0].Question != "**Find latency wins**\n\nContext.\n\n"+orcaisotest.BotQuestion ||
		ix.Questions[1].Question != orcaisotest.BotQuestion2 {
		t.Fatalf("card questions %+v", ix.Questions)
	}
	res := proto.Resolution{Answers: map[string]string{ix.Questions[0].Question: "Front end", ix.Questions[1].Question: "No"}}
	if got, want := orcaItemAnswer(ix, it, res), orcaisotest.BotQuestion+" → Front end\nShip it today? → No"; got != want {
		t.Fatalf("answer %q, want %q", got, want)
	}
	if got := orcaItemAnswer(ix, it, proto.Resolution{Text: "Ask me tomorrow"}); got != "Ask me tomorrow" {
		t.Fatalf("typed answer %q", got)
	}
}

// Only sessions in the bot's home folder fold, under a Home Chat that is listed; the bot's other open chats, sessions
// elsewhere, subagents and ones that already name a parent stay as they are.
func TestLinkOrcaBotRuns(t *testing.T) {
	homes := &BotHomes{homes: []orcaBotHome{{folder: orcaisotest.BotFolder, session: "home"}}, keep: map[string]bool{"home": true, "side": true}}
	list := []proto.Session{
		{SessionID: "home", Cwd: orcaisotest.BotFolder},
		{SessionID: "run", Cwd: orcaisotest.BotFolder},
		{SessionID: "below", Cwd: orcaisotest.BotFolder + "/notes"},
		{SessionID: "side", Cwd: orcaisotest.BotFolder},
		{SessionID: "elsewhere", Cwd: "/home/example/project"},
		{SessionID: "prefix", Cwd: orcaisotest.BotFolder + "-other"},
		{SessionID: "sub", Cwd: orcaisotest.BotFolder, IsSubagent: true},
		{SessionID: "linked", Cwd: orcaisotest.BotFolder},
	}
	list[7].SetParentAgentID("someone")
	LinkBotRuns(list, homes)
	want := map[string]string{"home": "", "run": "home", "below": "home", "side": "", "elsewhere": "", "prefix": "", "sub": "", "linked": "someone"}
	for _, s := range list {
		if got := s.ParentAgentID(); got != want[s.SessionID] {
			t.Errorf("%s folds under %q, want %q", s.SessionID, got, want[s.SessionID])
		}
	}
	unlisted := []proto.Session{{SessionID: "run", Cwd: orcaisotest.BotFolder}}
	LinkBotRuns(unlisted, homes)
	if unlisted[0].ParentAgentID() != "" {
		t.Fatal("folded under a Home Chat that is not listed")
	}
}

func TestResolveChatTitle(t *testing.T) {
	meta := &botChatMeta{
		names: map[string]string{
			"home":     "mybot",
			"side":     "mybot",
			"run":      "mybot",
			"renamed":  "mybot",
			"casefold": "MyBot",
			"basefold": "other",
			"metabase": "other",
			"fallback": "mybot",
			"none":     "mybot",
		},
		titles: map[string]string{
			"home":     "Home",
			"side":     "Fix login bug",
			"run":      "mybot",
			"renamed":  "Fix login bug",
			"casefold": "Home",
			"basefold": "Refactor parser",
			"metabase": "mybot",
			"fallback": "mybot",
			"none":     "  MyBot  ",
		},
	}
	cases := []struct {
		name           string
		orca           string
		path           string
		wtTitle        string
		tabTitle       string
		tabCustomTitle string
		meta           *botChatMeta
		want           string
	}{
		{name: "ordinary worktree keeps row title", orca: "proj", path: "/w/app", wtTitle: "Refactor parser", tabTitle: "Claude Chat", meta: meta, want: "Refactor parser"},
		{name: "ordinary worktree prefers customTitle", orca: "proj", path: "/w/app", wtTitle: "Refactor parser", tabTitle: "Claude Chat", tabCustomTitle: "  Renamed task  ", meta: meta, want: "Renamed task"},
		{name: "bot home chat avoids bot name", orca: "home", path: "/home/example/.orca/bots/mybot", wtTitle: "mybot", tabTitle: "Home", meta: meta, want: "Home"},
		{name: "bot side chat avoids bot name", orca: "side", path: "/home/example/.orca/bots/mybot", wtTitle: "mybot", tabTitle: "Fix login bug", meta: meta, want: "Fix login bug"},
		{name: "bot autonomous run keeps row title", orca: "run", path: "/home/example/.orca/bots/mybot", wtTitle: "Look around", tabTitle: "mybot", meta: meta, want: "Look around"},
		{name: "bot manual customTitle wins", orca: "renamed", path: "/home/example/.orca/bots/mybot", wtTitle: "mybot", tabTitle: "Fix login bug", tabCustomTitle: "Renamed task", meta: meta, want: "Renamed task"},
		{name: "bot name match is case and space insensitive", orca: "casefold", path: "/home/example/.orca/bots/mybot", wtTitle: "  mybot  ", tabTitle: "MYBOT", meta: meta, want: "Home"},
		{name: "bot folder base match triggers fallback", orca: "basefold", path: "/home/example/.orca/bots/mybot", wtTitle: "  MYBOT ", tabTitle: "Refactor parser", meta: meta, want: "Refactor parser"},
		{name: "bot meta matching folder base falls back to tabTitle", orca: "metabase", path: "/home/example/.orca/bots/mybot", wtTitle: "other", tabTitle: "Refactor parser", meta: meta, want: "Refactor parser"},
		{name: "bot falls back to tabTitle when meta matches bot name", orca: "fallback", path: "/home/example/.orca/bots/mybot", wtTitle: "mybot", tabTitle: "Refactor parser", meta: meta, want: "Refactor parser"},
		{name: "unresolved bot chat returns empty to preserve saved title", orca: "none", path: "/home/example/.orca/bots/mybot", wtTitle: "mybot", tabTitle: "mybot", meta: meta, want: ""},
		{name: "nil meta falls back to row title", orca: "home", path: "/home/example/.orca/bots/mybot", wtTitle: "mybot", tabTitle: "Home", meta: nil, want: "mybot"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chat := orcaChat{
				orca: tc.orca,
				tree: orcart.Worktree{Path: tc.path},
				row:  &orcart.AgentRow{ConversationName: tc.wtTitle},
			}
			if got := resolveChatTitle(chat, tc.tabTitle, tc.tabCustomTitle, tc.meta); got != tc.want {
				t.Fatalf("resolveChatTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBotMetaNoteRename(t *testing.T) {
	orig := &botChatMeta{
		names:  map[string]string{"side": "mybot"},
		titles: map[string]string{"side": "Fix login bug"},
		botIDs: map[string]proto.OrcaRef{"side": "bot-1"},
	}
	st := &orcaBotsState{at: time.Now(), meta: orig}
	st.noteRename("side", "  Renamed task  ")
	if !st.at.IsZero() {
		t.Fatalf("at was not reset: %v", st.at)
	}
	if orig.titles["side"] != "Fix login bug" {
		t.Fatalf("original snapshot mutated: %v", orig.titles)
	}
	if got := st.botMeta().titleFor("side"); got != "Renamed task" {
		t.Fatalf("updated title = %q, want Renamed task", got)
	}
	if got := st.botMeta().botIDs["side"]; got != "bot-1" {
		t.Fatalf("botID lost after noteRename: %q", got)
	}
}

func TestReadBotsPreservesMetaOnBotChatsError(t *testing.T) {
	o := orcaisotest.NewBots(t)
	var failChats atomic.Bool
	o.Fake.Handle("bots.roster", func(map[string]any) any {
		return map[string]any{"bots": []any{
			map[string]any{"id": orcaisotest.BotID, "name": "mybot", "agent": "claude", "paused": false, "linked": []any{}},
		}}
	})
	o.Fake.Handle("bots.chats", func(map[string]any) any {
		if failChats.Load() {
			return orcarttest.Fail{Code: "bot_busy"}
		}
		return map[string]any{"bot": "mybot", "chats": []any{
			map[string]any{"id": orcaisotest.BotHome, "title": "Home", "lastActivityAt": 100, "home": true, "closed": false},
			map[string]any{"id": "orca_side_s1", "title": "Fix login bug", "lastActivityAt": 200, "home": false, "closed": false},
		}}
	})
	o.Fake.Handle("bots.items.list", func(map[string]any) any {
		return map[string]any{"botId": orcaisotest.BotID, "botName": "mybot", "items": []any{}}
	})
	b := NewBridge(&orcart.Client{MetaPath: o.Fake.MetaPath}, nil, startLocal{}, t.Logf)
	b.readBots(t.Context(), nil, nil, nil)
	if name, ok := b.bots.botMeta().botNameFor("orca_side_s1"); !ok || name != "mybot" {
		t.Fatalf("initial botName = %q, %v", name, ok)
	}
	if got := b.bots.botMeta().titleFor("orca_side_s1"); got != "Fix login bug" {
		t.Fatalf("initial title = %q, want Fix login bug", got)
	}
	failChats.Store(true)
	b.readBots(t.Context(), nil, nil, nil)
	if name, ok := b.bots.botMeta().botNameFor("orca_side_s1"); !ok || name != "mybot" {
		t.Fatalf("botName lost after bots.chats error = %q, %v", name, ok)
	}
	if got := b.bots.botMeta().titleFor("orca_side_s1"); got != "Fix login bug" {
		t.Fatalf("title lost after bots.chats error = %q, want Fix login bug", got)
	}
	if got := b.bots.botMeta().titleFor(orcaisotest.BotHome); got != "Home" {
		t.Fatalf("home title lost after bots.chats error = %q, want Home", got)
	}
}
