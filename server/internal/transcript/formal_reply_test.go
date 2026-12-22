package transcript

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// Synthetic rounds of #38608: which formal replies stay on the main timeline.

func turnClose(seq int, userItem string) proto.Item {
	return proto.Item{ID: "d" + itoaSeq(seq), Seq: seq, TS: reviewTS(seq), Role: "system", Kind: "turn_duration",
		TurnDuration: &proto.TurnDuration{DurationMS: 5, Source: "test", UserItemID: userItem}}
}

func supervisionNotice(seq int) proto.Item {
	it := bgUser(seq, "A background check reported in.", nil)
	it.Injected = &proto.Injected{Kind: proto.InjectedSystem, State: "supervise", Level: "triage", Line: "Check tasks"}
	return it
}

// interruptedOwnerTurn is an owner's turn with unmarked progress text, a failed call and its retry, then mid, then the
// final reply.
func interruptedOwnerTurn(mid proto.Item) []proto.Item {
	failed := bgResult(4, "read-1", "temporary failure")
	failed.IsError = true
	mid.Seq, mid.TS = 8, reviewTS(8)
	return []proto.Item{
		bgUser(1, "Compare the two sample reports.", nil),
		bgAssistantText(2, "Reading the first report."),
		bgCall(3, "read-1", "Bash", `{"command":"cat a"}`), failed,
		bgAssistantText(5, "Retrying the read."),
		bgCall(6, "read-2", "Bash", `{"command":"cat a"}`), bgResult(7, "read-2", "ok"),
		mid,
		bgCall(9, "read-3", "Bash", `{"command":"cat b"}`), bgResult(10, "read-3", "ok"),
		bgAssistantText(11, "The second report is newer; use that one."),
	}
}

func midTurnInputs() map[string]proto.Item {
	wake := proto.Item{ID: "wake", Role: "system", Kind: proto.KindNotice, Text: "Background command finished", Wake: true}
	queued := supervisionNotice(8)
	queued.Queued = true
	return map[string]proto.Item{
		"supervision":        supervisionNotice(8),
		"queued supervision": queued,
		"relay":              bgUser(8, "Relayed status.", &proto.MessageSource{Kind: proto.SourceConversation}),
		"notice":             bgUser(8, "A delivery was merged.", &proto.MessageSource{Kind: proto.SourceNotice}),
		"scheduled task":     bgUser(8, "Scheduled check.", &proto.MessageSource{Kind: proto.SourceScheduledTask}),
		"wake":               wake,
	}
}

func TestMidTurnInputKeepsTheOwnersReply(t *testing.T) {
	for name, mid := range midTurnInputs() {
		t.Run(name, func(t *testing.T) {
			items := interruptedOwnerTurn(mid)
			if rounds := partitionBackgroundRounds(items); len(rounds) != 1 {
				t.Fatalf("the owner's running turn was split into %d rounds", len(rounds))
			}
			if got := FoldBackground(items, BackgroundFoldOptions{}); len(got) != len(items) {
				t.Fatalf("the owner's turn was folded: %+v", got)
			}
			// An app that still splits at the input learns which reply to keep.
			if got := FormalReplies(items, true); !slices.Equal(got, []int{len(items) - 1}) {
				t.Fatalf("marked replies = %v, want the final one", got)
			}
		})
	}
}

