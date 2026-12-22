package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/apns"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestDeliverNotifyNoDevice(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*Hub)
	}{
		{"no pusher", func(h *Hub) { h.push = nil }},
		{"no registration", func(*Hub) {}},
		{"token without transport", func(h *Hub) {
			h.push.register(Device{DeviceID: "phone", APNSToken: "test-token"})
		}},
		{"direct without token", func(h *Hub) {
			h.push.direct = &apns.Client{}
			h.push.register(Device{DeviceID: "phone"})
		}},
		{"relay without key", func(h *Hub) {
			h.push.register(Device{DeviceID: "phone", RelayURL: "https://relay.example.com", RelayGrant: "test-grant"})
		}},
		{"preferences without transport", func(h *Hub) {
			if err := h.push.setPrefs("phone", NotifyPrefs{Input: false}); err != nil {
				t.Fatal(err)
			}
		}},
		{"client without notify capability", func(h *Hub) {
			addTestClient(h, &client{out: make(chan []byte, 1)})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHub(t)
			disablePushGradingForTest(t, h.push)
			tc.setup(h)
			got, err := h.deliverNotify(notifyRequest{Title: "Build finished", Level: levelActive}, "", "", "")
			if err != nil || got.Sent || got.Reason != "no_device" {
				t.Fatalf("notify = %v, %v; want not sent with no_device", got, err)
			}
		})
	}
}

func TestDeliverNotifyFiltered(t *testing.T) {
	for _, transport := range []string{"apns", "websocket", "both"} {
		for _, tc := range []struct {
			name    string
			prefs   NotifyPrefs
			desktop bool
		}{
			{name: "needs you off", prefs: NotifyPrefs{Input: false}},
			{name: "manager muted", prefs: NotifyPrefs{Input: true, MutedManagers: []string{"manager-example"}}},
			{name: "phone muted", prefs: NotifyPrefs{Input: true, MuteWhileDesktop: true}, desktop: true},
		} {
			t.Run(transport+"/"+tc.name, func(t *testing.T) {
				h, f := testLive(t)
				disablePushGradingForTest(t, h.push)
				if transport == "websocket" {
					h.push.direct = nil
				}
				if transport != "apns" {
					c := &client{device: "phone", out: make(chan []byte, 1), meta: clientMeta{features: map[string]bool{"ws_notify": true}}}
					addTestClient(h, c)
				}
				if tc.desktop {
					addTestClient(h, &client{desktop: true})
				}
				h.push.desktopOnline = h.desktopOnline
				if err := h.push.setPrefs("phone", tc.prefs); err != nil {
					t.Fatal(err)
				}
				got, err := h.deliverNotify(notifyRequest{Title: "Build finished", Level: levelActive}, "", "", "manager-example")
				if err != nil || got.Sent || got.Reason != "filtered" {
					t.Fatalf("notify = %v, %v; want not sent with filtered", got, err)
				}
				for c := range h.clients {
					if len(c.out) != 0 {
						t.Fatal("filtered notification reached a WebSocket")
					}
				}
				if calls := f.calls(t, 0); len(calls) != 0 {
					t.Fatalf("filtered notification reached APNs: %v", calls)
				}
			})
		}
	}
}

func TestDeliverNotifyEitherChannel(t *testing.T) {
	for _, tc := range []struct {
		name string
		push bool
		ws   bool
	}{
		{"push selected and websocket filtered", true, false},
		{"websocket selected and push filtered", false, true},
		{"both selected", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := testLive(t)
			disablePushGradingForTest(t, h.push)
			c := &client{device: "android", out: make(chan []byte, 1), meta: clientMeta{features: map[string]bool{"ws_notify": true}}}
			addTestClient(h, c)
			for id, input := range map[string]bool{"phone": tc.push, "android": tc.ws} {
				if err := h.push.setPrefs(id, NotifyPrefs{Input: input}); err != nil {
					t.Fatal(err)
				}
			}
			got, err := h.deliverNotify(notifyRequest{Title: "Build finished", Level: levelActive}, "", "", "")
			if err != nil || !got.Sent || got.Reason != "" {
				t.Fatalf("notify = %v, %v; want sent", got, err)
			}
			if tc.push {
				f.calls(t, 1)
			}
			if (len(c.out) == 1) != tc.ws {
				t.Fatalf("WebSocket notifications = %d, wanted notification: %v", len(c.out), tc.ws)
			}
		})
	}
}

