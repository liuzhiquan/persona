package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestNotifyOccurrencePostgres(t *testing.T) {
	h := newTestHub(t)
	h.store = testDB(t)
	disablePushGradingForTest(t, h.push)
	setGradingClock(h, time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC))
	phone := &client{role: roleFull, device: "phone", out: make(chan []byte, 12), meta: clientMeta{features: map[string]bool{"ws_notify": true}}}
	addTestClient(h, phone)
	defer removeTestClient(h, phone)
	api := http.NewServeMux()
	h.notifyRoutes(api)
	owner := principal{Role: roleExtension, Manager: assistantwire.AssistantID, Extension: "cat-ext", notifyInstallation: randomToken()}
	post := func(body string, want int) wire.NotifyResult {
		t.Helper()
		recorder := httptest.NewRecorder()
		ctx := context.WithValue(t.Context(), principalKey{}, owner)
		api.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, "POST", "/api/v1/notify", strings.NewReader(body)))
		if recorder.Code != want {
			t.Fatalf("%s: %d %s", body, recorder.Code, recorder.Body)
		}
		var result wire.NotifyResult
		requireNoError(t, json.Unmarshal(recorder.Body.Bytes(), &result))
		return result
	}
	const body = `{"title":"Ready","id":"current","occurrence_key":"ready:2026-W53","destination":{"review":"2026-W53"}}`
	for _, field := range []string{`"link":"/reviews/2026-W53"`, `"destination":"https://example.com"`, `"destination":{"url":"/other"}`,
		`"destination":{"review":"2026-W53","link":"/other"}`, `"destination":{"review":"2026-W53"},"route":"/other"`, `"occurrence_key":"../path"`} {
		post(`{"title":"Alert",`+field+`}`, 400)
	}
	for _, week := range []string{"../other", "2026-W53/..", "2026-W53%2F", "2026-W53?next=/", "2025-W53", "2026-W00", "0000-W01", "2026-w01"} {
		post(strings.ReplaceAll(body, "2026-W53", week), 400)
	}
	installation := owner.notifyInstallation
	owner.notifyInstallation = ""
	post(body, 403)
	owner.notifyInstallation = installation
	requireNoError(t, h.push.setPrefs("phone", NotifyPrefs{Input: true, Quiet: QuietHours{Enabled: true, Start: "22:00", End: "07:00", TZ: "UTC"}}))
	if !post(body, 200).Sent || !post(body, 200).Duplicate || len(phone.out) != 1 {
		t.Fatalf("expected one accepted event, got %d", len(phone.out))
	}
	var message struct {
		Link  string `json:"link"`
		Quiet bool   `json:"quiet"`
		ID    string `json:"id"`
	}
	requireNoError(t, json.Unmarshal(<-phone.out, &message))
	id, _ := extensionNotifyIDs(owner.Manager, owner.Extension, "current")
	if message.Link != "/reviews/2026-W53" || !message.Quiet || message.ID != id {
		t.Fatalf("projected alert: %+v", message)
	}
	h.store = testDB(t)
	if !post(body, 200).Duplicate {
		t.Fatal("lost acceptance after reconnect")
	}
	owner.notifyInstallation = randomToken()
	if !post(body, 200).Sent || !post(strings.Replace(body, "ready:", "time:", 1), 200).Sent || len(phone.out) != 2 {
		t.Fatal("a different installation or occurrence was deduplicated by collapse ID")
	}
	requireNoError(t, h.push.setPrefs("phone", NotifyPrefs{Input: false}))
	moveGradingClock(h, h.push.now().Add(pushburst.DefaultWindow)) // three went out: a fourth would hit the subject cap
	if got := post(strings.Replace(body, "ready:", "remind:", 1), 200); got.Reason != "filtered" {
		t.Fatalf("preference bypass: %+v", got)
	}
	h.keepExtReport(owner.Manager, catReport(cat("reminders", "P2", false)))
	muted := strings.Replace(body, `"id":`, `"category":"reminders","id":`, 1)
	muted = strings.Replace(muted, "ready:", "missed:", 1)
	if got := post(muted, 200); got.Reason != "muted" || len(phone.out) != 2 {
		t.Fatalf("category mute bypass: %+v", got)
	}
}

func TestNotifyRoutePayloadAndBudget(t *testing.T) {
	h := newTestHub(t)
	api := http.NewServeMux()
	h.notifyRoutes(api)
	disablePushGradingForTest(t, h.push)
	c := &client{role: roleFull, out: make(chan []byte, 4), meta: clientMeta{features: map[string]bool{"ws_notify": true}}}
	addTestClient(h, c)
	defer removeTestClient(h, c)
	post := func(p principal, in notifyRequest) int {
		t.Helper()
		raw, err := json.Marshal(in)
		requireNoError(t, err)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(string(raw)))
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
		return w.Code
	}
	const route = "/reports/today"
	for _, p := range []principal{{Role: roleFull}, {Role: roleExtension, Extension: "reports"}} {
		in := notifyRequest{Title: "Report ready", Route: route}
		requireEqual(t, notifyPayload(in, "", extensionOf(p))["route"], route, "APNs route")
		requireEqual(t, post(p, in), http.StatusOK, "accepted notification route")
		var event map[string]any
		requireNoError(t, json.Unmarshal(receiveWithin(t, c.out, time.Second, "no route event"), &event))
		requireEqual(t, event["route"], route, "WebSocket route")
	}
	p := principal{Role: roleExtension, Extension: "reports"}
	in := notifyRequest{Title: "Report ready", Body: strings.Repeat("x", 970) + strings.Repeat("&", 30), State: extwire.NotifyActionState(strings.Repeat("x", 2000))}
	requireEqual(t, post(p, in), http.StatusOK, "payload without route fits")
	in.Route = "/" + strings.Repeat("a", 255)
	requireEqual(t, post(p, in), http.StatusBadRequest, "route counts toward payload budget")
}

