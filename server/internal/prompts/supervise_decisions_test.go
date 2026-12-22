package prompts

import (
	"fmt"
	"strings"
	"testing"
)

func TestSuperviseDecisionInstructionsAppearOnce(t *testing.T) {
	policy := RenderSupervisionInstructions()
	for _, instruction := range []string{"- `recheck`:", "- `undecidable`:", "- `owner_cannot_answer`:", "`todo_decision_add`"} {
		if got := strings.Count(policy, instruction); got != 1 {
			t.Errorf("static policy: %q occurs %d times, want 1", instruction, got)
		}
	}
	if !strings.Contains(policy, "Never take an irreversible/externally visible step on the owner's behalf") {
		t.Fatal("static decision policy lost the owner's approval boundary")
	}
	for _, role := range []struct {
		name string
		data Supervise
	}{
		{"main", Supervise{}},
		{"side", Supervise{Side: true}},
		{"leader", Supervise{Leader: true}},
		{"background", Supervise{Leader: true, Background: true}},
	} {
		t.Run(role.name, func(t *testing.T) {
			for _, decisions := range []bool{false, true} {
				data := role.data
				data.Decisions = decisions
				data.Entries = []SuperviseEntry{{ID: "todo_example", Title: "Example task", Kind: "recheck"}}
				text := RenderSupervise(data)
				// i18n-ignore: old handling instructions must not return in event payloads.
				for _, instruction := range []string{
					"- 决定交回你核对的：", "- 用户那边没有能回答的东西的：",
					"- 用户回「你来定」的：", "- 用户回「这不是我要的」的：", "- 用户回「先讲清背景」的：",
				} {
					if got := strings.Count(text, instruction); got != 0 {
						t.Errorf("Decisions=%v: event repeats %q %d times", decisions, instruction, got)
					}
				}
				if got := strings.Count(text, "todo_decision_add"); got != 0 {
					t.Errorf("Decisions=%v: event repeats decision recording %d times", decisions, got)
				}
				// i18n-ignore: approval handling also belongs only in the static fragment.
				approval := "标着「不会默认执行」的（不可撤回，或别人看得到）你不能替用户走这一步"
				if got := strings.Count(text, approval); got != 0 {
					t.Errorf("Decisions=%v: event repeats approval handling %d times", decisions, got)
				}
			}
		})
	}
}

func TestSuperviseReviewDoesNotAssertCompletion(t *testing.T) {
	const source = "https://github.com/example/app/pull/12"
	criteria := []string{
		"Revalidate and merge the original delivery PR after the prerequisite repair",
		"Deploy and verify the delivery in production",
	}
	for _, role := range []struct {
		name string
		data Supervise
	}{
		{"main", Supervise{}},
		{"side", Supervise{Side: true}},
		{"leader", Supervise{Leader: true}},
		{"background", Supervise{Leader: true, Background: true}},
	} {
		t.Run(role.name, func(t *testing.T) {
			for _, event := range []struct {
				name, detail string
				evidence     []string
			}{
				{"prerequisite merged", "PR merged: " + source, nil},
				{"PR closed", "PR closed: " + source, nil},
				{"changes requested", "PR changes requested: " + source, []string{"criterion 1 [blocked]: changes requested"}},
				{"judged done candidate", "The judge found the reported work finished", []string{
					"criterion 1 [satisfied]: original PR revalidated and merged",
					"criterion 2 [satisfied]: deployed version and live reading recorded",
				}},
				{"recovered review without a reason", "", nil},
			} {
				t.Run(event.name, func(t *testing.T) {
					data := role.data
					data.Entries = []SuperviseEntry{{
						ID: "todo_example", Title: "Deliver the original change", Kind: "review",
						Detail: event.detail, DoneWhen: criteria, Evidence: event.evidence,
					}}
					text := RenderSupervise(data)
					// i18n-ignore: review is a notification, not an acceptance verdict.
					wants := []string{"signal=review", "待逐项复核，不代表完成", "验收标准用 task_get 取原文", event.detail}
					wants = append(wants, event.evidence...)
					for _, want := range wants {
						if !strings.Contains(text, want) {
							t.Errorf("review message lost %q:\n%s", want, text)
						}
					}
					for _, criterion := range criteria {
						if strings.Contains(text, criterion) {
							t.Errorf("review message repeats criterion %q:\n%s", criterion, text)
						}
					}
					// i18n-ignore: the old blanket completion claim must not return.
					if strings.Contains(text, "hub 判断做完了") {
						t.Errorf("a review wake still claims completion:\n%s", text)
					}
				})
			}
		})
	}
}