func TestDeliverNotifyOpenDesktopFiltered(t *testing.T) {
	h, f := testLive(t)
	disablePushGradingForTest(t, h.push)
	h.push.register(Device{DeviceID: "phone", Kind: kindMac, APNSToken: "devtok", Topic: "app.example"})
	addTestClient(h, &client{desktop: true, pushDevice: "phone"})
	h.push.desktopOpen = h.desktopOpen
	if err := h.push.setPrefs("phone", NotifyPrefs{Input: true}); err != nil {
		t.Fatal(err)
	}
	got, err := h.deliverNotify(notifyRequest{Title: "Build finished", Level: levelActive}, "", "", "")
	if err != nil || got.Sent || got.Reason != "filtered" {
		t.Fatalf("open desktop = %v, %v; want not sent with filtered", got, err)
	}
	if calls := f.calls(t, 0); len(calls) != 0 {
		t.Fatalf("open desktop received an APNs alert: %v", calls)
	}
}

func TestNotifyPushRecipientCounts(t *testing.T) {
	build := func(i18n.Lang) map[string]any {
		return notifyPayload(notifyRequest{Title: "Build finished", Level: levelActive}, "", "")
	}
	var absent *Pusher
	if selected, reachable := absent.sendFrom("", build, "", nil, quietNone, nil); selected != 0 || reachable != 0 {
		t.Fatalf("nil pusher counts = %d, %d", selected, reachable)
	}
	for _, transport := range []string{"apns", "relay"} {
		t.Run(transport, func(t *testing.T) {
			var h *Hub
			var wait func()
			if transport == "apns" {
				var f *fakeAPNs
				h, f = testLive(t)
				wait = func() { f.calls(t, 1) }
			} else {
				var f *relayAPNs
				h, f, _ = relayHub(t)
				wait = func() { f.wait(t, 1) }
			}
			disablePushGradingForTest(t, h.push)
			// Preferences alone do not make a device reachable on either push transport.
			if err := h.push.setPrefs("unregistered", NotifyPrefs{Input: true}); err != nil {
				t.Fatal(err)
			}
			selected, reachable := h.push.sendFrom("", build, "", pushWants{Kind: "input"}.fn(), quietNone, nil)
			if selected != 1 || reachable != 1 {
				t.Fatalf("push counts = %d, %d; want 1, 1", selected, reachable)
			}
			wait()
			if err := h.push.setPrefs("phone", NotifyPrefs{Input: false}); err != nil {
				t.Fatal(err)
			}
			selected, reachable = h.push.sendFrom("", build, "", pushWants{Kind: "input"}.fn(), quietNone, nil)
			if selected != 0 || reachable != 1 {
				t.Fatalf("filtered push counts = %d, %d; want 0, 1", selected, reachable)
			}
		})
	}
}

func TestNotifyWSRecipientCounts(t *testing.T) {
	h := newTestHub(t)
	for _, id := range []string{"selected", "filtered", "legacy"} {
		c := &client{device: id, out: make(chan []byte, 1), meta: clientMeta{features: map[string]bool{"ws_notify": id != "legacy"}}}
		addTestClient(h, c)
		if err := h.push.setPrefs(id, NotifyPrefs{Input: id != "filtered"}); err != nil {
			t.Fatal(err)
		}
	}
	build := func(i18n.Lang) map[string]any {
		return notifyPayload(notifyRequest{Title: "Build finished", Level: levelActive}, "", "")
	}
	reach := h.notifyWSFrom("", kindAlert, build, pushWants{Kind: "input"}.fn(), quietNone)
	if reach.selected != 1 || reach.reachable != 2 {
		t.Fatalf("WebSocket counts = %d, %d; want 1, 2", reach.selected, reach.reachable)
	}
	for c := range h.clients {
		select {
		case raw := <-c.out:
			var msg map[string]any
			if err := json.Unmarshal(raw, &msg); err != nil || c.device != "selected" || msg["kind"] != kindAlert {
				t.Fatalf("WebSocket recipient %s got %s (%v)", c.device, raw, err)
			}
		default:
			if c.device == "selected" {
				t.Fatal("selected WebSocket got no notification")
			}
		}
	}
}