func TestInputAfterTheOwnersTurnOpensItsOwnRound(t *testing.T) {
	quiet := []proto.Item{supervisionNotice(20), bgCall(21, "check", "Bash", `{}`), bgResult(22, "check", "ok")}
	turn := interruptedOwnerTurn(supervisionNotice(8))
	unanswered := slices.Clone(turn[:7])
	for name, tc := range map[string]struct {
		before []proto.Item
		rounds int
	}{
		"answered":                       {turn, 2},
		"closed without a reply":         {append(slices.Clone(unanswered), turnClose(12, "u1")), 2},
		"interrupted":                    {append(slices.Clone(unanswered), reviewItem("stop", 12, "system", proto.KindNotice, InterruptedNotice)), 2},
		"no work yet":                    {turn[:1], 2},
		"an earlier input's close comes": {append(slices.Clone(unanswered), turnClose(12, "u0")), 1},
	} {
		t.Run(name, func(t *testing.T) {
			items := append(slices.Clone(tc.before), quiet...)
			if rounds := partitionBackgroundRounds(items); len(rounds) != tc.rounds {
				t.Fatalf("rounds = %d, want %d", len(rounds), tc.rounds)
			}
			if folds := countBackgroundFolds(FoldBackground(items, BackgroundFoldOptions{})); folds != tc.rounds-1 {
				t.Fatalf("folds = %d, want %d", folds, tc.rounds-1)
			}
		})
	}
}

func finishCalls(seq int, receipt string, isError bool) []proto.Item {
	id := "finish-" + itoaSeq(seq)
	result := bgResult(seq+1, id, receipt)
	result.IsError = isError
	return []proto.Item{bgCall(seq, id, "mcp__persona__supervision_finish", `{"visibility":"silent"}`), result}
}

func TestOnlyAnExplicitQuietCloseFoldsAFormalReply(t *testing.T) {
	reply := bgAssistantText(12, "The sample comparison is ready for you.")
	quietRun := []proto.Item{bgCall(13, "quiet", "mcp__persona__schedule_run_quiet", `{}`), bgResult(14, "quiet", `{"quiet":true}`)}
	for name, tc := range map[string]struct {
		tail  []proto.Item
		folds bool
	}{
		"reply alone":               {nil, false},
		"silent finish":             {finishCalls(13, `{"visibility":"silent"}`, false), true},
		"refused silent finish":     {finishCalls(13, `{"error":"refused"}`, true), false},
		"no-op silent finish":       {finishCalls(13, `{"visibility":"silent","noop":true}`, false), false},
		"downgraded silent finish":  {finishCalls(13, `{"visibility":"silent","downgraded":true}`, false), false},
		"quiet scheduled run":       {quietRun, true},
		"placeholder after a reply": {[]proto.Item{bgAssistantText(13, "No response requested.")}, false},
	} {
		for _, kind := range []string{proto.SourceSupervision, proto.SourceConversation, proto.SourceNotice, proto.SourceScheduledTask, proto.SourcePatrol} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				items := append([]proto.Item{bgUser(10, "Automated input.", &proto.MessageSource{Kind: kind, Title: "routine"}), reply}, tc.tail...)
				if got := countBackgroundFolds(FoldBackground(items, BackgroundFoldOptions{})) == 1; got != tc.folds {
					t.Fatalf("folded = %v, want %v", got, tc.folds)
				}
				marked := MarkFormalReplies(items, true)
				if marked[1].SupervisionUser == tc.folds {
					t.Fatalf("marked = %v for a round that folds = %v", marked[1].SupervisionUser, tc.folds)
				}
				if items[1].SupervisionUser {
					t.Fatal("marking changed its input")
				}
			})
		}
	}
}

func TestSilentRoundInsideAnUnansweredOwnerTurnStillFolds(t *testing.T) {
	items := append(slices.Clone(interruptedOwnerTurn(supervisionNotice(8))[:7]), supervisionNotice(8))
	items = append(items, finishCalls(9, `{"visibility":"silent"}`, false)...)
	if folds := countBackgroundFolds(FoldBackground(items, BackgroundFoldOptions{})); folds != 1 {
		t.Fatalf("silent supervision folds = %d, want 1", folds)
	}
	// Words written after that receipt answer the owner, whose turn had none yet.
	items = append(items, bgAssistantText(11, "Both reports agree."))
	if folds := countBackgroundFolds(FoldBackground(items, BackgroundFoldOptions{})); folds != 0 {
		t.Fatalf("the owner's answer was folded")
	}
	if got := FormalReplies(items, true); !slices.Equal(got, []int{len(items) - 1}) {
		t.Fatalf("marked replies = %v", got)
	}
}

