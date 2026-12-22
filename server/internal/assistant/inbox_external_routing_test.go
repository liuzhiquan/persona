//go:build !assistant_shard || assistant_inbox

package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/externalbinding/externalbindingadapt"
	"github.com/nwverse/persona/server/internal/assistant/inboxrun"
	"github.com/nwverse/persona/server/internal/assistant/repository"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func externalPushRef() w.ExternalRef {
	return w.ExternalRef{Provider: "push", Container: externalNode("source", "push")}
}

func externalPush(thread, cursor, summary string) connector.InboxThing {
	return connector.InboxThing{Thread: thread, Last: cursor, Title: "Update " + thread,
		Preview: summary, Sender: "Reviewer", At: time.Now(), Context: "Private historical context that is outside the summary"}
}

func TestExternalInboxLegacyForwardCutoverAndRollback(t *testing.T) {
	f := newExternalRoutingFixture(t)
	f.Service.inbox.handing.Lock()
	defer f.Service.inbox.handing.Unlock()
	target := f.todo(t, "todo_legacy_forward", "legacy_agent")
	const link = "https://github.com/example/repo/pull/83"
	if _, _, err := f.store.ImportTodoRepositoryLinkDetails(t.Context(), string(target.ID),
		[]repository.LinkInput{{URL: link, Role: "delivery"}}, "explicit"); err != nil {
		t.Fatal(err)
	}
	turnInboxTodoForwardOn(t, f.Service)
	thing := connector.InboxThing{
		Thread: "example/repo#83", Kind: "review_requested", Last: "comment:1", URL: link, Title: "Review", Sender: "Reviewer", Preview: "Review feedback",
	}
	path, err := externalbindingadapt.Path(githubExternalRef(thing))
	if err != nil {
		t.Fatal(err)
	}
	collect := func(source, id string, wantSends, wantScoped int) {
		t.Helper()
		thing.Last, thing.At = id, time.Now()
		now := f.collect(t, w.InboxSource{ID: source, Via: "github", Things: []connector.InboxThing{thing}})
		f.Service.inbox.forwarding.Lock()
		f.Service.inbox.forwarding.Unlock()
		f.sweep(t, now)
		activity := f.feed(t, target)
		scoped := slices.DeleteFunc(activity, func(row db.FeedRow) bool {
			return strings.Contains(string(row.Body), `"todo_forward_status"`)
		})
		if got := f.sent(); len(got) != wantSends || len(scoped) != wantScoped {
			t.Fatalf("%s %s sent to %v with %d scoped deliveries, want %d and %d", source, id, got, len(scoped), wantSends, wantScoped)
		}
	}
	command := connector.InboxThing{Kind: "command", Thread: "poll/pr", Last: "pr", At: time.Now(),
		Tier: connector.TierFYI, Why: "Informational", Context: link, Preview: link}
	for range 2 {
		f.collect(t, w.InboxSource{ID: "command", Things: []connector.InboxThing{command}})
		f.Service.forwardInboxToTodos(t.Context())
		if queued, _ := f.Service.queuedRelays(); len(queued) != 0 || len(f.sent()) != 0 || len(f.feed(t, target)) != 0 {
			t.Fatal("an informational command reached a task via a matching PR")
		}
	}
	collect("github", "comment:1", 1, 0)
	f.policy(t, path[0], externalRealtime())
	collect("mirror", "comment:1", 1, 0) // legacy already owns this provider event
	collect("github", "comment:2", 2, 1)
	f.policy(t, path[0], w.ExternalPolicy{Mode: new(w.ExternalForwardMode("off"))})
	collect("github", "comment:3", 2, 1) // explicit off also owns the routing decision
	f.policy(t, path[0], w.ExternalPolicy{})
	collect("another", "comment:2", 2, 1) // rollback does not send an already scoped event via legacy
	collect("github", "comment:4", 3, 1)
	if !f.Service.inboxTodoForwardOn(t.Context()) {
		t.Fatal("cutover or rollback changed the legacy setting")
	}
}