// An extension's id replaces only that extension's earlier alert, on the push and the WebSocket alike: the same id
// from another extension, from the same extension of another manager, or from a user's credential goes out under an
// id of its own, and no caller's own id can be the extension's. A user's id goes out as it came.
func TestDeliverNotifyExtensionIDIsTheExtensions(t *testing.T) {
	h, f := testLive(t)
	disablePushGradingForTest(t, h.push)
	c := &client{device: "android", out: make(chan []byte, 1), meta: clientMeta{features: map[string]bool{"ws_notify": true}}}
	addTestClient(h, c)
	for _, id := range []string{"phone", "android"} {
		if err := h.push.setPrefs(id, NotifyPrefs{Input: true}); err != nil {
			t.Fatal(err)
		}
	}
	sent := 0
	send := func(extID, manager, id string) (push, ws string) {
		t.Helper()
		got, err := h.deliverNotify(notifyRequest{Title: "Build finished", Level: levelActive, ID: extwire.NotifyCollapseID(id)}, "", extID, manager)
		if err != nil || !got.Sent {
			t.Fatalf("notify from %q of %q: %v, %v", extID, manager, got, err)
		}
		sent++
		var m map[string]any
		if err := json.Unmarshal(<-c.out, &m); err != nil {
			t.Fatal(err)
		}
		ws, _ = m["id"].(string)
		return f.calls(t, sent)[sent-1].Collapse, ws
	}
	push, ws := send("gateway", "manager-a", "progress")
	if !strings.HasPrefix(ws, "ext:") || len(ws) <= notifyIDMost || push != extensionCollapse+ws[len("ext:"):len("ext:")+32] {
		t.Fatalf("an extension's id: push %q, WebSocket %q", push, ws)
	}
	if againPush, againWS := send("gateway", "manager-a", "progress"); againPush != push || againWS != ws {
		t.Fatalf("the same id again: push %q, WebSocket %q; want %q, %q", againPush, againWS, push, ws)
	}
	for _, other := range [][2]string{{"other", "manager-a"}, {"gateway", "manager-b"}} {
		if otherPush, otherWS := send(other[0], other[1], "progress"); otherPush == push || otherWS == ws {
			t.Fatalf("%s of %s: push %q, WebSocket %q, the same as gateway of manager-a's", other[0], other[1], otherPush, otherWS)
		}
	}
	if userPush, userWS := send("", "manager-a", "progress"); userPush != notifyCollapse+"progress" || userWS != "progress" {
		t.Fatalf("a user's id: push %q, WebSocket %q, want it as it came", userPush, userWS)
	}
	if nonePush, noneWS := send("gateway", "manager-a", ""); !strings.HasPrefix(nonePush, "p_") || noneWS != "" {
		t.Fatalf("an extension's alert without an id: push %q, WebSocket %q", nonePush, noneWS)
	}
	idOf := func(manager, extension, id string) string {
		ws, _ := extensionNotifyIDs(manager, extension, id)
		return ws
	}
	if idOf("ab", "c", "d") == idOf("a", "bc", "d") || idOf("a", "b", "cd") == idOf("a", "bc", "d") {
		t.Fatal("the manager, the extension and the id are not kept apart")
	}
}