// Distinct questions stay distinct. Rebuilding the visible list from the delivered
// rows must be lossless as the ledger grows, including when numbering reaches 10.
func TestSupervisionDecisionDeltaSequence(t *testing.T) {
	for _, language := range []string{"English", "", "日本語"} { // i18n-ignore: prompt language selector
		t.Run(language, func(t *testing.T) {
			var seen SupervisionDecisions
			d := TodoDecisions{Title: "Review", Language: language}
			var fullBytes, deliveredBytes int
			for i := 1; i <= 27; i++ {
				card := fmt.Sprintf("card-%02d", i)
				row := TodoDecision{N: i, Question: fmt.Sprintf("question-%02d", i), Choice: fmt.Sprintf("choice-%02d", i),
					Reason: strings.Repeat("reason ", 60), Source: TodoDecisionCard, When: "12-01 09:00"}
				d.Decisions = append(d.Decisions, row)
				text := RenderSupervise(Supervise{Entries: []SuperviseEntry{{
					ID: "task", Title: d.Title, Kind: "ask", Decisions: RenderTodoDecisions(d),
					Asks: []SuperviseAsk{{ID: card, Text: "Please review " + card}},
				}}})
				got, next := SupervisionDecisionDelta(text, seen)
				if !strings.Contains(got, "interaction_id="+card) || !strings.Contains(got, "Please review "+card) ||
					!strings.Contains(got, fmt.Sprintf("%d. %s", i, row.Question)) || !strings.Contains(got, row.Choice) ||
					!strings.Contains(got, row.Reason) || strings.Count(got, "choice-") != 1 {
					t.Fatalf("round %d: lost a question, replayed history or changed the new decision: %s", i, got)
				}
				seen = next
				fullBytes += len(text)
				deliveredBytes += len(got)
			}
			t.Logf("27 requests: %d bytes with full history, %d delivered", fullBytes, deliveredBytes)
		})
	}
}

func TestSupervisionDecisionDeltaFallsBackToFull(t *testing.T) {
	a := TodoDecision{N: 1, Question: "Pick a color", Choice: "Green", Source: TodoDecisionCard}
	b := TodoDecision{N: 2, Question: "Pick a size", Choice: "Small"}
	renderRows := func(rows ...TodoDecision) string {
		return RenderTodoDecisions(TodoDecisions{Language: "English", Title: "Same title", Decisions: rows})
	}
	entry := SuperviseEntry{ID: "one", Kind: "ask", Decisions: renderRows(a, b)}
	wake := Supervise{PromptContextDedup: true, Entries: []SuperviseEntry{entry}}
	full := RenderSupervise(wake)
	_, seen := SupervisionDecisionDelta(full, SupervisionDecisions{})
	if got, _ := SupervisionDecisionDelta(full, seen); strings.Contains(got, a.Choice) || !strings.Contains(got, "Earlier decisions still apply.") {
		t.Fatalf("unchanged list should leave a reference: %s", got)
	}
	changed := a
	changed.Source = TodoDecisionAgent
	for name, modify := range map[string]func(*Supervise){
		"different task":     func(s *Supervise) { s.Entries[0].ID = "two" },
		"revoked":            func(s *Supervise) { s.Entries[0].Decisions = renderRows(a) },
		"changed provenance": func(s *Supervise) { s.Entries[0].Decisions = renderRows(changed, b) },
		"fresh":              func(s *Supervise) { s.Fresh = true },
		"unidentified":       func(s *Supervise) { s.Entries[0].ID = "" },
		"multiple tasks":     func(s *Supervise) { s.Entries = append(s.Entries, SuperviseEntry{ID: "two", Kind: "idle"}) },
		"quoted block":       func(s *Supervise) { s.Entries[0].Ask = entry.Decisions },
	} {
		t.Run(name, func(t *testing.T) {
			s := wake
			s.Entries = []SuperviseEntry{entry}
			modify(&s)
			text := RenderSupervise(s)
			if got, _ := SupervisionDecisionDelta(text, seen); got != text {
				t.Fatalf("unexpectedly reduced decision context: %s", got)
			}
		})
	}
}
