//go:build !hub_shard || hub_push

package hub

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/apns"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/pushcrypto"
)

// A to-do whose conclusion waits for the owner's decision with a recommended option is pushed with the category whose OK
// takes it (#2056), and with what OK needs: the to-do, the round's asked_at, the recommendation.

// decideNotification is a "decide" push as the assistant sends it over the bus.
func decideNotification(t *testing.T) assistantwire.Notification {
	t.Helper()
	var n assistantwire.Notification
	if err := json.Unmarshal([]byte(`{"id":"ntf_1","kind":"decide","title":"结论：修登录崩溃","subtitle":"Persona",
		"body":"🤔 要你拍板：先灰度还是直接全量\n推荐：先灰度 10%","device_id":"m","session_id":"conv1",
		"todo":{"id":"todo_1","asked_at":"2026-11-09T05:06:07.123456789Z","recommend":"先灰度 10%"}}`), &n); err != nil {
		t.Fatal(err)
	}
	return n
}

var decideTodo = map[string]any{"id": "todo_1", "asked_at": "2026-11-09T05:06:07.123456789Z", "recommend": "先灰度 10%", "manager": assistantwire.AssistantID}

// decideHub is a hub with one device, pushed directly (a fake APNs) and connected with ws_notify, taking "needs you"
// pushes or not.
func decideHub(t *testing.T, input bool) (*Hub, *client, *fakeAPNs) {
	t.Helper()
	f := &fakeAPNs{gone: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := &client{device: "phone", out: make(chan []byte, 8)}
	h := &Hub{clients: map[*client]struct{}{c: {}}, push: newPusher(t.TempDir(), nil, t.Logf)}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	h.push.direct = apns.NewWithKey(apnsConfig{KeyID: "K", TeamID: "T", Topic: "app.example"}, key)
	h.push.direct.Base = srv.URL
	h.push.register(Device{DeviceID: "phone", Name: "phone", APNSToken: "tok-phone", Topic: "app.example"})
	if err := h.push.setPrefs("phone", NotifyPrefs{Input: input, Done: DoneOff}); err != nil {
		t.Fatal(err)
	}
	h.onClientMessage(context.Background(), c, []byte(`{"type":"client_hello","features":["ws_notify"]}`))
	<-c.out // client_hello_ack
	return h, c, f
}

func decidePushAttempts(h *Hub) *atomic.Int64 {
	attempts := new(atomic.Int64)
	h.push.traffic = func(key trafficKey, _ int64, _ time.Duration) {
		if key.route == "apns" && key.action == "attempt" {
			attempts.Add(1)
		}
	}
	return attempts
}

// On APNs: category TODO_DECIDE, active (a decision does not break through Focus, #18008), the assistant's words,
// and `todo` at the top level (the app's OK reads it from userInfo); the device that takes "needs you" pushes gets it.
func TestDecisionPushHasItsCategoryAndTodo(t *testing.T) {
	h, _, f := decideHub(t, true)
	attempts := decidePushAttempts(h)
	if err := h.deliverPush(decideNotification(t)); err != nil {
		t.Fatal(err)
	}
	if n := attempts.Load(); n != 1 {
		t.Fatalf("%d APNs attempts with needs-you on", n)
	}
	calls := f.calls(t, 1)
	var got struct {
		APS struct {
			Alert    map[string]string `json:"alert"`
			Category string            `json:"category"`
			Level    string            `json:"interruption-level"`
			Thread   string            `json:"thread-id"`
		} `json:"aps"`
		SessionID string         `json:"session_id"`
		Todo      map[string]any `json:"todo"`
	}
	if err := json.Unmarshal(calls[0].Body, &got); err != nil {
		t.Fatal(err)
	}
	if got.APS.Category != "TODO_DECIDE" || got.APS.Level != "active" || got.APS.Thread != "conv1" || got.SessionID != "conv1" {
		t.Fatalf("aps %+v session %q", got.APS, got.SessionID)
	}
	if got.APS.Alert["title"] != "结论：修登录崩溃" || got.APS.Alert["body"] != "🤔 要你拍板：先灰度还是直接全量\n推荐：先灰度 10%" {
		t.Fatalf("alert %v", got.APS.Alert)
	}
	if !reflect.DeepEqual(got.Todo, decideTodo) {
		t.Fatalf("todo %v, want %v", got.Todo, decideTodo)
	}
	// The next round of the same to-do takes the earlier one's place on the phone (one collapse id a to-do).
	next := decideNotification(t)
	next.Todo.AskedAt = next.Todo.AskedAt.Add(time.Hour)
	if err := h.deliverPush(next); err != nil {
		t.Fatal(err)
	}
	calls = f.calls(t, 2)
	if calls[0].Collapse == "" || calls[1].Collapse != calls[0].Collapse {
		t.Fatalf("collapse ids %q and %q", calls[0].Collapse, calls[1].Collapse)
	}
}

// On the WebSocket it is an "assistant" notify (a client that does not know decisions shows it as any other) with the
// same `todo`.
func TestDecisionPushOnTheWebSocket(t *testing.T) {
	h, c, _ := decideHub(t, true)
	if err := h.deliverPush(decideNotification(t)); err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-c.out:
		var got map[string]any
		_ = json.Unmarshal(raw, &got)
		if got["type"] != "notify" || got["kind"] != "assistant" || got["session_id"] != "conv1" || !reflect.DeepEqual(got["todo"], decideTodo) {
			t.Fatalf("notify %v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no notify on the WebSocket")
	}
}

// A device with "needs you" pushes off gets it neither way.
func TestDecisionPushTakesTheInputSwitch(t *testing.T) {
	h, c, f := decideHub(t, false)
	attempts := decidePushAttempts(h)
	if err := h.deliverPush(decideNotification(t)); err != nil {
		t.Fatal(err)
	}
	if n := attempts.Load(); n != 0 {
		t.Fatalf("%d APNs attempts with needs-you off", n)
	}
	if n := len(f.calls(t, 0)); n != 0 {
		t.Fatalf("%d APNs pushes with needs-you off", n)
	}
	select {
	case raw := <-c.out:
		t.Fatalf("notify with needs-you off: %s", raw)
	default:
	}
}

// A decision's push without its to-do, or without the option, is refused: OK would have nothing to take.
func TestDecisionPushNeedsItsTodo(t *testing.T) {
	h, _, _ := decideHub(t, true)
	n := decideNotification(t)
	noOption := n
	noOption.Todo = &assistantwire.NotifyTodo{ID: n.Todo.ID, AskedAt: n.Todo.AskedAt}
	if err := h.deliverPush(noOption); err == nil {
		t.Fatal("a decide push without its option was taken")
	}
	raw, _ := json.Marshal(n)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	delete(m, "todo")
	raw, _ = json.Marshal(m)
	var bare assistantwire.Notification
	_ = json.Unmarshal(raw, &bare)
	if err := h.deliverPush(bare); err == nil {
		t.Fatal("a decide push without its to-do was taken")
	}
}

// decideAsk is the view's id of decideNotification's decision (projection.DecisionAskID).
const decideAsk = "todo:decision@2026-11-09T05:06:07.123456789Z"

// decidePushWith is decideNotification from a manager that says how its push may answer it (#10465), with options as
// the manager lists them.
func decidePushWith(t *testing.T, lockscreen string, options ...string) assistantwire.Notification {
	t.Helper()
	n := decideNotification(t)
	n.Todo.Ask, n.Todo.Lockscreen, n.Todo.Options = decideAsk, lockscreen, options
	n.Todo.Responses = []string{"decide_yourself", "not_what_i_asked", "explain_first"}
	return n
}

// decidePushCase is a case of spec/fixtures/todo-push/todo_decide_push.json.
type decidePushCase struct {
	Name  string
	Input struct {
		Owner string                   `json:"owner"`
		Todo  assistantwire.NotifyTodo `json:"todo"`
	}
	Expected struct {
		Category       string          `json:"category"`
		MutableContent bool            `json:"mutable_content"`
		Todo           json.RawMessage `json:"todo"`
	}
}

// From a manager that says the rule, the push goes out as it says on APNs and on the WebSocket alike: open_only as
// TODO_DECIDE_OPEN with no options, so no app offers an answer on the lock screen; answer as TODO_DECIDE with the
// options, the recommended first, and mutable-content for the app's extension.
func TestDecisionPushSaysHowItMayBeAnswered(t *testing.T) {
	for _, tc := range []struct {
		lockscreen, category string
		options              []any
	}{
		{assistantwire.OwnerAskLockscreenAnswer, decideCategory, []any{"先灰度 10%", "直接全量"}},
		{assistantwire.OwnerAskLockscreenOpenOnly, decideOpenCategory, nil},
	} {
		t.Run(tc.lockscreen, func(t *testing.T) {
			h, c, f := decideHub(t, true)
			if err := h.deliverPush(decidePushWith(t, tc.lockscreen, "直接全量", "先灰度 10%")); err != nil {
				t.Fatal(err)
			}
			var got struct {
				APS struct {
					Category string `json:"category"`
					Mutable  *int   `json:"mutable-content"`
				} `json:"aps"`
				Todo map[string]any `json:"todo"`
			}
			if err := json.Unmarshal(f.calls(t, 1)[0].Body, &got); err != nil {
				t.Fatal(err)
			}
			want := maps.Clone(decideTodo)
			want["ask"], want["lockscreen"] = decideAsk, tc.lockscreen
			if tc.options != nil {
				want["options"] = tc.options
			}
			if got.APS.Category != tc.category || (got.APS.Mutable != nil) != (tc.options != nil) ||
				got.APS.Mutable != nil && *got.APS.Mutable != 1 || !reflect.DeepEqual(got.Todo, want) {
				t.Fatalf("aps %+v todo %v, want %s and %v", got.APS, got.Todo, tc.category, want)
			}
			select {
			case raw := <-c.out:
				var ws map[string]any
				_ = json.Unmarshal(raw, &ws)
				if !reflect.DeepEqual(ws["todo"], want) {
					t.Fatalf("notify todo %v, want %v", ws["todo"], want)
				}
			case <-time.After(time.Second):
				t.Fatal("no notify on the WebSocket")
			}
		})
	}
}

// The relay's smaller budget may take a decision's options off where a direct push keeps them: the sealed push falls
// back to Take Recommendation, and the payload other devices share is left as it was. Short labels go sealed with
// the alert shortened instead; labels that would leave it under decideAlertShortest go, and the alert keeps its length.
func TestRelayDecisionBudgetDoesNotChangeDirectPayload(t *testing.T) {
	h, _, priv := relayHub(t)
	d, _ := h.push.device("phone")
	open := func(sealed string) map[string]any {
		t.Helper()
		ciphertext, err := base64.StdEncoding.DecodeString(sealed)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := pushcrypto.Open(priv, ciphertext)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(plain, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	n := decidePushWith(t, assistantwire.OwnerAskLockscreenAnswer, "先灰度 10%", strings.Repeat("x", 2800))
	payload := decidePayloadIn(assistantwire.AssistantID, "m", "Persona", "conv1", n.Title, n.Body, *n.Todo)
	direct, err := fitAlert(payload, apnsMaxAlert)
	if err != nil || payload["todo"].(map[string]any)["options"] == nil {
		t.Fatalf("the options should fit a direct push: %v", err)
	}
	sealed, err := h.push.sealFor(d, payload)
	if err != nil {
		t.Fatal(err)
	}
	out := open(sealed)
	aps, _ := out["aps"].(map[string]any)
	td, _ := out["todo"].(map[string]any)
	if _, mutable := aps["mutable-content"]; mutable || td["options"] != nil || aps["category"] != decideCategory ||
		td["lockscreen"] != assistantwire.OwnerAskLockscreenAnswer || td["ask"] != decideAsk {
		t.Fatalf("relay must drop only the options and mutable-content: aps %v todo %v", aps, td)
	}
	if after, _ := json.Marshal(payload); !bytes.Equal(direct, after) {
		t.Fatal("relay fitting changed the payload shared with direct devices")
	}
	for _, tc := range []struct {
		name    string
		runes   int // each label's length
		options bool
	}{
		{"short labels", 40, true},
		// Not the body: the labels would leave the alert under decideAlertShortest.
		{"labels the alert would pay for", 120, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			label := strings.Repeat("界", tc.runes)
			n := decidePushWith(t, assistantwire.OwnerAskLockscreenAnswer, "先灰度 10%", label+"一", label+"二", label+"三")
			sealed, err := h.push.sealFor(d, decidePayloadIn(assistantwire.AssistantID, "m", "Persona", "conv1", n.Title,
				strings.Repeat("问", 4000), *n.Todo))
			if err != nil {
				t.Fatal(err)
			}
			out := open(sealed)
			aps, _ := out["aps"].(map[string]any)
			td, _ := out["todo"].(map[string]any)
			opts, _ := td["options"].([]any)
			_, mutable := aps["mutable-content"]
			if (len(opts) == 4) != tc.options || mutable != tc.options || td["lockscreen"] != assistantwire.OwnerAskLockscreenAnswer {
				t.Fatalf("options %d, mutable %v, todo %v; want options %v", len(opts), mutable, td, tc.options)
			}
			if body, _ := aps["alert"].(map[string]any)["body"].(string); utf8.RuneCountInString(body) < decideAlertShortest {
				t.Fatalf("the alert went down to %d characters for the labels", utf8.RuneCountInString(body))
			}
		})
	}
}

func TestDirectPushAsk(t *testing.T) {
	for _, huge := range []bool{false, true} {
		h, f := testLive(t)
		label := "complete option label"
		if huge {
			label = strings.Repeat("界", 1500)
		}
		h.push.notifyInteraction(pushAskCard(label, "second"), "computer")
		body := f.calls(t, 1)[0].Body
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil || len(body) > apnsMaxAlert {
			t.Fatalf("direct payload: %d bytes, %v", len(body), err)
		}
		ask, ok := out["ask"].(map[string]any)
		if ok == huge {
			t.Fatalf("direct ask presence (huge=%v): %v", huge, ask)
		}
		if !huge && !reflect.DeepEqual(ask["options"], []any{label, "second"}) {
			t.Fatalf("direct labels changed: %v", ask)
		}
	}
}

func TestRelayPushAskSealedAndFitted(t *testing.T) {
	for _, huge := range []bool{false, true} {
		h, f, priv := relayHub(t)
		label := "private option label"
		if huge {
			label = strings.Repeat("界", 1500)
		}
		ix := pushAskCard(label, "second private label")
		h.push.notifyInteraction(ix, "computer")
		r := f.wait(t, 1)[0]
		for _, secret := range []string{ix.Questions[0].Question, label, "second private label", `"multi_select"`, `"ask"`} {
			if bytes.Contains(r.Body, []byte(secret)) {
				t.Fatalf("relay leaked %q", secret)
			}
		}
		if len(r.Body) > apnsMaxAlert {
			t.Fatalf("relay payload exceeds APNs: %d bytes", len(r.Body))
		}
		out := opened(t, priv, r)
		ask, ok := out["ask"].(map[string]any)
		if ok == huge {
			t.Fatalf("decrypted ask presence (huge=%v): %v", huge, ask)
		}
		if !huge && (!reflect.DeepEqual(ask["options"], []any{label, "second private label"}) || ask["rev"] != askRev(ix.Questions[0])) {
			t.Fatalf("decrypted ask changed: %v", ask)
		}
	}
}

func TestRelayAskBudgetDoesNotChangeDirectPayload(t *testing.T) {
	h, _, priv := relayHub(t)
	d, _ := h.push.device("phone")
	payload := interactionPayloadIn(i18n.En, pushAskCard(strings.Repeat("x", 2800)), "computer")
	direct, err := fitAlert(payload, apnsMaxAlert)
	if err != nil || payload["ask"] == nil {
		t.Fatalf("ask should fit direct delivery: %v", err)
	}
	sealed, err := h.push.sealFor(d, payload)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := pushcrypto.Open(priv, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatal(err)
	}
	if out["ask"] != nil || out["interaction_id"] != "ix_ask" {
		t.Fatal("relay must drop ask to fit its smaller plaintext budget")
	}
	after, _ := json.Marshal(payload)
	if !bytes.Equal(direct, after) {
		t.Fatal("relay fitting mutated the payload shared with direct devices")
	}
}
