package ownerwords

import "testing"

func TestRelevantSupervisorCardIDs(t *testing.T) {
	billing := NewSupervisorCandidate("todo_billing_1", "Renew annual cloud billing contract", "Approve invoice payment for Q4", "Vendor invoice expires Friday", []string{"Approve invoice", "Defer renewal"})
	deploy := NewSupervisorCandidate("todo_deploy_2", "Rollback staging gateway deployment", "Switch traffic back to v2.4", "Elevated 502 errors on staging", []string{"Rollback now", "Keep watching"})

	// Unrelated bug report in main chat must match zero waiting cards.
	if got := RelevantSupervisorCardIDs("Let's review the queue deadlock bug in the runtime", []SupervisorCandidate{billing}); len(got) != 0 {
		t.Fatalf("unrelated English message matched %v, want empty", got)
	}
	// i18n-ignore: CJK unrelated topic fixture.
	if got := RelevantSupervisorCardIDs("顺便帮我查一下队列卡住和崩溃状态未清理的缺陷", []SupervisorCandidate{billing}); len(got) != 0 {
		t.Fatalf("unrelated CJK message matched %v, want empty", got)
	}

	// Explicit ID reference matches only the referenced card.
	got := RelevantSupervisorCardIDs("Hold off on todo_deploy_2 for now", []SupervisorCandidate{billing, deploy})
	if len(got) != 1 {
		t.Fatalf("explicit ID match = %v, want only todo_deploy_2", got)
	}
	if _, ok := got["todo_deploy_2"]; !ok {
		t.Fatalf("explicit ID match missing todo_deploy_2: %v", got)
	}

	// Topic match isolates only the matching card when multiple cards are open.
	got = RelevantSupervisorCardIDs("Please check the vendor invoice before we approve", []SupervisorCandidate{billing, deploy})
	if len(got) != 1 {
		t.Fatalf("topic match = %v, want only todo_billing_1", got)
	}
	if _, ok := got["todo_billing_1"]; !ok {
		t.Fatalf("topic match missing todo_billing_1: %v", got)
	}

	// Short explicit cues match when a single card is open, not when multiple cards are open.
	// i18n-ignore: CJK decision cue fixtures.
	for _, cue := range []string{"A", "option B", "let me think", "选A", "先等等", "暂缓"} {
		if single := RelevantSupervisorCardIDs(cue, []SupervisorCandidate{billing}); len(single) != 1 {
			t.Errorf("single-card cue %q matched %v, want 1", cue, single)
		}
		if multi := RelevantSupervisorCardIDs(cue, []SupervisorCandidate{billing, deploy}); len(multi) != 0 {
			t.Errorf("multi-card ambiguous cue %q matched %v, want 0", cue, multi)
		}
	}
}

func TestExplicitSupervisorReferenceOutranksSharedTopics(t *testing.T) {
	cards := []SupervisorCandidate{
		NewSupervisorCandidate("todo_one", "Database upgrade", "", "", nil),
		NewSupervisorCandidate("todo_one_more", "Database rollback", "", "", nil),
	}
	for _, text := range []string{"Database incident", "todo_one_missing database", "prefix_todo_one"} {
		if got := RelevantSupervisorCardIDs(text, cards); len(got) != 0 {
			t.Errorf("ambiguous %q targeted %v", text, got)
		}
	}
	for _, text := range []string{"TODO_ONE_MORE: database upgrade", "先处理todo_one_more，database rollback"} {
		got := RelevantSupervisorCardIDs(text, cards)
		if _, ok := got["todo_one_more"]; len(got) != 1 || !ok {
			t.Errorf("explicit %q targeted %v", text, got)
		}
	}
	got := RelevantSupervisorCardIDs("todo_one and todo_one_more", cards)
	if len(got) != 2 {
		t.Errorf("two explicit references selected %v", got)
	}
}

func TestRelevantSupervisorCardIDsIgnoresGenericCJKBigrams(t *testing.T) {
	card := NewSupervisorCandidate("todo_deploy", "发布部署修复", "请选择执行方式", "请确认只读任务的执行权限，继续处理部署失败", []string{"允许执行", "继续查询"})
	// i18n-ignore: ordinary Chinese supervisor chatter must not target a card from generic words alone.
	if got := RelevantSupervisorCardIDs("我确认一下这个任务，继续处理权限问题", []SupervisorCandidate{card}); len(got) != 0 {
		t.Fatalf("generic CJK chatter matched %v, want empty", got)
	}
	// i18n-ignore: a specific business phrase remains a valid topic signal.
	if got := RelevantSupervisorCardIDs("请继续处理部署失败", []SupervisorCandidate{card}); len(got) != 1 {
		t.Fatalf("specific CJK topic matched %v, want one card", got)
	}
}