func TestNotifyAPI(t *testing.T) {
	h := newTestHub(t)
	disablePushGradingForTest(t, h.push)
	c := &client{device: "phone-1", out: make(chan []byte, 8)}
	addTestClient(h, c)
	h.onClientMessage(context.Background(), c, []byte(`{"type":"client_hello","features":["ws_notify"]}`))
	<-c.out // client_hello_ack
	h.mutes = &Pins{Spaces: []string{}, Sessions: []string{"m1/muted"}}
	srv := httptest.NewServer(h.routes())
	defer srv.Close()
	post := func(token, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1/notify", strings.NewReader(body))
		req.Header = http.Header{"Authorization": {"Bearer " + token}, "X-Persona-Client-Protocol": {"2"}, "X-Persona-Min-Hub-Protocol": {"1"}}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	next := func() map[string]any {
		t.Helper()
		select {
		case raw := <-c.out:
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			return m
		default:
			return nil
		}
	}

	if code, _ := post("wrong", `{"title":"t"}`); code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", code)
	}
	if code, _ := post(h.cfg.Token, `{"title":"t","level":"critical"}`); code != http.StatusBadRequest {
		t.Fatalf("bad level: %d", code)
	}

	// Non-extension caller cannot supply actions, ui, or state.
	if code, out := post(h.cfg.Token, `{"title":"t","actions":[{"id":"1","title":"btn"}]}`); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "extension") {
		t.Fatalf("non-extension actions allowed: %d %v", code, out)
	}
	if code, out := post(h.cfg.Token, `{"title":"t","ui":"usage"}`); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "extension") {
		t.Fatalf("non-extension ui allowed: %d %v", code, out)
	}
	if code, out := post(h.cfg.Token, `{"title":"t","state":"foo"}`); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "extension") {
		t.Fatalf("non-extension state allowed: %d %v", code, out)
	}

	code, out := post(h.cfg.Token, `{"title":"会话卡住了","body":"API 错误已 30 分钟","machine_id":"m1","session_id":"s1","level":"time-sensitive"}`)
	if code != 200 || out["sent"] != true {
		t.Fatalf("send: %d %v", code, out)
	}
	m := next()
	if m == nil || m["type"] != "notify" || m["kind"] != kindAlert || m["session_id"] != "s1" || m["title"] != "会话卡住了" {
		t.Fatalf("ws notify: %v", m)
	}
	// Without a session the ids are empty strings, never null.
	if code, _ := post(h.cfg.Token, `{"title":"只是告诉你","route":"/reports"}`); code != 200 {
		t.Fatalf("send: %d", code)
	}
	if m := next(); m == nil || m["machine_id"] != "" || m["session_id"] != "" || m["route"] != "/reports" {
		t.Fatalf("ws notify without a session: %v", m)
	}
	// The caller's id rides along, so Android replaces the earlier alert as APNs does (#5614); none without one.
	if code, _ := post(h.cfg.Token, `{"title":"进度 50%","id":"progress-1"}`); code != 200 {
		t.Fatalf("send: %d", code)
	}
	if m := next(); m == nil || m["id"] != "progress-1" {
		t.Fatalf("ws notify id: %v", m)
	}
	if code, _ := post(h.cfg.Token, `{"title":"t"}`); code != 200 {
		t.Fatalf("send: %d", code)
	}
	if m := next(); m == nil || m["id"] != nil || m["route"] != nil {
		t.Fatalf("ws notify id without one: %v", m)
	}
	// Too big for APNs once encoded (escapes count): refused instead of reported as sent.
	if code, _ := post(h.cfg.Token, `{"title":"t","body":"`+strings.Repeat(`\u0001`, notifyBodyMost)+`"}`); code != http.StatusBadRequest {
		t.Fatalf("oversized: %d", code)
	}
	if code, _ := post(h.cfg.Token, `{"title":"t","machine_id":"m1","session_id":"`+strings.Repeat("s", notifyRefMost+1)+`"}`); code != http.StatusBadRequest {
		t.Fatalf("long session id: %d", code)
	}

	// Extension with notify scope calling notify with actions / ui / state:
	extTok := extTokensOf(t, h).issue("example-gateway", "Example Gateway", []string{extension.ScopeNotify})
	code, out = post(extTok, `{"title":"Example 网关面板","body":"今天的预算用了 90%","ui":"usage","state":"range=1d","route":"/usage?range=1d","actions":[{"id":"raise","title":"预算加 ¥10"},{"id":"note","title":"回复","input":{"placeholder":"说点什么"}},{"id":"stop","title":"停用这个 Key","role":"destructive","foreground":true}]}`)
	if code != 200 || out["sent"] != true {
		t.Fatalf("extension send: %d %v", code, out)
	}
	m = next()
	if m == nil || m["type"] != "notify" || m["title"] != "Example 网关面板" || m["route"] != "/usage?range=1d" {
		t.Fatalf("ws notify from extension: %v", m)
	}
	en, ok := m["extension_notification"].(map[string]any)
	if !ok || en["extension"] != "example-gateway" || en["ui"] != "usage" || en["state"] != "range=1d" {
		t.Fatalf("ws notify extension_notification: %v", en)
	}
	rawActions, ok := en["actions"].([]any)
	if !ok || len(rawActions) != 3 {
		t.Fatalf("ws notify actions: %v", rawActions)
	}

	// Extension without notify scope cannot call notify.
	badExtTok := extTokensOf(t, h).issue("other-extension", "Other", []string{extension.ScopeMachinesRead})
	if code, _ := post(badExtTok, `{"title":"t"}`); code != http.StatusForbidden {
		t.Fatalf("extension without notify scope: %d", code)
	}

	// A muted session: nothing goes out, and the caller is told why.
	code, out = post(h.cfg.Token, `{"title":"t","machine_id":"m1","session_id":"muted"}`)
	if code != 200 || out["sent"] != false || out["reason"] != "muted" {
		t.Fatalf("muted: %d %v", code, out)
	}
	if m := next(); m != nil {
		t.Fatalf("muted session notified: %v", m)
	}

	// A device that turned "Needs you" off gets none.
	if err := h.push.setPrefs("phone-1", NotifyPrefs{Input: false, Done: DoneLong}); err != nil {
		t.Fatal(err)
	}
	if code, out := post(h.cfg.Token, `{"title":"t"}`); code != 200 || out["sent"] != false || out["reason"] != "filtered" {
		t.Fatalf("input off: %d %v", code, out)
	}
	if m := next(); m != nil {
		t.Fatalf("input off but notified: %v", m)
	}
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	if code, out := post(extTok, `{"title":"Build finished"}`); code != 200 || out["sent"] != false || out["reason"] != "no_device" {
		t.Fatalf("extension without a recipient: %d %v", code, out)
	}
}