func TestExternalInboxLarkTopicKeepsNativeOwnerMessageAndRoutesNewUpdatesOnce(t *testing.T) {
	needsLarkLayer(t)
	f := newExternalRoutingFixture(t)
	target := f.todo(t, "todo_topic", "topic_agent")
	ref := w.ExternalRef{Provider: "lark", Container: externalNode("chat", testChat), Item: externalNode("thread", testThread)}
	thread := TodoThread{Channel: "feishu", ChatID: testChat, ThreadID: testThread}
	if _, err := f.Service.bindThread(t.Context(), string(target.ID), thread, nil); err != nil {
		t.Fatal(err)
	}
	f.hub.mu.Lock()
	f.hub.hello.Owner = "ou_owner"
	f.hub.mu.Unlock()
	f.Service.inbox.externalTriage = func(_ context.Context, in externalTriageInput) ([]externalVerdict, error) {
		if len(in.Candidates) != 1 {
			t.Fatalf("a single topic binding must go through one candidate: %+v", in)
		}
		if strings.Contains(in.Summaries[0], "chatter") {
			return []externalVerdict{{Disposition: "ignore"}}, nil
		}
		return []externalVerdict{{Disposition: "fyi", FYI: []externalTarget{target}}}, nil
	}
	f.policy(t, ref, externalRealtime())
	f.bind(t, ref, target, w.ExternalPolicy{})
	collect := func(id, sender string) time.Time {
		return f.collect(t, w.InboxSource{ID: "larkcli", Things: []connector.InboxThing{{
			Thread: "larkcli:chat:" + testChat + ":thread:" + testThread, Last: id,
			Title: "Topic update", Preview: id, At: time.Now(),
			Tags: []connector.Tag{{Key: connector.TagSender, Value: sender}},
		}}})
	}
	f.sweep(t, collect("om_owner", "ou_owner"))
	if len(f.sent()) != 0 || len(f.feed(t, target)) != 0 {
		t.Fatal("the owner's message reached the scoped Inbox delivery path")
	}
	feishuSay(t, f.Service, f.hub, &FeishuStatus{Ready: true, Enabled: true, Owner: "ou_owner",
		Features: FeishuFeatures{Main: true, Agents: true}}, topicEvent("om_owner", "Proceed with the work"), "")
	decisions, err := f.store.ListTodoDecisions(t.Context(), string(target.ID), true)
	if err != nil || len(decisions) != 1 || decisions[0].SourceMessage != "feishu-om_owner" {
		t.Fatalf("native topic decision: %+v, %v", decisions, err)
	}
	for _, id := range []string{"om_chatter", "om_update"} {
		f.sweep(t, collect(id, "ou_other"))
	}
	queued, _ := f.Service.queuedRelays()
	if got := f.feed(t, target); len(got) != 1 || len(f.sent()) != 0 || len(queued) != 0 {
		t.Fatalf("topic chatter was not filtered or FYI was not passive: %+v, %+v", got, queued)
	}
}

