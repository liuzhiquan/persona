package sessioncache

import (
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sessionlist"
)

func TestNavigationQueryValidation(t *testing.T) {
	values := func(raw string) url.Values {
		q, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	tests := []struct {
		name string
		raw  string
		// queryErr simulates the ordinary items parser failing on the same query.
		queryErr bool
		want     int
	}{
		{name: "ordinary", raw: "limit=20", want: NavigationNone},
		{name: "ordinary parse error without navigation key", raw: "limit=bogus", queryErr: true, want: NavigationNone},
		{name: "parse error with preview key", raw: "limit=bogus&preview=1:2", queryErr: true, want: NavigationInvalid},
		{name: "preview", raw: "preview=1:abc", want: NavigationPreview},
		{name: "around", raw: "around_seq=12", want: NavigationWindow},
		{name: "preview and around", raw: "preview=1:a&around_seq=12", want: NavigationInvalid},
		{name: "radius without around", raw: "radius=2", want: NavigationInvalid},
		{name: "highlights with preview", raw: "preview=1:a&highlights=1", want: NavigationPreview},
		{name: "highlights repeated", raw: "around_seq=2&highlights=1&highlights=1", want: NavigationInvalid},
		{name: "meta only requires user inputs", raw: "meta_only=1", want: NavigationInvalid},
		{name: "meta only with user inputs is an ordinary read", raw: "meta_only=1&user_inputs=1", want: NavigationNone},
		{name: "meta only repeated", raw: "meta_only=1&meta_only=1&user_inputs=1", want: NavigationInvalid},
		{name: "preview forbids paging", raw: "preview=1:a&limit=2", want: NavigationInvalid},
		{name: "around forbids fold", raw: "around_seq=2&fold_work=1", want: NavigationInvalid},
		{name: "around forbids highlights", raw: "around_seq=2&highlights=1", want: NavigationInvalid},
		{name: "history repeated", raw: "around_seq=2&history=a&history=b", want: NavigationInvalid},
		{name: "history empty", raw: "around_seq=2&history=", want: NavigationInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			queryErr := error(nil)
			if tc.queryErr {
				queryErr = errors.New("ordinary parse")
			}
			got := ParseNavigationQuery(values(tc.raw), tc.raw, queryErr)
			if got.Phase != tc.want {
				t.Fatalf("phase = %d, want %d", got.Phase, tc.want)
			}
		})
	}
}

func TestHasNavigationQueryRawKey(t *testing.T) {
	if !HasNavigationQuery("limit=x&preview=") {
		t.Fatal("preview key must be recognized even without a value")
	}
	if HasNavigationQuery("highlights%5B%5D=1") {
		// decoded key is highlights[], not highlights: only exact navigation keys count.
		t.Fatal("non-navigation key matched")
	}
	if HasNavigationQuery("limit=20&fold_work=1") {
		t.Fatal("ordinary items parameter treated as navigation")
	}
}

func TestBuildInputPreview(t *testing.T) {
	q := url.Values{}
	q.Add("preview", "12:input-a")
	q.Add("preview", "13:input-b")
	p, ok := BuildInputPreview(q, "m/session", "hist")
	if !ok {
		t.Fatal("valid preview rejected")
	}
	if string(p.SessionID) != "m/session" || p.History != "hist" || len(p.Positions) != 2 {
		t.Fatalf("unexpected request: %+v", p)
	}
	if p.Positions[0].Seq != 12 || p.Positions[0].ID != "input-a" {
		t.Fatalf("first position = %+v", p.Positions[0])
	}
	q.Set("preview", "0:input-a")
	if _, ok := BuildInputPreview(q, "m/s", ""); ok {
		t.Fatal("seq 0 accepted")
	}
	q = url.Values{}
	for i := 0; i <= proto.MaxInputPreviews; i++ {
		q.Add("preview", "1:id")
	}
	if _, ok := BuildInputPreview(q, "m/s", ""); ok {
		t.Fatal("oversized preview accepted")
	}
}

func TestBuildItemsWindow(t *testing.T) {
	q := url.Values{"around_seq": {"100"}, "radius": {"10"}}
	p, target, ok := BuildItemsWindow(q, "m/s", "h")
	if !ok || target != 100 {
		t.Fatalf("window rejected: target=%d ok=%v", target, ok)
	}
	if p.FromSeq != 90 || p.ThroughSeq != 110 || string(p.SessionID) != "m/s" {
		t.Fatalf("window = %+v", p)
	}
	q.Set("around_seq", "0")
	if _, _, ok := BuildItemsWindow(q, "m/s", ""); ok {
		t.Fatal("seq 0 accepted")
	}
	q.Set("around_seq", "10")
	q.Set("radius", "101")
	if _, _, ok := BuildItemsWindow(q, "m/s", ""); ok {
		t.Fatal("radius above the cap accepted")
	}
	q.Set("radius", "x")
	if _, _, ok := BuildItemsWindow(q, "m/s", ""); ok {
		t.Fatal("non-numeric radius accepted")
	}
}