func TestFormalRepliesWaitForAnUnsettledRound(t *testing.T) {
	items := []proto.Item{bgUser(10, "Relayed status.", &proto.MessageSource{Kind: proto.SourceConversation}), bgAssistantText(11, "Checking.")}
	if got := FormalReplies(items, false); got != nil {
		t.Fatalf("a running round's latest words were marked: %v", got)
	}
	if got := FormalReplies(append(items, turnClose(12, "u10")), false); !slices.Equal(got, []int{1}) {
		t.Fatalf("closed round marks = %v, want its reply", got)
	}
	if got := FormalReplies(append(items, bgUser(12, "Next question", nil)), false); !slices.Equal(got, []int{1}) {
		t.Fatalf("marks after the next input = %v, want the earlier reply", got)
	}
	if got := FormalReplies([]proto.Item{bgUser(1, "Question", nil), bgAssistantText(2, "Answer")}, true); got != nil {
		t.Fatalf("an owner's own round needs no mark: %v", got)
	}
}

// interjectedTurn is an owner's exchange that was interrupted, went on with a message typed while it worked, took in a
// supervision message, then a queued message of the owner's, and ended with one formal reply.
func interjectedTurn(supervision proto.Item) []proto.Item {
	failed := bgResult(3, "edit-1", "the call was stopped")
	failed.IsError = true
	supervision.Seq, supervision.TS = 8, reviewTS(8)
	typed, queued := bgUser(5, "Use the second sample instead.", nil), bgUser(9, "Also list what changed.", nil)
	typed.ClientMsgID = "client-typed"
	queued.ClientMsgID, queued.Queued = "client-queued", true
	return []proto.Item{
		bgUser(1, "Update the sample report.", nil),
		bgCall(2, "edit-1", "Edit", `{}`), failed,
		reviewItem("stopped", 4, "system", proto.KindNotice, InterruptedNotice),
		typed,
		bgCall(6, "read-1", "Read", `{}`), bgResult(7, "read-1", "ok"),
		supervision,
		queued,
		bgCall(10, "read-2", "Read", `{}`), bgResult(11, "read-2", "ok"),
		bgAssistantText(12, "The report now uses the second sample; two lines changed."),
	}
}

func TestInterjectedTurnKeepsEveryOwnerMessageAndTheReply(t *testing.T) {
	keep := []string{"Update the sample report.", "Use the second sample instead.", "Also list what changed.", "The report now uses the second sample; two lines changed."}
	for name, mid := range midTurnInputs() {
		for _, closed := range []bool{false, true} {
			items := interjectedTurn(mid)
			if closed {
				items = append(items, turnClose(13, "u9"))
			}
			t.Run(name, func(t *testing.T) {
				live := TailRoundLive(items)
				if live == closed {
					t.Fatalf("live = %v for closed = %v", live, closed)
				}
				page := FoldBackground(items, NewBackgroundFoldOptions(nil, live))
				if countBackgroundFolds(page) != 0 {
					t.Fatalf("part of the owner's exchange was folded: %+v", page)
				}
				page = FoldWorkLatest(MarkFormalReplies(page, !live))
				var ids []string
				for _, it := range page {
					if it.ClientMsgID != "" {
						ids = append(ids, it.ClientMsgID)
					}
				}
				if !slices.Equal(ids, []string{"client-typed", "client-queued"}) {
					t.Fatalf("sent messages on the page = %v", ids) // an app takes a missing one for undelivered
				}
				// conversation_read writes out a raw window of whole prompts, two unless asked for more. A relay, notice
				// or scheduled task counts as one, so with it the window opens at the typed message; supervision and
				// wakes do not. Nothing between the window's start and the reply is ever left out.
				want := map[int][]string{2: keep, 3: keep}
				if IsPagePrompt(items[7]) {
					want[2] = keep[1:]
				}
				for turns, texts := range want {
					start, _, _ := ScanBackgroundTurnWindow(items, turns, 0)
					read := textfmt.FormatTranscriptRead("head", items[start:], false, 0, 0, "", nil, nil)
					for _, text := range texts {
						if !strings.Contains(read, text) {
							t.Fatalf("conversation_read of %d turns left out %q:\n%s", turns, text, read)
						}
					}
				}
			})
		}
	}
}