// notify_user over the real hub stack (#8138): the hub's HTTP and WebSocket, the assistant manager over the bus with
// its state in Postgres, a fake node for the assistant's machine. With no device that takes notifications the tool
// says the user was not alerted, and the north star does not count it as an interruption; with an app connected it
// says it was sent to that device, and that one counts.
func TestNotifyUserSaysWhetherADeviceGotItOverTheBus(t *testing.T) {
	h, srv, _ := newBusHub(t)
	store := managerDB(t, h)
	ctx := context.Background()
	keys := []string{"assistant", "assistant.tasks", "assistant.routines", "assistant.followups", "assistant.runs"}
	clear := func() {
		for _, k := range keys {
			_ = store.PutSetting(context.Background(), k, nil)
		}
	}
	clear()
	t.Cleanup(clear)
	n := newAssistantNode(t, h)
	n.m.info.Home = "/home/me"
	editSessions(n.m, func([]proto.Session) []proto.Session {
		return []proto.Session{{SessionID: "main-1", Cwd: convDir, Title: "Main", UpdatedAt: time.Now().UTC()}}
	})
	n.known["main-1"] = true
	if err := store.PutSetting(ctx, "assistant", assistant.Settings{MachineID: "server", Main: "main-1", Timezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	dialAssistant(t, h, srv.URL, false)

	do := func(path string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Header = http.Header{"Authorization": {"Bearer " + h.cfg.Token}, "X-Persona-Client-Protocol": {"2"}, "X-Persona-Min-Hub-Protocol": {"1"}}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b
	}
	type reading struct {
		notify int
		missed map[string]int
	}
	// The day's readout (shared database: the test reads what it added, not the totals).
	northStar := func() reading {
		t.Helper()
		code, body := do("/api/v1/assistant/north-star?tz=UTC")
		if code != http.StatusOK {
			t.Fatalf("north-star: %d %s", code, body)
		}
		var ns assistant.NorthStar
		if err := json.Unmarshal(body, &ns); err != nil {
			t.Fatal(err)
		}
		r := reading{missed: ns.Interruptions.Excluded.NotifyMissed}
		if c := ns.Interruptions.Categories["notify_user"]; c != nil {
			r.notify = c.Count
		}
		return r
	}
	notify := func(title string) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"title": title, "body": "The report is ready.", "push_level": "P0"})
		params, _ := json.Marshal(map[string]any{"name": "notify_user", "args": json.RawMessage(raw), "session_id": "main-1", "assistant": true})
		res, err := nodeAsks(ctx, n.m, "mcp.call", params)
		if err != nil {
			t.Fatal(err)
		}
		r := res.(proto.ToolResult)
		if r.IsError {
			t.Fatalf("notify_user: %+v", r)
		}
		return textOf(r)
	}
	inAnyLanguage := func(key string, args ...i18n.Args) []string {
		var out []string
		for _, l := range []i18n.Lang{"en", "zh-Hans", "ja"} {
			out = append(out, i18n.T(l, key, args...))
		}
		return out
	}

	before := northStar()

	// No phone, computer or browser: not "Notification sent.", and the model is told the user was not alerted.
	got := notify("Nobody gets this")
	if want := inAnyLanguage("assistant-notify.no_device_notice"); !slices.Contains(want, got) {
		t.Fatalf("with no device notify_user said %q, want one of %q", got, want)
	}

	// An app that takes notify events: it gets it, and the tool says one device did.
	app := dialTestApp(t, h, srv)
	app.wait(t, "the client hello acknowledgment", func(m map[string]any) bool {
		return m["type"] == "client_hello_ack"
	})
	got = notify("The app gets this")
	if want := inAnyLanguage("assistant-notify.sent_notice", i18n.Args{"count": 1}); !slices.Contains(want, got) {
		t.Fatalf("with an app notify_user said %q, want one of %q", got, want)
	}
	app.wait(t, "the push", func(m map[string]any) bool {
		return m["type"] == "notify" && m["title"] == "The app gets this"
	})

	// The north star counts only the one a device took; the other is listed apart, as no device.
	var after reading
	eventually(t, 10*time.Second, "the north star reading both", func() bool {
		after = northStar()
		return after.notify-before.notify >= 1 && after.missed["no_device"]-before.missed["no_device"] >= 1
	})
	if d := after.notify - before.notify; d != 1 {
		t.Fatalf("interruptions from notify_user grew by %d, want 1 (only the delivered one)", d)
	}
	if d := after.missed["no_device"] - before.missed["no_device"]; d != 1 {
		t.Fatalf("notify_missed no_device grew by %d, want 1 (%v → %v)", d, before.missed, after.missed)
	}
}
