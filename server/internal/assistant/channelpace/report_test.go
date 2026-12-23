package channelpace_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/channelpace"
	"github.com/nwverse/persona/server/internal/channel"
)

// The snapshot says which channels each conversation's messages came from (newest first) and where a channel's turn is
// followed or was just answered: the hub draws the first and leaves the finished push out for the second.
func TestChannelsReportMarksAndTurns(t *testing.T) {
	now := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	recent := map[string][]channel.Conversation{
		"wechat":       {{MachineID: "server", SessionID: "c1", At: now.Add(-time.Millisecond)}},
		channel.Feishu: {{MachineID: "server", SessionID: "c1", At: now}},
	}
	runs := []*channel.Run{{ID: "r1", Channel: "wechat", MachineID: "server", SessionID: "c2"}}
	var ledger channelpace.Ledger
	ledger.MarkAnswered("server", "old", now.Add(-2*time.Hour))
	ledger.MarkAnswered("server", "c3", now.Add(-time.Minute))

	r := channelpace.BuildChannelsReport(recent, runs, ledger.AnsweredRecent(now))
	if len(r.Marks) != 1 || r.Marks[0].SessionID != "c1" || len(r.Marks[0].Channels) != 2 || r.Marks[0].Channels[0] != channel.Feishu {
		t.Fatalf("marks %+v", r)
	}
	if len(r.Turns) != 2 || r.Turns[0].SessionID != "c2" || !r.Turns[0].Answered.IsZero() || r.Turns[1].SessionID != "c3" || r.Turns[1].Answered.IsZero() {
		t.Fatalf("turns %+v", r.Turns)
	}
}
