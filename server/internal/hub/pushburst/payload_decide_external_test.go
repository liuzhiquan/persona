package pushburst_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/jsonsubset"
)

func decideNotificationForPayload(t *testing.T) assistantwire.Notification {
	t.Helper()
	var n assistantwire.Notification
	if err := json.Unmarshal([]byte(`{"id":"ntf_1","kind":"decide","title":"结论：修登录崩溃","subtitle":"Persona","body":"🤔 要你拍板：先灰度还是直接全量\n推荐：先灰度 10%","device_id":"m","session_id":"conv1","todo":{"id":"todo_1","asked_at":"2026-11-09T05:06:07.123456789Z","recommend":"先灰度 10%"}}`), &n); err != nil {
		t.Fatal(err)
	}
	return n
}

const decideAskForPayloadForPayload = "todo:decision@2026-11-09T05:06:07.123456789Z"

func decidePushWithForPayload(t *testing.T, lockscreen string, options ...string) assistantwire.Notification {
	t.Helper()
	n := decideNotificationForPayload(t)
	n.Todo.Ask, n.Todo.Lockscreen, n.Todo.Options = decideAskForPayloadForPayload, lockscreen, options
	n.Todo.Responses = []string{"decide_yourself", "not_what_i_asked", "explain_first"}
	return n
}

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

// A decision's push names the manager whose to-do it is, which OK names in ManagerHeader: another manager's, and the
// assistant's too (the default manager may be another one).
func TestDecisionPushNamesItsManager(t *testing.T) {
	n := decideNotificationForPayload(t)
	if td, _ := pushburst.DecidePayloadIn("m-0b0b0b", "mb", "mb", "b1", n.Title, n.Body, *n.Todo)["todo"].(map[string]any); td["manager"] != "m-0b0b0b" {
		t.Fatalf("another manager's: %v", td)
	}
	if td, _ := pushburst.DecidePayloadIn(assistantwire.AssistantID, "m", "m", "conv1", n.Title, n.Body, *n.Todo)["todo"].(map[string]any); td["manager"] != assistantwire.AssistantID {
		t.Fatalf("the assistant's: %v", td)
	}
}

// The shared cases of a decision's push (spec/fixtures/todo-push, #10465): the category, mutable-content and `todo`
// the hub writes for what the manager sent, each `todo` exactly the schema's TodoDecidePush (no member it lacks, every
// value one it allows).
func TestDecisionPushFixtures(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "spec", "fixtures", "todo-push", "todo_decide_push.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Cases []decidePushCase }
	if err := json.Unmarshal(data, &doc); err != nil || len(doc.Cases) == 0 {
		t.Fatalf("%d cases: %v", len(doc.Cases), err)
	}
	schema, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "schema", "wire", "todo-view.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := jsonsubset.Compile(schema)
	if err != nil {
		t.Fatal(err)
	}
	def, _ := root["$defs"].(map[string]any)["TodoDecidePush"].(map[string]any)
	if def == nil {
		t.Fatal("no TodoDecidePush in the schema")
	}
	for _, c := range doc.Cases {
		t.Run(c.Name, func(t *testing.T) {
			p := pushburst.DecidePayloadIn(c.Input.Owner, "m", "Persona", "conv1", "Which ryokan?", "Hanami is recommended", c.Input.Todo)
			aps, _ := p["aps"].(map[string]any)
			mutable, set := aps["mutable-content"]
			if aps["category"] != c.Expected.Category || set != c.Expected.MutableContent || set && mutable != 1 {
				t.Errorf("aps %v", aps)
			}
			got, _ := json.Marshal(p["todo"])
			var want, have any
			if err := json.Unmarshal(c.Expected.Todo, &want); err != nil {
				t.Fatalf("expected.todo: %v", err)
			}
			if err := json.Unmarshal(got, &have); err != nil {
				t.Fatalf("todo %s: %v", got, err)
			}
			if !reflect.DeepEqual(want, have) {
				t.Errorf("todo %s\nwant %s", got, c.Expected.Todo)
			}
			v, err := jsonsubset.Decode(got)
			if err != nil {
				t.Fatal(err)
			}
			if bad := jsonsubset.ValidateAt(root, def, v, "$", 0); bad != "" {
				t.Errorf("todo %s: %s", got, bad)
			}
			d := json.NewDecoder(bytes.NewReader(got))
			d.DisallowUnknownFields()
			if err := d.Decode(new(assistantwire.TodoDecidePush)); err != nil {
				t.Errorf("todo %s: %v", got, err)
			}
		})
	}
}

