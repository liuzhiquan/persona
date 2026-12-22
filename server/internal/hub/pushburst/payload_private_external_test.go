package pushburst_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// A Just me turn's card (proto.Interaction.Private) is pushed as a health conversation's is: nothing of what it asks
// on the Lock Screen, and no answer buttons that would show its options.
func TestPrivateCardPush(t *testing.T) {
	ix := proto.Interaction{ID: "ix1", Kind: proto.IxQuestion, Summary: "SECRET question", SessionTitle: "SECRET title", Private: true,
		Questions: []proto.Question{{Question: "SECRET?", Options: []proto.QuestionOption{{Label: "SECRET yes"}}}}}
	out := pushburst.InteractionPayloadIn(i18n.En, ix, "server")
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("a private card's push says what it asks: %s", raw)
	}
	if _, ok := pushburst.AskQuestion(ix); ok {
		t.Fatal("a private card's push can answer it")
	}
}