func TestExternalInboxMostSpecificAndConservativeDefaults(t *testing.T) {
	f := newExternalRoutingFixture(t)
	a := f.todo(t, "todo_container", "")
	b := f.todo(t, "todo_item", "item_agent")
	container := externalPushRef()
	item := container
	item.Item = externalNode("item", "alert")
	f.bind(t, item, b, w.ExternalPolicy{})
	f.Service.inbox.externalTriage = func(_ context.Context, in externalTriageInput) ([]externalVerdict, error) {
		if len(in.Candidates) != 1 || in.Candidates[0].ExternalInboxTarget != b || !strings.Contains(in.Summaries[0], "Warning for @me") {
			t.Fatalf("prefilter admitted the wrong event: %+v", in)
		}
		return []externalVerdict{{Disposition: "assign", Owner: &b}}, nil
	}
	const source = "push"
	f.sweep(t, f.collect(t, w.InboxSource{ID: source, Things: []connector.InboxThing{externalPush("alert", "one", "New warning")}}))
	if len(f.feed(t, b)) != 0 {
		t.Fatal("default-off forwarded")
	}

	f.bind(t, container, a, w.ExternalPolicy{})
	f.policy(t, w.ExternalRef{Provider: "push"}, externalRealtime())
	f.policy(t, container, w.ExternalPolicy{PreFilter: &w.ExternalPreFilter{Keywords: []string{"warning"},
		Mentions: []string{"me"}, Senders: []string{"Reviewer"}}})
	f.sweep(t, f.collect(t, w.InboxSource{ID: source, Things: []connector.InboxThing{externalPush("alert", "two", "Warning for @megan")}}))
	if len(f.feed(t, a)) != 0 || len(f.feed(t, b)) != 0 {
		t.Fatal("mention filter matched a partial mention")
	}
	f.sweep(t, f.collect(t, w.InboxSource{ID: source, Extension: true, Things: []connector.InboxThing{externalPush("alert", "three", "Warning for @me")}}))
	if len(f.sent()) != 0 || len(f.feed(t, a)) != 0 || len(f.feed(t, b)) != 1 {
		t.Fatal("most-specific route must only record the accepted update")
	}
	for i, mode := range []w.ExternalForwardMode{"on_demand", "off"} {
		f.policy(t, item, w.ExternalPolicy{Mode: &mode})
		f.sweep(t, f.collect(t, w.InboxSource{ID: source, Things: []connector.InboxThing{externalPush("alert", string(mode), "Warning for @me")}}))
		if len(f.feed(t, b)) != 1 || len(f.feed(t, a)) != 0 {
			t.Fatalf("case %d: item %s fell through to a parent", i, mode)
		}
	}
}