// A manager from before the lock-screen rule gets TODO_DECIDE with no lockscreen/options/mutable-content, plus top-level
// todo_id (and no interaction_id, #13916), though it sends its options and fixed answers.
func TestOlderManagersDecisionPushIsUnchanged(t *testing.T) {
	n := decideNotificationForPayload(t)
	n.Todo.Options, n.Todo.Responses = []string{"先灰度 10%", "直接全量"}, []string{"decide_yourself", "not_what_i_asked", "explain_first"}
	got, err := json.Marshal(pushburst.DecidePayloadIn(assistantwire.AssistantID, "m", "Persona", "conv1", n.Title, n.Body, *n.Todo))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"aps":{"alert":{"body":"🤔 要你拍板：先灰度还是直接全量\n推荐：先灰度 10%","subtitle":"Persona","title":"结论：修登录崩溃"},` +
		`"category":"TODO_DECIDE","interruption-level":"active","sound":"default","thread-id":"conv1"},` +
		`"machine_id":"m","session_id":"conv1",` +
		`"todo":{"asked_at":"2026-11-09T05:06:07.123456789Z","id":"todo_1","manager":"assistant","recommend":"先灰度 10%"},` +
		`"todo_id":"todo_1"}`
	if string(got) != want {
		t.Fatalf("an older manager's push changed:\n got %s\nwant %s", got, want)
	}
}

// A decision push too big for APNs keeps what says how it may be answered: the alert is shortened first, down to
// pushburst.DecideAlertShortest, so the longest labels a manager writes (120 characters each, decision.go) still reach the app's
// extension, which offers those an action's title shows whole; labels that would cut the alert shorter go with
// mutable-content, and the push, its full alert fitted again, falls back to Take Recommendation, never losing its
// category, its lockscreen or its ask.
func TestDecisionPushFitKeepsItsRule(t *testing.T) {
	for _, huge := range []bool{false, true} {
		label := strings.Repeat("界", 120)
		if huge {
			label = strings.Repeat("界", 1500)
		}
		labels := []string{"先灰度 10%", label + "一", label + "二", label + "三"}
		n := decidePushWithForPayload(t, assistantwire.OwnerAskLockscreenAnswer, labels...)
		payload := pushburst.DecidePayloadIn(assistantwire.AssistantID, "m", "Persona", "conv1", n.Title, strings.Repeat("q", 8000), *n.Todo)
		body, err := pushburst.FitAlert(maps.Clone(payload), pushburst.APNSMaxAlert)
		if err != nil || len(body) > pushburst.APNSMaxAlert || !utf8.Valid(body) {
			t.Fatalf("fit (huge=%v): %d bytes, %v", huge, len(body), err)
		}
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		aps, _ := out["aps"].(map[string]any)
		td, _ := out["todo"].(map[string]any)
		if aps["category"] != pushburst.DecideCategory || td["lockscreen"] != assistantwire.OwnerAskLockscreenAnswer || td["ask"] != "todo:decision@2026-11-09T05:06:07.123456789Z" ||
			td["recommend"] != "先灰度 10%" {
			t.Fatalf("fit (huge=%v) lost the rule: aps %v todo %v", huge, aps["category"], td)
		}
		_, mutable := aps["mutable-content"]
		if huge {
			if _, ok := td["options"]; ok || mutable {
				t.Fatalf("oversized options kept: mutable %v todo %v", mutable, td)
			}
			if b, _ := aps["alert"].(map[string]any)["body"].(string); utf8.RuneCountInString(b) < 1000 {
				t.Fatal("dropping the options did not restore the full alert before shortening")
			}
		} else if !mutable || !reflect.DeepEqual(td["options"], []any{labels[0], labels[1], labels[2], labels[3]}) {
			t.Fatalf("fitting clipped or lost the options: mutable %v %v", mutable, td["options"])
		}
	}
	// A decision only the app answers keeps its category however short its alert gets.
	n := decidePushWithForPayload(t, assistantwire.OwnerAskLockscreenOpenOnly, "先灰度 10%", "直接全量")
	body, err := pushburst.FitAlert(pushburst.DecidePayloadIn(assistantwire.AssistantID, "m", "Persona", "conv1", n.Title, strings.Repeat("q", 8000), *n.Todo), 1000)
	var out map[string]any
	if err != nil || json.Unmarshal(body, &out) != nil {
		t.Fatalf("open_only fit: %v", err)
	}
	if aps, _ := out["aps"].(map[string]any); aps["category"] != pushburst.DecideOpenCategory || out["todo"].(map[string]any)["lockscreen"] != assistantwire.OwnerAskLockscreenOpenOnly {
		t.Fatalf("open_only fit: %v", out)
	}
}