// An answer-only credential (the watch) cannot send notifications.
func TestNotifyNotForAnswerOnly(t *testing.T) {
	if allowed(principal{Role: roleAnswer}, http.MethodPost, "/api/v1/notify") {
		t.Fatal("answer-only credential may notify")
	}
}

// Through APNs: the level and the prefixed collapse id reach the push; "Phone Muted" holds it while a desktop is online.
func TestNotifyAPNs(t *testing.T) {
	h, f := macHub(t)
	disablePushGradingForTest(t, h.push)
	// Ordinary alerts do not use the Live Activity-only store from testLive.
	// Leave API authentication on this fixture's original in-memory path.
	h.store = nil
	srv := httptest.NewServer(h.routes())
	defer srv.Close()
	post := func(token, body string) {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1/notify", strings.NewReader(body))
		req.Header = http.Header{"Authorization": {"Bearer " + token}, "X-Persona-Client-Protocol": {"2"}, "X-Persona-Min-Hub-Protocol": {"1"}}
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("notify: %v %v", err, resp)
		}
		resp.Body.Close()
	}
	post(h.cfg.Token, `{"title":"卡住了","body":"b","machine_id":"m1","session_id":"s1","level":"time-sensitive","id":"alert-1","route":"/reports"}`)
	calls := f.calls(t, 2) // the phone and the Mac
	for _, c := range calls {
		var body map[string]any
		_ = json.Unmarshal(c.Body, &body)
		aps := body["aps"].(map[string]any)
		if c.Type != "alert" || aps["interruption-level"] != levelTimeSensitive || aps["thread-id"] != "s1" || body["route"] != "/reports" {
			t.Fatalf("push %s: %s", c.Token, c.Body)
		}
		if _, ok := aps["mutable-content"]; ok {
			t.Fatalf("ordinary alert invokes the service extension: %v", aps)
		}
	}
	for _, c := range calls {
		if c.Collapse != notifyCollapse+"alert-1" {
			t.Fatalf("collapse id %q", c.Collapse)
		}
	}

	// Extension notification carries aps.category, thread-id, and extension_notification:
	extTok := extTokensOf(t, h).issue("example-gateway", "Example Gateway", []string{extension.ScopeNotify})
	beforeExt := len(f.calls(t, 2))
	post(extTok, `{"title":"预算超了","body":"90%","ui":"usage","state":"range=1d","route":"/usage","actions":[{"id":"raise","title":"加预算"},{"id":"stop","title":"停用","role":"destructive"}]}`)
	callsExt := f.calls(t, beforeExt+2)[beforeExt:]
	for _, c := range callsExt {
		var body map[string]any
		_ = json.Unmarshal(c.Body, &body)
		aps := body["aps"].(map[string]any)
		if aps["thread-id"] != "extension.example-gateway" || body["route"] != "/usage" {
			t.Fatalf("apns extension payload: %s", c.Body)
		}
		cat, ok := aps["category"].(string)
		if !ok || !strings.HasPrefix(cat, "ext.example-gateway.") || len(cat) != len("ext.example-gateway.")+8 {
			t.Fatalf("apns category: %v", cat)
		}
		if aps["mutable-content"] != 1.0 {
			t.Fatalf("direct APNs cannot register first-notification buttons: %v", aps)
		}
		en, ok := body["extension_notification"].(map[string]any)
		if !ok || en["extension"] != "example-gateway" || en["ui"] != "usage" {
			t.Fatalf("apns extension_notification: %v", en)
		}
	}

	// Extension metadata without buttons does not invoke the service extension.
	beforePlain := len(f.calls(t, beforeExt+2))
	post(extTok, `{"title":"预算状态","ui":"usage","state":"range=1d"}`)
	for _, c := range f.calls(t, beforePlain+2)[beforePlain:] {
		var body map[string]any
		_ = json.Unmarshal(c.Body, &body)
		aps := body["aps"].(map[string]any)
		if _, ok := aps["mutable-content"]; ok {
			t.Fatalf("extension without buttons invokes the service extension: %v", aps)
		}
		if _, ok := aps["category"]; ok {
			t.Fatalf("extension without buttons has a dynamic category: %v", aps)
		}
	}

	// An extension's id goes out as its own, its manager's and its id's: the same one again replaces it.
	beforeID := len(f.calls(t, beforePlain+2))
	post(extTok, `{"title":"预算 50%","id":"budget"}`)
	post(extTok, `{"title":"预算 90%","id":"budget"}`)
	var collapses []string
	for _, c := range f.calls(t, beforeID+4)[beforeID:] {
		collapses = append(collapses, c.Collapse)
	}
	_, want := extensionNotifyIDs(assistantwire.AssistantID, "example-gateway", "budget")
	for _, c := range collapses {
		if c != want {
			t.Fatalf("an extension's collapse ids: %q", collapses)
		}
	}

	// "Phone Muted" with the Mac app connected: the phone gets nothing.
	if err := h.push.setPrefs("phone", NotifyPrefs{Input: true, Done: DoneLong, MuteWhileDesktop: true}); err != nil {
		t.Fatal(err)
	}
	h.push.desktopOnline = func() bool { return true }
	before := len(f.calls(t, beforeID+4))
	post(h.cfg.Token, `{"title":"t"}`)
	time.Sleep(200 * time.Millisecond)
	for _, c := range f.calls(t, before)[before:] {
		if c.Token == "devtok" {
			t.Fatalf("muted phone got a push: %s", c.Body)
		}
	}
}