func TestExternalInboxGitHubRolesDedupAndRestart(t *testing.T) {
	f := newExternalRoutingFixture(t)
	delivery := f.todo(t, "todo_delivery", "delivery_agent")
	reference := f.todo(t, "todo_reference_work", "reference_agent")
	closed := f.todo(t, "todo_closed_delivery", "")
	if _, err := f.Service.editTodo(t.Context(), string(closed.ID), db.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	f.Service.inbox.externalTriage = func(context.Context, externalTriageInput) ([]externalVerdict, error) {
		t.Fatal("PR or issue with one open delivery task called triage")
		return nil, nil
	}
	for _, suffix := range []string{"/pull/17", "/issues/17"} {
		link := "https://github.com/example/repo" + suffix
		for _, target := range []externalTarget{delivery, reference, closed} {
			role := "delivery"
			if target == reference {
				role = "reference"
			}
			if _, _, err := f.store.ImportTodoRepositoryLinkDetails(t.Context(), string(target.ID),
				[]repository.LinkInput{{URL: link, Role: role}}, "explicit"); err != nil {
				t.Fatal(err)
			}
		}
		thing := connector.InboxThing{Thread: "example/repo#17" + suffix, Last: "comment:1", URL: link, Title: "Review", Preview: "Review feedback", At: time.Now(), Tier: connector.TierAction}
		path, err := externalbindingadapt.Path(githubExternalRef(thing))
		if err != nil {
			t.Fatal(err)
		}
		ref := path[0]
		// An explicit owner overlay cannot promote a projected reference.
		f.bind(t, ref, reference, externalRealtime())
		f.policy(t, ref, externalRealtime())
		if suffix == "/pull/17" {
			f.bind(t, w.ExternalRef{Provider: "github", Container: ref.Container}, delivery, externalRealtime())
		}
		f.sweep(t, f.collect(t, w.InboxSource{ID: "github", Things: []connector.InboxThing{thing}},
			w.InboxSource{ID: "mirror", Via: "github", Things: []connector.InboxThing{thing}}))
	}
	next := New(Options{Hub: f.hub, Store: func() Store { return f.store }, Logf: testLogf(t)})
	f.Service = next
	now := f.collect(t, w.InboxSource{ID: "third", Via: "github", Things: []connector.InboxThing{{
		Thread: "example/repo#17", Last: "comment:1", URL: "https://github.com/example/repo/pull/17",
		Title: "Review", Preview: "Cross-source copy", At: time.Now(),
	}}})
	f.sweep(t, now)
	if got := f.sent(); !slices.Equal(got, []string{"delivery_agent", "delivery_agent"}) {
		t.Fatalf("delivery owner should get one update per object; sent to %v", got)
	}
	fyiCount, ownerCount, closedCount := len(f.feed(t, reference)), len(f.feed(t, delivery)), len(f.feed(t, closed))
	if fyiCount != 2 || ownerCount != 2 || closedCount != 0 {
		t.Fatalf("FYI = %d, owner delivery = %d, closed = %d", fyiCount, ownerCount, closedCount)
	}
}

func TestExternalInboxTriageCoalescesWithLiveOwner(t *testing.T) {
	f := newExternalRoutingFixture(t)
	a := f.todo(t, "todo_first", "first_agent")
	b := f.todo(t, "todo_second", "second_agent")
	fyi := f.todo(t, "todo_fyi", "fyi_agent")
	post := func(thread, cursor string) time.Time {
		thing := externalPush(thread, cursor, "Build failed")
		thing.URL = "https://github.com/example/project/pull/17"
		return f.collect(t, w.InboxSource{ID: "github", Things: []connector.InboxThing{thing}})
	}
	scope := w.ExternalRef{Provider: "github", Container: externalNode("repository", "example/project"), Item: externalNode("pull_request", "17")}
	f.bind(t, scope, a, externalRealtime())
	f.bind(t, scope, b, externalRealtime())
	f.bind(t, scope, fyi, w.ExternalPolicy{Mode: new(w.ExternalForwardMode("realtime"))})

	calls := 0
	f.Service.inbox.externalTriage = func(_ context.Context, input externalTriageInput) ([]externalVerdict, error) {
		calls++
		raw, err := json.Marshal(input)
		if err != nil || len(input.Candidates) != 3 || len(input.Summaries) != 1 ||
			strings.Contains(string(raw), "Private historical context") || strings.Contains(string(raw), "external_ref") {
			t.Fatalf("non-compact triage input: %s (%v)", raw, err)
		}
		for _, c := range input.Candidates {
			if c.ID == "" || c.Kind != "todo" || c.Title == "" || c.Scope != "A compact scope" || c.Status != "open" {
				t.Fatalf("invalid candidate: %+v", c)
			}
		}
		target := a
		if calls > 1 {
			target = b
		}
		return []externalVerdict{{Disposition: "assign", Owner: &target, FYI: []externalTarget{fyi, fyi}}}, nil
	}
	for _, cursor := range []string{"first", "second"} {
		f.sweep(t, post("alerts", cursor))
	}
	if got := f.sent(); calls != 2 || !slices.Equal(got, []string{"first_agent", "first_agent"}) {
		t.Fatalf("calls = %d; two different events must use the same live owner, got %v", calls, got)
	}
	if len(f.feed(t, b)) != 0 || len(f.feed(t, fyi)) != 2 {
		t.Fatal("second owner received a dispatch, or the read-only FYI was duplicated or lost")
	}
	f.Service.inbox.externalTriage = func(context.Context, externalTriageInput) ([]externalVerdict, error) {
		return []externalVerdict{{Disposition: "assign", Owner: &fyi}}, nil
	}
	now := post("different", "third")
	if err := f.Service.sweepExternalInbox(t.Context(), now); err == nil || len(f.sent()) != 2 {
		t.Fatalf("invalid triage verdict reached an Agent: %v, %v", err, f.sent())
	}
}

func TestExternalInboxDigestNewWorkAndChatter(t *testing.T) {
	f := newExternalRoutingFixture(t)
	scope := externalPushRef()
	direction := externalTarget{ID: "dir_source", Kind: "direction"}
	todo := externalTarget{ID: "todo_source", Kind: "todo"}
	f.bind(t, scope, direction, w.ExternalPolicy{})
	f.bind(t, scope, todo, w.ExternalPolicy{})
	f.policy(t, scope, w.ExternalPolicy{Mode: new(w.ExternalForwardMode("digest")), DigestIntervalMinutes: new(60),
		ActionRole: new(w.ExternalActionRole("owner"))})
	calls := 0
	f.Service.inbox.externalTriage = func(_ context.Context, input externalTriageInput) ([]externalVerdict, error) {
		calls++
		var out []externalVerdict
		for _, summary := range input.Summaries {
			if strings.Contains(summary, "chatter") {
				out = append(out, externalVerdict{Disposition: "ignore"})
			} else {
				out = append(out, externalVerdict{Disposition: "new"})
			}
		}
		if len(input.Candidates) != 2 || calls == 1 && len(out) != 2 || calls == 2 && len(out) != 1 {
			t.Fatalf("unexpected digest input: %+v", input)
		}
		return out, nil
	}
	now := f.collect(t, w.InboxSource{ID: "push", Things: []connector.InboxThing{
		externalPush("new request", "one", "A new request"), externalPush("chat", "two", "Unrelated chatter"),
	}})
	work, err := f.store.ReadyExternalInboxEvents(t.Context(), now, 10)
	if err != nil || len(work) != 2 {
		t.Fatalf("awaiting digest: %v %v", work, err)
	}
	cutoff := work[0].ReceivedAt.Truncate(time.Hour).Add(time.Hour)
	f.sweep(t, cutoff.Add(-time.Microsecond))
	if calls != 0 {
		t.Fatal("digest triage ran before its interval")
	}
	f.sweep(t, cutoff)
	if calls != 1 || len(f.routingTodos(t)) != 1 {
		t.Fatalf("calls = %d, default new policy created a to-do", calls)
	}
	f.Service.inbox.mu.Lock()
	var ask *InboxItem
	for _, it := range f.Service.inbox.items {
		if it.Suggestion != nil {
			if ask != nil {
				f.Service.inbox.mu.Unlock()
				t.Fatal("chatter also produced a confirmation")
			}
			ask = it
		}
	}
	if ask == nil || ask.nowKey() != NowConfirmTodo {
		f.Service.inbox.mu.Unlock()
		t.Fatal("new work did not produce an Inbox confirmation")
	}
	id, version := ask.ID, ask.Suggestion.Version
	f.Service.inbox.mu.Unlock()
	if _, err := f.Service.actOnSuggestion(t.Context(), id, suggestionReq{Action: suggestConfirm, Version: version}, true); err != nil {
		t.Fatalf("confirm without the Inbox twin: %v", err)
	}

	f.policy(t, scope, w.ExternalPolicy{Mode: new(w.ExternalForwardMode("digest")), DigestIntervalMinutes: new(60),
		ActionRole: new(w.ExternalActionRole("owner")), NewItemPolicy: new(w.ExternalNewItemPolicy("auto_todo"))})
	now = f.collect(t, w.InboxSource{ID: "push", Things: []connector.InboxThing{externalPush("trusted alert", "three", "Action is required")}})
	f.sweep(t, now.Add(time.Hour))
	f.sweep(t, now.Add(2*time.Hour))
	todos := f.routingTodos(t)
	if calls != 2 || len(todos) != 3 || !slices.ContainsFunc(todos, func(t db.TodoRow) bool {
		return t.Title == "Update trusted alert" && t.DirectionID == "dir_source"
	}) || len(f.sent()) > 0 {
		t.Fatalf("opt-in must create exactly one task in the direction, calls = %d, tasks = %+v", calls, todos)
	}
}

func externalCodeSignal(f externalRoutingFixture, t *testing.T, kind string) time.Time {
	t.Helper()
	return f.collect(t, w.InboxSource{ID: "github", Things: []connector.InboxThing{{
		Thread: "example/project#17", Last: kind + ":1", Kind: kind, At: time.Now(),
		URL: "https://github.com/example/project/pull/17", Title: "Code delivery update",
	}}})
}

func TestExternalInboxWorkerFindsAnItemCommittedByAnotherManager(t *testing.T) {
	f := newExternalRoutingFixture(t)
	target := f.todo(t, "todo_delivery", "delivery_agent")
	ref := w.ExternalRef{Provider: "github", Container: externalNode("repository", "example/project"), Item: externalNode("pull_request", "17")}
	f.bind(t, ref, target, externalRealtime())
	next := New(Options{Hub: f.hub, Store: func() Store { return f.store }, Logf: testLogf(t)})
	if err := next.inboxReady(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := externalCodeSignal(f, t, "ci_failed")
	if err := next.sweepExternalInbox(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	f.sweep(t, now)
	if got := f.sent(); !slices.Equal(got, []string{"delivery_agent"}) {
		t.Fatalf("a warm manager must recover a committed Inbox row and deliver it once, got %v", got)
	}
}

func TestExternalInboxDirectionReusesTheSupervisorConversation(t *testing.T) {
	f := newExternalRoutingFixture(t)
	target := externalTarget{Kind: "direction", ID: "dir_source"}
	ref := w.ExternalRef{Provider: "github", Container: externalNode("repository", "example/project"), Item: externalNode("pull_request", "17")}
	f.bind(t, ref, target, externalRealtime())
	f.hub.mu.Lock()
	f.hub.hello.Locale = "zh-Hans"
	f.hub.sessions["server"] = []proto.Session{{SessionID: "dir_source", Assistant: true, Status: proto.StatusWorking}}
	f.hub.mu.Unlock()
	f.sweep(t, externalCodeSignal(f, t, "merge_conflict"))
	queued, ok := f.Service.queuedRelays()
	if !ok || len(queued["dir_source"]) != 1 || queued["dir_source"][0] != "收件箱更新的通知" || len(f.sent()) != 0 || len(f.feed(t, target)) != 1 { // i18n-ignore: expected localized notice
		t.Fatalf("direction update did not append once to its supervisor: %+v", queued)
	}
}

func TestExternalInboxGroupedEventsWithASharedCursor(t *testing.T) {
	f := newExternalRoutingFixture(t)
	todo := f.todo(t, "todo_delivery", "delivery_agent")
	f.bind(t, externalPushRef(), todo, externalRealtime())
	f.Service.inbox.externalTriage = func(context.Context, externalTriageInput) ([]externalVerdict, error) {
		return []externalVerdict{{Disposition: "assign", Owner: &todo}}, nil
	}
	f.collect(t)
	source := w.InboxSource{ID: "push", Group: true}
	batch := externalPush("group", "shared_cursor", "A grouped message")
	batch.Group = &connector.ThingGroup{Batch: "batch", New: []string{"one", "two"}}
	f.Service.writeGroup(t.Context(), source, batch, &groupPlan{events: []plannedEvent{
		{messages: []string{"one"}, title: "First request"},
		{messages: []string{"two"}, title: "Second request"},
	}})
	f.sweep(t, time.Now())
	if got := f.feed(t, todo); len(got) != 2 || len(f.sent()) != 0 {
		t.Fatalf("expected two distinct feed entries for the shared cursor: %+v", got)
	}
}

func TestCommandFilterControlsFirstExternalCapture(t *testing.T) {
	b := newInbox()
	b.externalCapture = true
	now := time.Now()
	for _, tc := range []struct {
		name, done          string
		tier                connector.Tier
		wantOpen, wantEvent bool
	}{
		{"done", connector.DoneRead, connector.TierFYI, false, false},
		{"fyi", "", connector.TierFYI, true, false},
		{"escalate", "", connector.TierAction, true, true},
	} {
		thing := connector.InboxThing{Kind: "command", Thread: tc.name, Last: tc.name, At: now, Done: tc.done, Tier: tc.tier, Why: "Checked"}
		got := b.applyConnector("command", "Updates", []connector.InboxThing{thing}, now)
		if len(got) != 1 || got[0].open() != tc.wantOpen || (len(got[0].externalMoves) > 0) != tc.wantEvent || got[0].Reason != "Checked" {
			t.Fatalf("%s: unexpected first capture: %+v", tc.name, got)
		}
	}
}

func TestExternalSupervisorFirstScreening(t *testing.T) {
	for _, urgent := range []bool{false, true} {
		f := newExternalRoutingFixture(t)
		target := externalTarget{Kind: "direction", ID: "dir_source"}
		policy := externalRealtime()
		policy.DeliveryRoute = new(w.ExternalDeliverySupervisorFirst)
		policy.NewItemPolicy = new(w.ExternalNewItemPolicy("auto_todo"))
		if urgent {
			policy.Mode, policy.DigestIntervalMinutes = new(w.ExternalForwardMode("digest")), new(60)
		}
		f.bind(t, externalPushRef(), target, policy)
		f.hub.mu.Lock()
		f.hub.sessions["server"] = []proto.Session{{SessionID: "dir_source", Assistant: true, Status: proto.StatusWorking}}
		f.hub.mu.Unlock()
		f.Service.inbox.externalTriage = func(context.Context, externalTriageInput) ([]externalVerdict, error) {
			return []externalVerdict{{Disposition: "new"}}, nil
		}
		thing := externalPush("chat", "move", "Please check this")
		thing.Kind = "dm"
		want := "working"
		if urgent {
			thing.Oncall = &connectorwire.OncallSignal{Severity: connectorwire.OncallSeverityP0}
			want = "action"
		}
		now := f.collect(t, w.InboxSource{ID: "push", Things: []connector.InboxThing{thing}})
		id := connectorInboxItemID("push", thing.Thread, thing.Last)
		s := f.Service
		read := func() InboxItem {
			s.inbox.mu.Lock()
			defer s.inbox.mu.Unlock()
			return *s.inbox.items[id]
		}
		s.releaseInboxAgents(t.Context()) // Disabling the Inbox twin must not release a supervisor's review.
		it := read()
		if it.status() != want || it.ExternalReview == nil || it.ExternalReview.SessionID != "" || it.Tier == TierAction && it.Reason == "" {
			t.Fatalf("before dispatch: status=%s review=%+v reason=%q", it.status(), it.ExternalReview, it.Reason)
		}
		if _, _, err := s.recordHandoff(t.Context(), id, handoffReq{Session: &SessionRef{MachineID: "server", SessionID: "sidecar"}}); err == nil {
			t.Fatal("a delivery receipt granted a competing conversation control")
		}
		f.sweep(t, now)
		it = read()
		r := it.ExternalReview
		if it.status() != want || r == nil || r.SessionID != "dir_source" || len(it.Handoffs) != 0 || len(f.routingTodos(t)) != 1 {
			t.Fatalf("urgent=%v status=%q review=%+v handling=%+v todos=%d", urgent, it.status(), r, it.Handling, len(f.routingTodos(t)))
		}
		restarted := New(Options{Hub: f.hub, Store: s.store, Logf: testLogf(t)})
		if err := restarted.sweepExternalInbox(t.Context(), r.DeadlineAt); err != nil {
			t.Fatal(err)
		}
		got := restarted.inbox.items[id]
		if got.status() != "action" || got.Reason == "" || got.ExternalReview != nil || got.ExternalReviewGen <= r.Generation || got.Handling != nil {
			t.Fatalf("timeout did not restore owner attention: %+v", got)
		}
		work := w.ExternalInboxWork{ExternalInboxEvent: w.ExternalInboxEvent{InboxID: w.ExternalInboxItemID(id), Cursor: it.Last, Key: r.EventKey}}
		if turn, err := restarted.registerExternalReview(t.Context(), work, externalDelivery{Session: r.SessionID}); err != nil || turn != "" {
			t.Fatal("retry revived an expired review")
		}
		if _, err := restarted.setInboxDone(t.Context(), id, true, false); err != nil {
			t.Fatal(err)
		}
		// The original manager still holds the live grant in memory.
		if err := s.expireExternalReviews(t.Context(), r.DeadlineAt); err != nil {
			t.Fatal(err)
		}
		raw, err := f.store.LoadExternalInboxItem(t.Context(), w.ExternalInboxItemID(id))
		var persisted InboxItem
		if err != nil || json.Unmarshal(raw, &persisted) != nil || persisted.DoneAt == nil || read().DoneAt == nil {
			t.Fatalf("a stale timeout replaced the other manager's filing: %v", err)
		}
	}
}

func TestCommandFilterConcurrentCollectionWins(t *testing.T) {
	b, now := newInbox(), time.Now()
	thing := connector.InboxThing{Kind: "command", Thread: "source/move", Last: "move", At: now, Tier: connector.TierAction, Why: "Already reviewed"}
	it := b.applyConnector("command", "Updates", []connector.InboxThing{thing}, now)[0]
	thing.Tier, thing.Why = connector.TierFYI, "Stale script decision"
	for _, done := range []string{"", connector.DoneRead} {
		thing.Done = done
		b.applyConnector("command", "Updates", []connector.InboxThing{thing}, now)
		if !it.open() || it.Tier != TierAction || it.Reason != "Already reviewed" {
			t.Fatalf("overwrote existing item: %+v", it)
		}
	}
}

func TestCommandFilterRetainedHistoryAfterRestart(t *testing.T) {
	f := newExternalRoutingFixture(t)
	then := time.Now().UTC().Add(-9 * 24 * time.Hour)
	id := inboxrun.ItemID("probe", "same")
	raw := rawJSON(InboxItem{ID: id, Source: "command", Last: "same", DoneAt: &then, DoneBy: "user", UpdatedAt: then, Reason: "Original decision"})
	if err := f.store.PutInboxItem(t.Context(), id, raw, then, &then); err != nil {
		t.Fatal(err)
	}
	src := inboxrun.CommandSource{ID: "probe", Name: "Probe", Command: "/bin/echo", Args: []string{`{"key":"same","title":"Repeat"}`}, Format: inboxrun.FormatJSONL, TimeoutSeconds: 5, Tags: []inboxrun.Tag{{Key: "repo", Value: "org/repo"}}}
	cfg := inboxrun.Config{Scripts: []inboxrun.Script{{ID: "filter", Path: "/bin/false", Enabled: true, TimeoutSeconds: 5}},
		Rules: []inboxrun.Rule{{ID: "rule", Source: "command", Tag: "repo", Value: "org/repo", ScriptID: "filter"}}}
	inboxrun.NewRunner(inboxRunHost{f.Service}).RunSource(t.Context(), cfg, src)
	log, err := inboxrun.LoadAudit(t.Context(), f.store)
	if err != nil || len(log.Entries) != 1 || !log.Entries[0].OK || log.Entries[0].Kind != "source_run" {
		t.Fatalf("history reran the filter: %+v, %v", log, err)
	}
	saved, err := f.store.LoadExternalInboxItem(t.Context(), w.ExternalInboxItemID(id))
	if _, present := f.Service.InboxItemJSON(t.Context(), id); err != nil || present || string(raw) != string(saved) {
		t.Fatalf("history republished or changed: present=%v err=%v", present, err)
	}
}

func TestExternalReviewMirrorDoesNotTimeOut(t *testing.T) {
	f := newExternalRoutingFixture(t)
	policy := externalRealtime()
	policy.DeliveryRoute = new(w.ExternalDeliverySupervisorFirst)
	move := connector.InboxThing{Thread: "example/repo#17", Last: "comment:1", URL: "https://github.com/example/repo/pull/17", Title: "Review", Preview: "Review feedback", At: time.Now()}
	ref := w.ExternalRef{Provider: "github", Container: externalNode("repository", "example/repo"), Item: externalNode("pull_request", "17")}
	f.bind(t, ref, externalTarget{Kind: "direction", ID: "dir_source"}, policy)
	f.collect(t, w.InboxSource{ID: "github", Things: []connector.InboxThing{move}})
	f.collect(t, w.InboxSource{ID: "mirror", Via: "github", Things: []connector.InboxThing{move}})
	id := connectorInboxItemID("mirror", move.Thread, move.Last)
	b := &f.Service.inbox
	b.mu.Lock()
	original, duplicate := b.items[connectorInboxItemID("github", move.Thread, move.Last)].ExternalReview, *b.items[id]
	b.mu.Unlock()
	if original == nil || duplicate.ExternalReview != nil || duplicate.Handling != nil {
		t.Fatalf("primary=%+v duplicate=%+v", original, duplicate.ExternalReview)
	}
	restarted := New(Options{Hub: f.hub, Store: f.Service.store, Logf: testLogf(t)})
	if err := restarted.sweepExternalInbox(t.Context(), original.DeadlineAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := restarted.inbox.items[id]; got.ExternalReview != nil || got.Handling != nil || got.Tier == TierAction {
		t.Fatalf("mirror escalated after restart: %+v", got)
	}
}