func TestSearchContextProjections(t *testing.T) {
	machines := []proto.Machine{
		{ID: "m1", Name: "Laptop", HubID: "h1", HubName: "Home"},
		{ID: "m2", Name: "NAS", HubID: "h1", HubName: "Home"},
	}
	names := SearchMachineNames(machines)
	if names["m1"] != "Laptop" || names["m2"] != "NAS" {
		t.Fatalf("single-hub names = %#v", names)
	}
	machines[1].HubID, machines[1].HubName = "h2", "Office"
	names = SearchMachineNames(machines)
	if names["m1"] != "Home · Laptop" || names["m2"] != "Office · NAS" {
		t.Fatalf("multi-hub names = %#v", names)
	}

	pinned := SearchPinnedIDs([]string{"m1/session/with/slashes", "unknown/s"}, machines)
	if !pinned[sessionlist.ListID("m1", "session/with/slashes")] || len(pinned) != 1 {
		t.Fatalf("pinned = %#v", pinned)
	}

	errors := SearchErrorIDs([]proto.Interaction{
		{MachineID: "m1", SessionID: "s1"},
		{MachineID: "m2", SessionID: "child", FoldedUnder: "parent", FoldedUnderMachineID: "m1"},
	})
	if !errors[sessionlist.ListID("m1", "s1")] || !errors[sessionlist.ListID("m1", "parent")] || len(errors) != 2 {
		t.Fatalf("errors = %#v", errors)
	}
}

func TestHistoryAndCatalogScope(t *testing.T) {
	if !HistoryInScope("m1", "own", "", "", "") {
		t.Fatal("unrestricted history filtered a machine")
	}
	if HistoryInScope("m2", "own", "m1", "", "") {
		t.Fatal("wrong machine passed")
	}
	if HistoryInScope("m1", "other", "", "own", "") {
		t.Fatal("wrong extension manager passed")
	}
	if HistoryInScope("m1", "other", "", "", "own") {
		t.Fatal("wrong named manager passed")
	}
	if !HistoryInScope("m1", "own", "m1", "own", "own") {
		t.Fatal("fully matching scope rejected")
	}

	counts := sessionlist.PlaceCounts{
		Project: map[sessionlist.Place]sessionlist.PlaceCount{
			{Machine: "m1", Key: "/repo"}:  {Total: 2},
			{Machine: "m1"}:                {Total: 1},
			{Machine: "m2", Key: "/other"}: {Total: 1},
		},
		Group: map[sessionlist.Place]sessionlist.PlaceCount{
			{Machine: "m1", Key: "space"}: {Total: 2},
			{Machine: "m2", Key: "space"}: {Total: 1},
		},
	}
	machines, places := CatalogScope(counts, func(mid string) bool { return mid == "m1" })
	if !machines["m1"] || machines["m2"] {
		t.Fatalf("machines = %#v", machines)
	}
	if len(places) != 1 || places[0] != (sessionlist.Place{Machine: "m1", Key: "/repo"}) {
		t.Fatalf("places = %#v", places)
	}
}

func TestPageProjectionAndExactLookupPredicates(t *testing.T) {
	agents := sessionlist.Options{AgentsOnly: true}
	if !ProjectPageUnread(false, agents, false, false) {
		t.Fatal("agents page should project unread")
	}
	if ProjectPageUnread(true, agents, false, false) {
		t.Fatal("restricted caller must not project space unread")
	}
	if ProjectPageUnread(false, agents, true, false) {
		t.Fatal("exact lookup must stay canonical")
	}
	if ProjectPageUnread(false, sessionlist.Options{Search: "x", AgentsOnly: true}, false, false) {
		t.Fatal("search must stay canonical")
	}
	if !ProjectPageUnread(false, sessionlist.Options{Roots: true, Summary: true}, false, false) {
		t.Fatal("folded summary should project unread")
	}
	if !ProjectPageUnread(false, sessionlist.Options{}, false, true) {
		t.Fatal("space order page should project unread")
	}

	if !ValidExactLookup([]string{"s"}, sessionlist.Options{Machine: "m"}) {
		t.Fatal("valid exact lookup rejected")
	}
	if ValidExactLookup(nil, sessionlist.Options{Machine: "m"}) ||
		ValidExactLookup([]string{""}, sessionlist.Options{Machine: "m"}) ||
		ValidExactLookup([]string{"s", "t"}, sessionlist.Options{Machine: "m"}) ||
		ValidExactLookup([]string{"s"}, sessionlist.Options{}) ||
		ValidExactLookup([]string{"s"}, sessionlist.Options{Machine: "m", Since: "1"}) ||
		ValidExactLookup([]string{"s"}, sessionlist.Options{Machine: "m", Cursor: "c"}) {
		t.Fatal("invalid exact lookup accepted")
	}
}

func TestListErrorVerdict(t *testing.T) {
	if code, status := ListErrorVerdict(errors.New("plain")); code != "invalid_query" || status != http.StatusBadRequest {
		t.Fatalf("plain error = %s %d", code, status)
	}
	if code, status := ListErrorVerdict(&sessionlist.Error{Code: "cursor_expired"}); code != "cursor_expired" || status != http.StatusConflict {
		t.Fatalf("expired cursor = %s %d", code, status)
	}
	if code, status := ListErrorVerdict(&sessionlist.Error{Code: "revision_expired"}); code != "revision_expired" || status != http.StatusConflict {
		t.Fatalf("expired revision = %s %d", code, status)
	}
	_, err := sessionlist.Parse(url.Values{"limit": {"nope"}})
	if code, status := ListErrorVerdict(err); code != "invalid_query" || status != http.StatusBadRequest {
		t.Fatalf("parse error = %s %d", code, status)
	}
	if !CatalogAsked("1") || !CatalogAsked("true") || CatalogAsked("0") || CatalogAsked("") {
		t.Fatal("catalog selector truth table changed")
	}
}