// A node's `personad notify` (the hub's "notify" request) goes out like one through the HTTP API, as that machine's, with the
// same muting and the same preferences; it cannot carry an extension's actions.
func TestNodeScriptNotify(t *testing.T) {
	h := newTestHub(t)
	disablePushGradingForTest(t, h.push)
	c := &client{device: "phone-1", out: make(chan []byte, 8)}
	addTestClient(h, c)
	h.onClientMessage(context.Background(), c, []byte(`{"type":"client_hello","features":["ws_notify"]}`))
	<-c.out // client_hello_ack
	h.mutes = &Pins{Spaces: []string{}, Sessions: []string{"box1/muted"}}
	m := &Machine{hub: h, cfg: MachineConfig{ID: "box1", Name: "Studio"}}
	call := func(params string) (wire.NotifyResult, error) {
		t.Helper()
		out, err := m.onRequest(context.Background(), "notify", json.RawMessage(params))
		if err != nil {
			return wire.NotifyResult{}, err
		}
		return out.(wire.NotifyResult), nil
	}
	next := func() map[string]any {
		t.Helper()
		select {
		case raw := <-c.out:
			var msg map[string]any
			_ = json.Unmarshal(raw, &msg)
			return msg
		default:
			return nil
		}
	}

	out, err := call(`{"title":"⚠️ Tests failed","body":"3 failed","level":"time-sensitive","silent":true,"session_id":"s1","actions":[{"id":"x","title":"x"}],"ui":"u"}`)
	if err != nil || !out.Sent {
		t.Fatalf("send: %v %v", out, err)
	}
	msg := next()
	if msg == nil || msg["kind"] != kindAlert || msg["machine_id"] != "box1" || msg["session_id"] != "s1" ||
		msg["title"] != "⚠️ Tests failed" || msg["subtitle"] != "Studio" || msg["body"] != "3 failed" {
		t.Fatalf("ws notify: %v", msg)
	}
	if _, ok := msg["extension_notification"]; ok {
		t.Fatalf("a node is no extension: %v", msg)
	}

	// Without a session: the machine's name still says where it came from.
	if out, err = call(`{"title":"Build done"}`); err != nil || !out.Sent {
		t.Fatalf("send: %v %v", out, err)
	}
	if msg = next(); msg == nil || msg["machine_id"] != "" || msg["session_id"] != "" || msg["subtitle"] != "Studio" {
		t.Fatalf("ws notify without a session: %v", msg)
	}

	if out, err = call(`{"title":"t","session_id":"muted"}`); err != nil || out.Sent || out.Reason != "muted" {
		t.Fatalf("muted: %v %v", out, err)
	}
	if msg = next(); msg != nil {
		t.Fatalf("muted session notified: %v", msg)
	}
	if _, err = call(`{"title":"  "}`); err == nil {
		t.Fatal("an empty notification is refused")
	}
	if _, err = call(`{"title":"t","level":"critical"}`); err == nil {
		t.Fatal("critical is not offered")
	}
	if err := h.push.setPrefs(c.device, NotifyPrefs{Input: false}); err != nil {
		t.Fatal(err)
	}
	if out, err = call(`{"title":"Build finished"}`); err != nil || out.Sent || out.Reason != "filtered" {
		t.Fatalf("all recipients filtered: %v %v", out, err)
	}
	if msg = next(); msg != nil {
		t.Fatalf("filtered notification sent: %v", msg)
	}
	removeTestClient(h, c)
	if out, err = call(`{"title":"Build finished"}`); err != nil || out.Sent || out.Reason != "no_device" {
		t.Fatalf("no recipient: %v %v", out, err)
	}
	if out, err = call(`{"title":"Build finished","session_id":"muted"}`); err != nil || out.Reason != "muted" {
		t.Fatalf("muted session with no recipient: %v %v", out, err)
	}
}