func quietRunCalls(seq int) []proto.Item {
	id := "quiet-" + itoaSeq(seq)
	return []proto.Item{bgCall(seq, id, "mcp__persona__schedule_run_quiet", `{}`), bgResult(seq+1, id, `{"quiet":true}`)}
}

func TestQuietScheduledRunInsideAnUnansweredOwnerTurnStillFolds(t *testing.T) {
	run := bgUser(8, "Scheduled check.", &proto.MessageSource{Kind: proto.SourceScheduledTask, Title: "routine"})
	items := append(slices.Clone(interruptedOwnerTurn(run)[:8]), quietRunCalls(9)...)
	if folds := countBackgroundFolds(FoldBackground(items, BackgroundFoldOptions{})); folds != 1 {
		t.Fatalf("quiet scheduled run folds = %d, want 1", folds)
	}
	items = append(items, bgAssistantText(11, "Both reports agree."))
	if folds := countBackgroundFolds(FoldBackground(items, BackgroundFoldOptions{})); folds != 0 {
		t.Fatal("the owner's answer after the quiet run was folded")
	}
}

func TestFormalRepliesAfterAPlaceholderJudgeTheRoundAlone(t *testing.T) {
	fold := proto.Item{ID: "fold", Seq: 1, Role: "assistant", Kind: proto.KindFold, Fold: &proto.Fold{Scope: proto.FoldScopeBackground, Items: 2, ThroughSeq: 2}}
	silent := append([]proto.Item{fold, supervisionNotice(3), bgAssistantText(4, "Nothing to report.")}, finishCalls(5, `{"visibility":"silent"}`, false)...)
	if got := FormalReplies(silent, true); got != nil {
		t.Fatalf("a silent round after a placeholder was marked: %v", got)
	}
	if got := FormalReplies([]proto.Item{fold, supervisionNotice(3), bgAssistantText(4, "The sample is ready.")}, true); !slices.Equal(got, []int{2}) {
		t.Fatalf("marked replies = %v, want the round's own", got)
	}
}

// A running supervision round may still finish silently, and a page before a cursor may end inside one.
func TestFoldNodePageMarksOnlySettledReplies(t *testing.T) {
	round := []proto.Item{supervisionNotice(3), bgAssistantText(4, "Checking the task.")}
	closed := append(slices.Clone(round), turnClose(5, "u3"))
	compacted := append(slices.Clone(round), proto.Item{ID: "c5", Seq: 5, TS: reviewTS(5), Kind: proto.KindNotice, Compact: &proto.Compact{}})
	for name, tc := range map[string]struct {
		page   []proto.Item
		before int
		want   bool
	}{
		"running":                 {round, 0, false},
		"closed":                  {closed, 0, true},
		"closed before a cursor":  {closed, 40, true},
		"cut off by the cursor":   {round, 5, false},
		"compacted at the cursor": {compacted, 40, false},
		"compacted":               {compacted, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			got := FoldNodePage(nil, tc.page, json.RawMessage(`{"fold_background":true,"turns":5}`), false, tc.before, nil)
			if len(got) != len(tc.page) || got[1].SupervisionUser != tc.want {
				t.Fatalf("marked = %v, want %v: %+v", got[1].SupervisionUser, tc.want, got)
			}
		})
	}
}
