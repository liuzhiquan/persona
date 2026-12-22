//go:build !assistant_shard || assistant_cards_views

package integration

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestViewsPersistAcrossAssistantRestart(t *testing.T) {
	url := os.Getenv("PERSONA_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PERSONA_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	database, err := db.Open(ctx, url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	store := repositorystore.New(database)
	f := newViewHub()
	conversation := randomConversationID()
	f.setSessions(testMachine, proto.Session{SessionID: conversation, Assistant: true})
	s := newService(t, f, store)
	out, err := toolView(ctx, s, testMachine, conversation, "view_show", json.RawMessage(`{"view":{"fallback":"Before","sections":[]}}`))
	if err != nil {
		t.Fatal(err)
	}
	var made struct{ ID string }
	if err := json.Unmarshal([]byte(out), &made); err != nil {
		t.Fatal(err)
	}
	update := json.RawMessage(`{"id":"` + made.ID + `","view":{"fallback":"After","sections":[]}}`)
	if _, err := toolView(ctx, s, testMachine, conversation, "view_update", update); err != nil {
		t.Fatal(err)
	}
	resumed := newService(t, f, store)
	got, err := toolView(ctx, resumed, testMachine, conversation, "view_get", json.RawMessage(`{"id":"`+made.ID+`"}`))
	if err != nil || !strings.Contains(got, `"version":2`) || !strings.Contains(got, `"fallback":"After"`) {
		t.Fatalf("%s %v", got, err)
	}
	w := httptest.NewRecorder()
	resumed.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/assistant/conversations/"+conversation+"/feed", nil))
	if w.Code != 200 {
		t.Fatalf("feed %d %s", w.Code, w.Body.String())
	}
	var snapshot struct {
		Items []assistantwire.FeedItem   `json:"items"`
		Views map[string]json.RawMessage `json:"views"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	cards := snapshot.Views
	var card wire.AssistantView
	if err == nil {
		err = json.Unmarshal(cards[made.ID], &card)
	}
	if err != nil || len(cards) != 1 || card.Version != 2 {
		t.Fatalf("%s %v", cards[made.ID], err)
	}
	items := snapshot.Items
	if len(items) != 1 || items[0].Kind != assistantwire.FeedView || items[0].Ref != made.ID {
		t.Fatalf("%+v %v", items, err)
	}
}
