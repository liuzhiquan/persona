//go:build !assistant_shard || assistant_fleet

package archiveread

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestAgentArchiveBusyUnanswerableClaudeBg(t *testing.T) {
	base := proto.Session{SourceKind: proto.SourceClaudeBg, Status: proto.StatusBlocked, State: proto.StateNeedsYou}
	for _, tc := range []struct {
		name   string
		change func(*proto.Session)
		busy   bool
	}{
		{"no capabilities", func(*proto.Session) {}, false},
		{"no terminal or approval", func(s *proto.Session) { s.Capabilities = &proto.SessionCapabilities{} }, false},
		{"finished children", func(s *proto.Session) {
			s.Subagents = []proto.Subagent{{Running: false}}
			s.Workflows = []proto.Workflow{{Running: false}}
		}, false},
		{"ordinary blocked", func(s *proto.Session) { s.SourceKind = "" }, true},
		{"other source blocked", func(s *proto.Session) { s.SourceKind = proto.SourceRuntime }, true},
		{"idle needs you", func(s *proto.Session) { s.Status = proto.StatusIdle }, true},
		{"approval", func(s *proto.Session) { s.Capabilities = &proto.SessionCapabilities{Approve: true} }, true},
		{"terminal", func(s *proto.Session) { s.Capabilities = &proto.SessionCapabilities{Terminal: true} }, true},
		{"pending interaction", func(s *proto.Session) { s.PendingInteractions = 1 }, true},
		{"starting", func(s *proto.Session) { s.Starting = true }, true},
		{"working status", func(s *proto.Session) { s.Status = proto.StatusWorking }, true},
		{"working state", func(s *proto.Session) { s.State = proto.StateWorking }, true},
		{"background working", func(s *proto.Session) { s.BackgroundWorking = true }, true},
		{"background waiting", func(s *proto.Session) { s.BackgroundWaiting = true }, true},
		{"background task", func(s *proto.Session) { s.Background = []proto.BackgroundTask{{ID: "pending"}} }, true},
		{"running subagent", func(s *proto.Session) { s.Subagents = []proto.Subagent{{Running: true}} }, true},
		{"running workflow", func(s *proto.Session) { s.Workflows = []proto.Workflow{{Running: true}} }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := base
			tc.change(&s)
			if got := ArchiveBusy(s); got != tc.busy {
				t.Fatalf("agentArchiveBusy = %v, want %v", got, tc.busy)
			}
		})
	}
}

func blockedDiscoveredCodex(row *proto.Session) {
	row.Agent, row.SessionID, row.PaneID = "codex", "external-thread", ""
	row.StartedByPersona = false
	row.SourceKind, row.SourceInstanceID = "codex_app_server", "discovered-1234"
	row.Status, row.State = proto.StatusBlocked, proto.StateNeedsYou
	row.Capabilities = &proto.SessionCapabilities{Read: true}
}

func TestAgentArchiveDiscoveredCodexGuards(t *testing.T) {
	for name, edit := range map[string]func(*proto.Session){
		"queued":     func(row *proto.Session) { row.Queued = []string{"Stop"} },
		"pane":       func(row *proto.Session) { row.PaneID = "w1:p1" },
		"ordinary":   func(row *proto.Session) { row.SourceInstanceID = "managed" },
		"history":    func(row *proto.Session) { row.SourceKind = "codex_history" },
		"unknown":    func(row *proto.Session) { row.Capabilities = nil },
		"send":       func(row *proto.Session) { row.Capabilities.Send = true },
		"interrupt":  func(row *proto.Session) { row.Capabilities.Interrupt = true },
		"approve":    func(row *proto.Session) { row.Capabilities.Approve = true },
		"answer":     func(row *proto.Session) { row.Capabilities.AnswerQuestions = true },
		"terminal":   func(row *proto.Session) { row.Capabilities.Terminal = true },
		"attach":     func(row *proto.Session) { row.Capabilities.Attach = true },
		"close":      func(row *proto.Session) { row.Capabilities.Close = proto.Bool(true) },
		"pending":    func(row *proto.Session) { row.PendingInteractions = 1 },
		"background": func(row *proto.Session) { row.BackgroundWorking = true },
	} {
		t.Run(name, func(t *testing.T) {
			var row proto.Session
			blockedDiscoveredCodex(&row)
			edit(&row)
			if !ArchiveBusy(row) {
				t.Fatal("blocked session lost archive protection")
			}
		})
	}
}

// An agy conversation an open to-do or a filing names by its pane's row is known by that id as an alias: the pass
// reads the links of every id the row has (agyaliases.go).
func TestAutoArchiveReadsTheRowsAliases(t *testing.T) {
	row := proto.Session{MachineID: "mac", SessionID: "agy-conversation", Agent: "agy", SourceKind: proto.SourceRuntime}
	row.SetAliases([]string{"agy-ws-pane"})
	done := time.Now().Add(-time.Hour)
	l := SessionLinks{Open: map[[2]string]bool{{"mac", "agy-ws-pane"}: true}, Done: map[[2]string]time.Time{{"mac", "agy-ws-pane"}: done},
		Reviewers: map[[2]string]bool{}}
	open, filed, onTodo, _, lastDone := l.Row("mac", "mac", row, map[[2]string]bool{{"mac", "agy-ws-pane"}: true})
	if !open || !filed || !onTodo || !lastDone.Equal(done) {
		t.Fatalf("links through the alias: open %v filed %v on a to-do %v done %v", open, filed, onTodo, lastDone)
	}
}