// A browser only ever writes its prefs (Settings › Notifications) and never registers a push token: the device row its prefs made
// takes the device token that wrote them, so revoking that token (Settings › Devices) forgets it, as it does a phone.
// A device already registered keeps the credential it registered with.
func TestPrefsOnlyDeviceGoesWithItsCredential(t *testing.T) {
	h := newTestHub(t)
	if err := h.push.setPrefsBy("web-1", "dev_web", NotifyPrefs{Input: true, Done: DoneAlways}); err != nil {
		t.Fatal(err)
	}
	h.push.register(Device{DeviceID: "phone", APNSToken: "t", Credential: "dev_phone", CredentialID: "dev_phone"})
	if err := h.push.setPrefsBy("phone", "dev_web", NotifyPrefs{Input: false, Done: DoneLong}); err != nil {
		t.Fatal(err)
	}
	if d, ok := h.push.device("phone"); !ok || d.Credential != "dev_phone" {
		t.Fatalf("phone's credential = %+v", d)
	}
	h.push.signedOut("dev_web")
	if _, ok := h.push.device("web-1"); ok {
		t.Fatal("the browser's prefs outlived its credential")
	}
	if _, ok := h.push.device("phone"); !ok {
		t.Fatal("revoking the browser forgot the phone")
	}
}

// A script's notification within the node's character limits always goes out (docs/integrations/script-cli.md: cut, not
// refused), even when its bytes would not fit a push: 1000 emoji, or 1000 of < (six bytes each in JSON), #3798.
func TestNodeScriptNotifyCutsToFit(t *testing.T) {
	h := newTestHub(t)
	disablePushGradingForTest(t, h.push)
	c := &client{device: "phone-1", out: make(chan []byte, 8), meta: clientMeta{features: map[string]bool{"ws_notify": true}}}
	addTestClient(h, c)
	m := &Machine{hub: h, cfg: MachineConfig{ID: "box1", Name: "Studio"}}
	for _, body := range []string{strings.Repeat("😀", notifyBodyMost), strings.Repeat("<", notifyBodyMost), strings.Repeat("a<b>", notifyBodyMost/4)} {
		in := notifyRequest{Title: strings.Repeat("标", notifyTitleMost), Body: body, Level: levelActive} // as validate leaves it
		params, _ := json.Marshal(in)
		out, err := m.onRequest(context.Background(), "notify", params)
		if err != nil || !out.(wire.NotifyResult).Sent {
			t.Fatalf("body of %d bytes: %v %v", len(body), out, err)
		}
		cut := fitBody(in, "Studio")
		if !strings.HasSuffix(cut, "…") || !strings.HasPrefix(body, strings.TrimSuffix(cut, "…")) {
			t.Fatalf("cut body %q", cut)
		}
		in.Body = cut
		raw, _ := json.Marshal(notifyPayload(in, "Studio", ""))
		if len(raw) > notifyPayloadMost || len(raw) < notifyPayloadMost-16 {
			t.Fatalf("cut payload is %d bytes, want just under %d", len(raw), notifyPayloadMost)
		}
	}
	// One that fits is left as it is.
	if in := (notifyRequest{Title: "t", Body: strings.Repeat("a", notifyBodyMost)}); fitBody(in, "Studio") != in.Body {
		t.Fatal("a body that fits was cut")
	}
}

