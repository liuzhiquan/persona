package pushburst_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func pushAskCard(labels ...string) proto.Interaction {
	q := proto.Question{Question: "Which library?", MultiSelect: true}
	for _, label := range labels {
		q.Options = append(q.Options, proto.QuestionOption{Label: label})
	}
	return proto.Interaction{ID: "ix_ask", MachineID: "m1", SessionID: "s1", Kind: proto.IxQuestion, Questions: []proto.Question{q}}
}

func TestPushAskEligibility(t *testing.T) {
	labels := []string{"A complete option label longer than the alert preview", "日本語", "third", "fourth", "fifth"}
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		ix := pushAskCard(labels...)
		payload := pushburst.InteractionPayloadIn(lang, ix, "computer")
		ask, _ := payload["ask"].(map[string]any)
		if ask["question"] != ix.Questions[0].Question || ask["multi_select"] != true ||
			ask["rev"] != pushburst.AskRev(ix.Questions[0]) || !reflect.DeepEqual(ask["options"], labels) {
			t.Fatalf("%s: incomplete ask: %v", lang, ask)
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*proto.Interaction)
	}{
		{"multiple questions", func(ix *proto.Interaction) { ix.Questions = append(ix.Questions, ix.Questions[0]) }},
		{"no questions", func(ix *proto.Interaction) { ix.Questions = nil }},
		{"no options", func(ix *proto.Interaction) { ix.Questions[0].Options = nil }},
		{"fields", func(ix *proto.Interaction) { ix.Fields = []proto.Field{{Key: "value", Label: "Value"}} }},
		{"permission", func(ix *proto.Interaction) { ix.Kind = proto.IxPermission }},
		{"health", func(ix *proto.Interaction) { ix.Cwd = "/home/example/.persona/health" }},
		{"cannot be undone", func(ix *proto.Interaction) { ix.ToolName, ix.Reversible = "ask_user", new(false) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ix := pushAskCard("first", "second")
			tc.edit(&ix)
			if _, ok := pushburst.InteractionPayloadIn(i18n.En, ix, "computer")["ask"]; ok {
				t.Fatal("ineligible card exposes ask")
			}
		})
	}
}

// An ask_user card whose asker said going ahead cannot be undone is answered only after a look, as the to-do's view
// says (open_only, #10465): its push offers no options, and its alert still says what it asks. One that said it can be
// undone, or said nothing, keeps them.
func TestPushAskCannotUndoOpensOnly(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reversible *bool
		options    bool
	}{
		{"cannot be undone", new(false), false},
		{"can be undone", new(true), true},
		{"said nothing", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ix := pushAskCard("Delete the old table", "Keep it")
			ix.ToolName, ix.Reversible = "ask_user", tc.reversible
			payload := pushburst.InteractionPayloadIn(i18n.En, ix, "computer")
			if _, ok := payload["ask"]; ok != tc.options {
				t.Fatalf("ask %v, want options %v", payload["ask"], tc.options)
			}
			body, _ := payload["aps"].(map[string]any)["alert"].(map[string]any)["body"].(string)
			if !strings.Contains(body, "Which library?") || !strings.Contains(body, "Delete the old table") {
				t.Fatalf("alert body %q", body)
			}
		})
	}
}

func TestPushAskRevision(t *testing.T) {
	base := pushAskCard("first", "second").Questions[0]
	rev := pushburst.AskRev(base)
	if len(rev) != 12 || pushburst.AskRev(base) != rev {
		t.Fatalf("unstable or unexpected revision: %q", rev)
	}
	for _, q := range []proto.Question{
		{Question: "Another question?", MultiSelect: true, Options: base.Options},
		{Question: base.Question, Options: base.Options},
		pushAskCard("second", "first").Questions[0],
		pushAskCard("first", "changed").Questions[0],
		pushAskCard("first").Questions[0],
	} {
		if pushburst.AskRev(q) == rev {
			t.Fatalf("changed question retained rev: %+v", q)
		}
	}
	// Concatenating labels with NUL separators would give these different cards the same revision.
	if pushburst.AskRev(pushAskCard("a\x00b", "c").Questions[0]) == pushburst.AskRev(pushAskCard("a", "b\x00c").Questions[0]) {
		t.Fatal("revision lost option boundaries")
	}
}

func TestPushAskFitKeepsLabelsOrDropsWhole(t *testing.T) {
	for _, huge := range []bool{false, true} {
		label := "A full label"
		if huge {
			label = strings.Repeat("界", 1500)
		}
		ix := pushAskCard(label, "second")
		payload := pushburst.InteractionPayloadIn(i18n.En, ix, "computer")
		// Alert text may shrink independently of the structured question and labels.
		payload["aps"].(map[string]any)["alert"].(map[string]any)["body"] = strings.Repeat("q", 8000)
		body, err := pushburst.FitAlert(payload, pushburst.APNSMaxAlert)
		if err != nil || len(body) > pushburst.APNSMaxAlert || !utf8.Valid(body) {
			t.Fatalf("fit (huge=%v): %d bytes, %v", huge, len(body), err)
		}
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		ask, ok := out["ask"].(map[string]any)
		if huge {
			if ok {
				t.Fatalf("oversized ask retained: %v", ask)
			}
			alert := out["aps"].(map[string]any)["alert"].(map[string]any)
			if utf8.RuneCountInString(alert["body"].(string)) < 1000 {
				t.Fatal("dropping ask did not restore the full alert before shortening")
			}
		} else if !ok || !reflect.DeepEqual(ask["options"], []any{label, "second"}) {
			t.Fatalf("fitting clipped or lost labels: %v", ask)
		}
		if out["interaction_id"] != ix.ID {
			t.Fatal("fit lost interaction routing")
		}
	}
}
