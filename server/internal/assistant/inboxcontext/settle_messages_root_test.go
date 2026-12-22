package inboxcontext_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/inboxcontext"
)

func TestSettleMessagesReadsWhatIsWhole(t *testing.T) {
	got := inboxcontext.ParseSettleMessages(`{"more":true,"messages":[{"id":"a","pos":"1","mine":true},{"id":"b","pos":"2","text":"示例`)
	if len(got) != 1 || got[0].ID() != "a" || !got[0].Mine() {
		t.Fatalf("%+v", got)
	}
	if got := inboxcontext.ParseSettleMessages(`not json`); got != nil {
		t.Fatalf("%+v", got)
	}
	if !inboxcontext.PositionAfter("1000", "999") || inboxcontext.PositionAfter("999", "1000") ||
		inboxcontext.PositionAfter("x", "1") || inboxcontext.PositionAfter("1", "") {
		t.Fatal("positionAfter")
	}
}