func TestNodeScriptNotifyUnderDefaultPushGrading(t *testing.T) {
	h := newTestHub(t)
	c := &client{device: "phone-1", out: make(chan []byte, 8)}
	addTestClient(h, c)
	h.onClientMessage(context.Background(), c, []byte(`{"type":"client_hello","features":["ws_notify"]}`))
	<-c.out
	m := &Machine{hub: h, cfg: MachineConfig{ID: "box1", Name: "Studio"}}
	call := func(params string) wire.NotifyResult {
		t.Helper()
		out, err := m.onRequest(context.Background(), "notify", json.RawMessage(params))
		if err != nil {
			t.Fatalf("scriptNotify(%s): %v", params, err)
		}
		return out.(wire.NotifyResult)
	}
	// Plain notify omits push_level -> hub defaults to P1 and holds under default-on push grading.
	if out := call(`{"title":"Build done","level":"active"}`); out.Sent || !out.Held || out.Reason != interceptReasonP1 {
		t.Fatalf("plain notify under grading = %v, want held/%s", out, interceptReasonP1)
	}
	// --error defaults push_level to P0 on the node -> delivers immediately under default-on push grading.
	if out := call(`{"title":"⚠️ Deploy failed","body":"exit 1","level":"time-sensitive","push_level":"P0"}`); !out.Sent {
		t.Fatalf("P0 error notify under grading = %v, want sent=true", out)
	}
	// Explicit P1 override stays held even when level is time-sensitive.
	if out := call(`{"title":"⚠️ Minor error","level":"time-sensitive","push_level":"P1"}`); out.Sent || !out.Held || out.Reason != interceptReasonP1 {
		t.Fatalf("explicit P1 notify under grading = %v, want held/%s", out, interceptReasonP1)
	}
}

func TestNotifyAnswerLegacyJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  *pushOutcome
		want string
	}{
		{"unreported", nil, `{"ok":true}`},
		{"no device", &pushOutcome{}, `{"devices":0,"ok":true,"reason":"no_device"}`},
		{"filtered", &pushOutcome{reachable: 1}, `{"devices":0,"ok":true,"reason":"filtered"}`},
		{"delivered and kept", &pushOutcome{devices: 2, kept: 1}, `{"devices":2,"kept":1,"ok":true}`},
		{"held", &pushOutcome{held: interceptReasonP1}, `{"devices":0,"held":true,"ok":true,"reason":"ln_p1_held"}`},
		{"muted is not held", &pushOutcome{dropped: interceptReasonMuted}, `{"devices":0,"ok":true,"reason":"muted"}`},
		{"cooldown is not held", &pushOutcome{dropped: interceptReasonNotifyCooldown}, `{"devices":0,"ok":true,"reason":"ln_notify_cooldown_10m"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(notifyAnswer(tc.out))
			if err != nil || string(got) != tc.want {
				t.Errorf("notifyAnswer JSON = %s, %v, want %s", got, err, tc.want)
			}
		})
	}
}

func TestNotifyMethodDuplicateHandover(t *testing.T) {
	h := ringHub(t)
	handler := busMethods[assistantwire.NotifyMethod.Name]
	params := json.RawMessage(`{"notification":{"id":"ntf_retry","kind":"assistant","title":"Report ready"}}`)
	for _, want := range []string{`{"devices":0,"ok":true,"reason":"no_device"}`, `{"devices":0,"ok":true,"reason":"no_device"}`} {
		out, err := handler(h, t.Context(), nil, params)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(out)
		if err != nil || string(got) != want {
			t.Fatalf("notify.request JSON = %s, %v, want %s", got, err, want)
		}
	}
}

func TestNotifyMethodInvalidParams(t *testing.T) {
	out, err := busMethods[assistantwire.NotifyMethod.Name](nil, t.Context(), nil, json.RawMessage(`[]`))
	var re *rpc.Error
	if out != nil || !errors.As(err, &re) || re.Code != bus.CodeInvalidParams || !strings.HasPrefix(re.Message, "notify.request: ") {
		t.Fatalf("notify.request [] = %v, %v, want invalid_params with prefix %q", out, err, "notify.request: ")
	}
}

// catReport builds an extensions.report for the assistant manager carrying the given categories.
func catReport(cats ...extwire.ExtensionAlertCategory) *extwire.Report {
	return &extwire.Report{NotifyCategoriesDeclared: true, NotifyCategories: cats}
}

func cat(id, priority string, enabled bool) extwire.ExtensionAlertCategory {
	return extwire.ExtensionAlertCategory{
		Extension:     "cat-ext",
		ExtensionName: "Cat Extension",
		ID:            extwire.ExtensionAlertCategoryID(id),
		Title:         "Category " + id,
		Priority:      extwire.ExtensionAlertPriority(priority),
		Enabled:       enabled,
	}
}

// categoryTestServer wires a test hub with one ws_notify client and the fake extension token issuer.
func categoryTestServer(t *testing.T) (h *Hub, srv *httptest.Server, post func(token, body string) (int, map[string]any), next func() map[string]any, drain func()) {
	t.Helper()
	h = newTestHub(t)
	disablePushGradingForTest(t, h.push)
	c := &client{device: "phone-1", out: make(chan []byte, 16)}
	addTestClient(h, c)
	h.onClientMessage(context.Background(), c, []byte(`{"type":"client_hello","features":["ws_notify"]}`))
	<-c.out // client_hello_ack
	srv = httptest.NewServer(h.routes())
	t.Cleanup(srv.Close)
	post = func(token, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/notify", strings.NewReader(body))
		req.Header = http.Header{"Authorization": {"Bearer " + token}, "X-Persona-Client-Protocol": {"2"}, "X-Persona-Min-Hub-Protocol": {"1"}}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	next = func() map[string]any {
		t.Helper()
		select {
		case raw := <-c.out:
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			return m
		default:
			return nil
		}
	}
	drain = func() {
		t.Helper()
		for {
			select {
			case <-c.out:
			default:
				return
			}
		}
	}
	return h, srv, post, next, drain
}

func extensionNotification(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	en, ok := m["extension_notification"].(map[string]any)
	if !ok {
		t.Fatalf("ws notify has no extension_notification: %v", m)
	}
	return en
}

// TestNotifyCategoriesAPI exercises the HTTP contract end to end: credential gate, the four resolution outcomes,
// the payload field, the muted path with no event or intercept, scriptNotify dropping category, and the hello flag.
func TestNotifyCategoriesAPI(t *testing.T) {
	h, _, post, next, drain := categoryTestServer(t)
	ext := extTokensOf(t, h)
	catTok := ext.issue("cat-ext", "Cat Extension", []string{extension.ScopeNotify})

	// A non-extension credential (the master token) may not name a category.
	if code, out := post(h.cfg.Token, `{"title":"t","category":"reminders"}`); code != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), "category is only accepted for extension callers") {
		t.Fatalf("non-extension category: code=%d out=%v", code, out)
	}

	// A malformed category id is rejected by validate with the spec message.
	if code, out := post(catTok, `{"title":"t","category":"Bad Id!"}`); code != http.StatusBadRequest ||
		!strings.Contains(out["error"].(string), "category is not a category id") {
		t.Fatalf("bad category id: code=%d out=%v", code, out)
	}

	// An older manager (no declared flag): any category is accepted unchecked and echoed in the payload.
	h.keepExtReport(assistantwire.AssistantID, &extwire.Report{})
	if code, out := post(catTok, `{"title":"Old manager alert","category":"legacy-cat"}`); code != http.StatusOK || out["sent"] != true {
		t.Fatalf("older manager category: code=%d out=%v", code, out)
	}
	m := next()
	if m == nil || m["type"] != "notify" {
		t.Fatalf("ws notify for older manager: %v", m)
	}
	en := extensionNotification(t, m)
	if en["extension"] != "cat-ext" || en["category"] != "legacy-cat" {
		t.Fatalf("older manager payload: %v", en)
	}

	// An uncategorized alert from an extension caller carries extension_notification but no category key.
	if code, out := post(catTok, `{"title":"No category"}`); code != http.StatusOK || out["sent"] != true {
		t.Fatalf("extension without category on older manager: code=%d out=%v", code, out)
	}
	m = next()
	if m == nil {
		t.Fatal("ws notify missing")
	}
	en = extensionNotification(t, m)
	if _, ok := en["category"]; ok {
		t.Fatalf("category must be absent when the request named none: %v", en)
	}

	// The report declares categories only for another extension: this caller's category is accepted unchecked.
	h.keepExtReport(assistantwire.AssistantID, catReport(
		extwire.ExtensionAlertCategory{Extension: "some-other-ext", ID: "news", Priority: extwire.ExtensionAlertPriorityP1, Enabled: true},
	))
	if code, out := post(catTok, `{"title":"Report not caught up","category":"anything"}`); code != http.StatusOK || out["sent"] != true {
		t.Fatalf("extension absent from categories: code=%d out=%v", code, out)
	}
	m = next()
	if m == nil {
		t.Fatal("ws notify missing")
	}
	if en := extensionNotification(t, m); en["category"] != "anything" {
		t.Fatalf("unchecked category payload: %v", en)
	}

	// The extension declares categories now: a request without one is 400 category_required.
	h.keepExtReport(assistantwire.AssistantID, catReport(
		cat("reminders", "P2", true),
		cat("failures", "P0", true),
	))
	drain()
	if code, out := post(catTok, `{"title":"Missing category"}`); code != http.StatusBadRequest || out["code"] != codeCategoryRequired {
		t.Fatalf("category_required: code=%d out=%v", code, out)
	}
	if m := next(); m != nil {
		t.Fatalf("category_required must not notify: %v", m)
	}

	// An unknown id is 400 unknown_category.
	if code, out := post(catTok, `{"title":"Unknown","category":"nope"}`); code != http.StatusBadRequest || out["code"] != codeUnknownCategory {
		t.Fatalf("unknown_category: code=%d out=%v", code, out)
	}
	if m := next(); m != nil {
		t.Fatalf("unknown_category must not notify: %v", m)
	}

	// An enabled category is delivered and the WS/push payload carries its id.
	if code, out := post(catTok, `{"title":"Time for a water break","body":"drink","category":"reminders"}`); code != http.StatusOK || out["sent"] != true {
		t.Fatalf("enabled category: code=%d out=%v", code, out)
	}
	m = next()
	if m == nil || m["type"] != "notify" || m["title"] != "Time for a water break" {
		t.Fatalf("ws notify for enabled category: %v", m)
	}
	if en := extensionNotification(t, m); en["category"] != "reminders" || en["extension"] != "cat-ext" {
		t.Fatalf("categorized payload: %v", en)
	}

	// A switched-off category answers the existing muted path: no delivery, no WS event, no intercept record.
	h.keepExtReport(assistantwire.AssistantID, catReport(
		cat("reminders", "P2", false),
		cat("failures", "P0", true),
	))
	drain()
	if code, out := post(catTok, `{"title":"Muted kind","category":"reminders"}`); code != http.StatusOK ||
		out["sent"] != false || out["reason"] != "muted" {
		t.Fatalf("muted category: code=%d out=%v", code, out)
	}
	if m := next(); m != nil {
		t.Fatalf("muted category produced a ws notify: %v", m)
	}
	if view := h.push.heldPushesView("", 0); len(view) != 0 {
		t.Fatalf("muted category recorded intercepts: %+v", view)
	}

	// `personad notify` (the node's notify method) never carries a category even if the params include one.
	machine := &Machine{hub: h, cfg: MachineConfig{ID: "box1", Name: "Studio"}}
	out, err := machine.onRequest(context.Background(), "notify", json.RawMessage(
		`{"title":"Script alert","session_id":"s1","category":"reminders","actions":[{"id":"x","title":"x"}],"ui":"u"}`))
	if err != nil {
		t.Fatal(err)
	}
	res, ok := out.(wire.NotifyResult)
	if !ok || !res.Sent {
		t.Fatalf("script notify: %#v", out)
	}
	sm := next()
	if sm == nil || sm["machine_id"] != "box1" {
		t.Fatalf("script ws notify: %v", sm)
	}
	if _, ok := sm["extension_notification"]; ok {
		t.Fatalf("personad notify must not carry extension_notification/category: %v", sm)
	}
	if _, ok := sm["category"]; ok {
		t.Fatalf("personad notify must not carry category at top level: %v", sm)
	}

	// The hub advertises the new feature in its hello.
	if !slices.Contains(h.hello().Features, proto.FeatureExtensionNotifyCategories) {
		t.Fatalf("hello features %v lack %q", h.hello().Features, proto.FeatureExtensionNotifyCategories)
	}
}

// TestNotifyCategoriesPriorityDefault proves the category priority becomes the default push_level only when the
// request omitted push_level: with push grading at its default (on), a P2 category is graded P2 and held silent,
// while an explicit P0 on the same category is delivered; an explicit P2 on a P0 category is held as P2.
func TestNotifyCategoriesPriorityDefault(t *testing.T) {
	h, _, post, next, _ := categoryTestServer(t)
	// categoryTestServer disables grading; re-enable the in-memory default switch explicitly.
	sw, cache := h.push.gradingRuntimes()
	sw.Override(true, true)
	cache.invalidate()

	ext := extTokensOf(t, h)
	tok := ext.issue("prio-ext", "Prio Extension", []string{extension.ScopeNotify})
	h.keepExtReport(assistantwire.AssistantID, catReport(
		extwire.ExtensionAlertCategory{Extension: "prio-ext", ID: "quiet", Title: "Quiet", Priority: extwire.ExtensionAlertPriorityP2, Enabled: true},
		extwire.ExtensionAlertCategory{Extension: "prio-ext", ID: "loud", Title: "Loud", Priority: extwire.ExtensionAlertPriorityP0, Enabled: true},
	))

	// P2 category, no push_level: the category priority is the effective level and grading silences it.
	code, out := post(tok, `{"title":"Quiet category","category":"quiet"}`)
	if code != http.StatusOK || out["sent"] != false || out["held"] != true || out["reason"] != interceptReasonP2 {
		t.Fatalf("P2 default grading: code=%d out=%v", code, out)
	}
	view := h.push.heldPushesView(assistantwire.AssistantID, 0)
	if len(view) != 1 || view[0].Level != assistantwire.LevelP2 || view[0].Reason != interceptReasonP2 {
		t.Fatalf("P2 intercept record: %+v", view)
	}
	if m := next(); m != nil {
		t.Fatalf("held P2 alert must not reach ws: %v", m)
	}

	// Explicit push_level P0 wins over the P2 category priority: delivered with the category in the payload.
	code, out = post(tok, `{"title":"Explicit P0","category":"quiet","push_level":"P0"}`)
	if code != http.StatusOK || out["sent"] != true {
		t.Fatalf("explicit P0 over P2 category: code=%d out=%v", code, out)
	}
	m := next()
	if m == nil {
		t.Fatal("explicit P0 alert missing ws event")
	}
	if en := extensionNotification(t, m); en["category"] != "quiet" {
		t.Fatalf("explicit-level payload category: %v", en)
	}

	// Explicit P2 wins over a P0 category: graded P2 and held silent.
	code, out = post(tok, `{"title":"Explicit P2","category":"loud","push_level":"P2"}`)
	if code != http.StatusOK || out["reason"] != interceptReasonP2 {
		t.Fatalf("explicit P2 over P0 category: code=%d out=%v", code, out)
	}
	if m := next(); m != nil {
		t.Fatalf("explicit P2 held must not reach ws: %v", m)
	}
}
