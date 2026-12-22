package hub

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

const ringReply = "今天吃了这些：\n\n```persona-card\n" +
	`{"type":"ring","title":"今天的热量","total":{"value":2000,"unit":"kcal"},"segments":[{"label":"早餐","value":480},{"label":"午餐","value":720}],"note":"还能吃 800 kcal"}` +
	"\n```\n\n继续加油。"

// cardsIn is every persona-card of md, parsed.
func cardsIn(t *testing.T, md string) []wire.PersonaCard {
	t.Helper()
	var out []wire.PersonaCard
	for _, b := range wire.AssistantViewBlocks(md) {
		if b.Language != "persona-card" {
			continue
		}
		var c wire.PersonaCard
		if err := json.Unmarshal(b.Raw, &c); err != nil {
			t.Fatalf("a card that is not JSON: %v\n%s", err, b.Raw)
		}
		out = append(out, c)
	}
	return out
}

// viewsIn is every persona-view of md, parsed.
func viewsIn(t *testing.T, md string) []wire.View {
	t.Helper()
	var out []wire.View
	for _, b := range wire.AssistantViewBlocks(md) {
		if b.Language != "persona-view" {
			continue
		}
		var v wire.View
		if err := json.Unmarshal(b.Raw, &v); err != nil {
			t.Fatalf("a view that is not JSON: %v\n%s", err, b.Raw)
		}
		out = append(out, v)
	}
	return out
}

// mealsRing is the reported card (#3550): a day's goal of 1,950 kcal, 1,770 eaten over four meals.
const mealsRing = "```persona-card\n" +
	`{"type":"ring","title":"今天的热量分配","subtitle":"目标全天摄入","total":{"value":1950,"unit":"kcal"},"segments":[{"label":"早餐","value":420},{"label":"午餐","value":680},{"label":"晚餐","value":520},{"label":"加餐","value":150}]}` +
	"\n```"

// downgradedView is the one persona-view md's ring became, with its section's items by type.
func downgradedView(t *testing.T, md string) (wire.Section, map[string][]wire.Component) {
	t.Helper()
	if len(cardsIn(t, md)) != 0 {
		t.Fatalf("a persona-card is left:\n%s", md)
	}
	views := viewsIn(t, md)
	if len(views) != 1 || len(views[0].Sections) != 1 {
		t.Fatalf("want one persona-view of one section:\n%s", md)
	}
	if views[0].Fallback == "" {
		t.Fatal("the view has no fallback text")
	}
	s := views[0].Sections[0]
	by := map[string][]wire.Component{}
	for _, c := range s.Items {
		by[c.Type] = append(by[c.Type], c)
	}
	return s, by
}

// What each app gets pushed for the same reply: the iOS builds out before the ring (no feature) and an Android without
// it get a persona-view; a new iOS build, Android and the web, which declare persona_card_ring, get the ring.
func TestEachClientGetsTheRingOrAViewPushed(t *testing.T) {
	type app struct {
		name     string
		platform string
		features []string
		wantRing bool
	}
	apps := []app{
		{"old iOS", "ios-app", []string{"elicitation"}, false},
		{"new iOS", "ios-app", []string{"elicitation", featureCardRing}, true},
		{"Android without the feature", "android", []string{"elicitation"}, false},
		{"Android", "android", []string{"elicitation", featureCardRing}, true},
		{"web", "web", []string{"elicitation", featureCardRing}, true},
	}
	h := &Hub{clients: map[*client]struct{}{}}
	clients := map[string]*client{}
	for _, a := range apps {
		c := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{{"m1", "s1"}: true}}
		c.meta.Platform = a.platform
		c.meta.features = map[string]bool{}
		for _, f := range a.features {
			c.meta.features[f] = true
		}
		addTestClient(h, c)
		clients[a.name] = c
	}
	h.itemsToSubscribers("m1", "s1", []proto.Item{{ID: "a1", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: ringReply}}, itemSpan{}, false, false)
	for _, a := range apps {
		var e struct {
			Items []proto.Item `json:"items"`
		}
		if err := json.Unmarshal(<-clients[a.name].out, &e); err != nil || len(e.Items) != 1 {
			t.Fatalf("%s: %v %+v", a.name, err, e)
		}
		if a.wantRing {
			if c := cardsIn(t, e.Items[0].Text); len(c) != 1 || c[0].Type != wire.PersonaCardKindRing {
				t.Fatalf("%s got %+v, want the ring", a.name, c)
			}
			continue
		}
		downgradedView(t, e.Items[0].Text)
	}
}

func TestWorkReportProjectionFollowsEachClientWithoutChangingHistory(t *testing.T) {
	const report = "### Persona work report\n\n- Status: blocked\n- Merged: no\n- Deployed: n/a\n- Waiting: the sample owner\n\n---"
	const archived = "<closeout status=\"done\">\ndid: reviewed the archive\n</closeout>"
	items := []proto.Item{
		{ID: "a1", Role: "assistant", Kind: proto.KindText, Text: "Three examples checked.\n\n" + report},
		{ID: "u2", Role: "user", Kind: proto.KindText, Text: report},
		{ID: "t3", Role: "assistant", Kind: proto.KindText, Text: report, FullSize: 6000},
		{ID: "a4", Role: "assistant", Kind: proto.KindText, Text: archived},
	}
	h := &Hub{clients: map[*client]struct{}{}}
	for _, known := range []bool{true, false} {
		c := &client{out: make(chan []byte, 1), subs: map[[2]string]bool{{"m1", "s1"}: true}}
		c.meta.features = map[string]bool{featureMarkdownCloseout: known}
		addTestClient(h, c)
	}
	h.itemsToSubscribers("m1", "s1", items, itemSpan{}, false, false)
	for c := range h.clients {
		var event struct{ Items []proto.Item }
		if err := json.Unmarshal(<-c.out, &event); err != nil || len(event.Items) != len(items) {
			t.Fatalf("event = %+v, err = %v", event, err)
		}
		got := event.Items[0].Text
		if c.has(featureMarkdownCloseout) {
			if got != items[0].Text {
				t.Errorf("new client got %q", got)
			}
		} else if !strings.HasPrefix(got, "Three examples checked.\n\n<closeout status=\"blocked\"") || !strings.HasSuffix(got, "</closeout>") || strings.Contains(got, "### Persona ") {
			t.Errorf("old client cannot strip the report: %q", got)
		}
		for i := 1; i < len(items); i++ {
			if event.Items[i].Text != items[i].Text {
				t.Errorf("item %d changed: %+v", i, event.Items[i])
			}
		}
	}
	if !strings.HasSuffix(items[0].Text, report) {
		t.Fatal("projection mutated the stored reply")
	}
}

// A REST page declares rings in X-Persona-Features, or by matching a connection of its device that declared them.
func TestRequestWantsRingsByHeaderOrMatchingConnection(t *testing.T) {
	c := &client{device: "d1"}
	c.meta.Platform, c.meta.Version = "ios-app", "2.0+300"
	c.meta.features = map[string]bool{featureCardRing: true}
	h := &Hub{clients: map[*client]struct{}{c: {}}}
	req := func(client string, header string) bool {
		r := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items", nil)
		ctx := context.WithValue(r.Context(), principalKey{}, principal{ID: "d1", Role: roleFull})
		ctx = context.WithValue(ctx, requestClientKey{}, parseRequestClient(client))
		if header != "" {
			r.Header.Set(featuresHeader, header)
		}
		return h.requestWants(r.WithContext(ctx), featureCardRing)
	}
	if !req("ios-app/2.0+300", "") {
		t.Fatal("the new iOS build's page did not match its connection")
	}
	if req("ios-app/1.9+250", "") {
		t.Fatal("an older build of the same device was taken for one that draws rings")
	}
	if req("", "") {
		t.Fatal("a request naming no client was taken for one that draws rings")
	}
	if !req("android/1", "elicitation, persona_card_ring") {
		t.Fatal("the X-Persona-Features header was not read")
	}
}

func TestToolViewsGatedByClientFeatureAndPreserveNodeSlice(t *testing.T) {
	lat, lon := 39.9, 116.3
	view := wire.View{Fallback: "Route", Sections: []wire.Section{{Items: []wire.Component{{Type: wire.ComponentMap, Markers: []wire.MapMarker{{ID: "p1", Lat: &lat, Lon: &lon, Label: "Home"}}}}}}}
	items := []proto.Item{
		{ID: "r1", Seq: 1, Role: "user", Kind: proto.KindToolResult, Text: "ok", ToolViews: []wire.View{view}},
		{ID: "f1", Seq: 2, Role: "assistant", Kind: proto.KindFold, Fold: &proto.Fold{Items: 2, Tools: 1, ThroughSeq: 2, ThroughID: "r1", ToolNames: []string{"amap_route"}, Changes: []proto.FoldChange{},
			ToolViews: []proto.FoldToolView{{ItemID: "r1", ToolUseID: "u1", Tool: "amap_route", View: view}}}},
	}

	if got := clientItemsCompat(i18n.En, true, true, true, items); &got[0] != &items[0] {
		t.Fatal("client with tool_views got unnecessary copy")
	}
	stripped := clientItemsCompat(i18n.En, true, true, false, items)
	if len(stripped[0].ToolViews) != 0 || len(stripped[1].Fold.ToolViews) != 0 {
		t.Fatalf("expected tool views stripped for legacy client: %+v", stripped)
	}
	if len(items[0].ToolViews) != 1 || len(items[1].Fold.ToolViews) != 1 {
		t.Fatal("node slice or fold mutated while stripping tool views")
	}

	h := &Hub{clients: map[*client]struct{}{}}
	if !slices.Contains(h.features(), proto.FeatureToolViews) {
		t.Fatalf("hub features missing %q: %v", proto.FeatureToolViews, h.features())
	}
	oldClient := &client{out: make(chan []byte, 2), subs: map[[2]string]bool{{"m1", "s1"}: true}, meta: clientMeta{Platform: "ios-app", Version: "1.0", features: map[string]bool{}}}
	newClient := &client{out: make(chan []byte, 2), subs: map[[2]string]bool{{"m1", "s1"}: true}, device: "d2", meta: clientMeta{Platform: "web", Version: "2.0", features: map[string]bool{proto.FeatureToolViews: true}}}
	addTestClient(h, oldClient)
	addTestClient(h, newClient)
	h.itemsToSubscribers("m1", "s1", items, itemSpan{}, false, false)

	var oldEv, newEv struct {
		Items []proto.Item `json:"items"`
	}
	if err := json.Unmarshal(<-oldClient.out, &oldEv); err != nil || len(oldEv.Items) != 2 {
		t.Fatalf("old client decode: %v", err)
	}
	if len(oldEv.Items[0].ToolViews) != 0 || len(oldEv.Items[1].Fold.ToolViews) != 0 {
		t.Fatalf("old client received tool_views: %+v", oldEv.Items)
	}
	if err := json.Unmarshal(<-newClient.out, &newEv); err != nil || len(newEv.Items) != 2 {
		t.Fatalf("new client decode: %v", err)
	}
	if len(newEv.Items[0].ToolViews) != 1 || len(newEv.Items[1].Fold.ToolViews) != 1 {
		t.Fatalf("new client did not receive tool_views: %+v", newEv.Items)
	}
}
