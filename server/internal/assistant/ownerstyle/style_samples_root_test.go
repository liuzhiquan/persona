//go:build !assistant_shard || assistant_conversation

package ownerstyle

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistant/outboundvoice"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestOwnerStyleSamplesSelfPollutionAndBoundedLookback(t *testing.T) {
	ctx := context.Background()
	h, e, ledger := newOwnerStyleHub(t)

	zone := e.Store.Zone()
	now := time.Now().In(zone)
	dayAt := func(daysAgo, hour, minute int) time.Time {
		d := now.AddDate(0, 0, -daysAgo)
		return time.Date(d.Year(), d.Month(), d.Day(), hour, minute, 0, 0, zone)
	}

	sc := kb.SourceChat{ID: "f_team", Name: "Release Chat", Kind: "group"}
	src := ownerStyleKBSource{name: "lark"}

	// Build 15 recent isMine messages where 12 are Agent-sent (via exact message_ref,
	// text/time fallback without ref, recalled ledger row, and cross-connector larkcli),
	// interspersed with bot/colleague messages, noise/PII, and pure human messages across days.
	msgs := []kb.SourceMessage{
		// Day -4: older pure human messages (3 messages; lookback should reach them cleanly).
		{ID: "h_old_1", At: dayAt(4, 9, 10), Text: "收到，下午我过一遍单测", Mine: true},    // i18n-ignore: test fixture
		{ID: "h_old_2", At: dayAt(4, 10, 20), Text: "先别急着合，等压测结果出来", Mine: true}, // i18n-ignore: test fixture
		{ID: "h_old_3", At: dayAt(4, 11, 30), Text: "行，那按这个方案走吧", Mine: true},    // i18n-ignore: test fixture

		// Day -3: 2 pure human messages + noise/PII/duplicates that must be filtered out.
		{ID: "h_noise_url", At: dayAt(3, 9, 0), Text: "https://example.com/only-link", Mine: true},
		{ID: "h_noise_json", At: dayAt(3, 9, 2), Text: `{"status":"ok","count":3}`, Mine: true},
		{ID: "h_noise_code", At: dayAt(3, 9, 4), Text: "```go\nfmt.Println(1)\n```", Mine: true},
		{ID: "h_noise_pii", At: dayAt(3, 9, 6), Text: "测试 key: sk-proj-abcdef1234567890abcd", Mine: true}, // i18n-ignore: test fixture
		{ID: "h_noise_punct", At: dayAt(3, 9, 8), Text: "???", Mine: true},
		{ID: "h_mid_1", At: dayAt(3, 14, 0), Text: "刚看了下日志，应该是缓存过期了", Mine: true},  // i18n-ignore: test fixture
		{ID: "h_mid_2", At: dayAt(3, 15, 0), Text: "可以，帮我拉个群聊下细节", Mine: true},     // i18n-ignore: test fixture
		{ID: "h_mid_2_dup", At: dayAt(3, 15, 1), Text: "可以，帮我拉个群聊下细节", Mine: true}, // i18n-ignore: test fixture

		// Day -2: 4 Agent-sent isMine messages + 1 pure human message + 1 colleague message.
		{ID: "agent_ref_1", At: dayAt(2, 10, 0), Text: "好的，我已经帮您确认了相关事项，稍后同步。", Mine: true},                    // i18n-ignore: test fixture
		{ID: "agent_ref_2", At: dayAt(2, 10, 5), Text: "您好，这边已经处理完毕，请查收。", Mine: true},                         // i18n-ignore: test fixture
		{ID: "other_1", At: dayAt(2, 10, 10), SenderID: "u_bob", SenderName: "Bob", Text: "好嘞辛苦", Mine: false}, // i18n-ignore: test fixture
		{ID: "agent_ref_3", At: dayAt(2, 11, 0), Text: "收到，感谢您的反馈，我会尽快跟进。", Mine: true},                        // i18n-ignore: test fixture
		{ID: "agent_ref_4", At: dayAt(2, 12, 0), Text: "已为您更新状态，如有问题请随时告知。", Mine: true},                       // i18n-ignore: test fixture
		{ID: "h_d2_1", At: dayAt(2, 16, 0), Text: "OK，晚点我直接改掉", Mine: true},                                    // i18n-ignore: test fixture

		// Day -1: 4 Agent-sent isMine messages (2 via ref, 1 via text/time fallback without ref,
		// 1 recalled) + 1 pure human message that shares text with a different-ref agent msg!
		{ID: "agent_ref_5", At: dayAt(1, 9, 0), Text: "您好，请问有什么可以帮您？", Mine: true},     // i18n-ignore: test fixture
		{ID: "agent_ref_6", At: dayAt(1, 9, 10), Text: "好的，我这边马上安排处理。", Mine: true},    // i18n-ignore: test fixture
		{ID: "agent_noref_7", At: dayAt(1, 10, 0), Text: "非常感谢，已经同步给团队了。", Mine: true}, // i18n-ignore: test fixture
		{ID: "agent_recalled_8", At: dayAt(1, 11, 0), Text: "撤回的机器人草稿内容。", Mine: true}, // i18n-ignore: test fixture
		{ID: "h_d1_1", At: dayAt(1, 14, 0), Text: "嗯嗯，这周先这样定吧", Mine: true},            // i18n-ignore: test fixture
		// Same-namespace different MessageRef must NOT falsely exclude this pure human line:
		{ID: "agent_ref_same_text", At: dayAt(1, 15, 0), Text: "没问题，晚点对一下", Mine: true}, // i18n-ignore: test fixture
		{ID: "human_diff_ref", At: dayAt(1, 15, 1), Text: "没问题，晚点对一下", Mine: true},      // i18n-ignore: test fixture

		// Day 0 (today): 4 Agent-sent isMine messages (incl. cross-connector larkcli -> lark gateway)
		// + bot message + 1 pure human message with attachment marker.
		{ID: "bot_1", At: dayAt(0, 9, 0), SenderID: "bot_ci", SenderName: "CI Bot", Text: "Build green", Mine: false},
		{ID: "agent_ref_9", At: dayAt(0, 9, 10), Text: "archived rendering differs from ledger", Mine: true},
		{ID: "agent_larkcli_10", At: dayAt(0, 9, 20), Text: "好的，我这边已通过 CLI 通道同步进展。", Mine: true}, // i18n-ignore: test fixture
		{ID: "agent_ref_11", At: dayAt(0, 9, 30), Text: "您好，请查收最新排期表。", Mine: true},              // i18n-ignore: test fixture
		{ID: "agent_ref_12", At: dayAt(0, 9, 40), Text: "已确认完成，欢迎随时沟通。", Mine: true},             // i18n-ignore: test fixture
		{ID: "h_today_1", At: dayAt(0, 10, 0), Text: "看到了，先放着我一会弄 [附件]", Mine: true},             // i18n-ignore: test fixture
	}

	if _, err := e.Ingest(ctx, src, sc, msgs); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	recalledAt := dayAt(1, 11, 2)
	ledger.addSent(
		// Exact ref matches (including one where archived text differs from ledger text!)
		db.SentAsUser{ID: 1, At: dayAt(2, 10, 0), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "好的，我已经帮您确认了相关事项，稍后同步。", MessageRef: "agent_ref_1"}, // i18n-ignore: test fixture
		db.SentAsUser{ID: 2, At: dayAt(2, 10, 5), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "您好，这边已经处理完毕，请查收。", MessageRef: "agent_ref_2"},      // i18n-ignore: test fixture
		db.SentAsUser{ID: 3, At: dayAt(2, 11, 0), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "收到，感谢您的反馈，我会尽快跟进。", MessageRef: "agent_ref_3"},     // i18n-ignore: test fixture
		db.SentAsUser{ID: 4, At: dayAt(2, 12, 0), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "已为您更新状态，如有问题请随时告知。", MessageRef: "agent_ref_4"},    // i18n-ignore: test fixture
		db.SentAsUser{ID: 5, At: dayAt(1, 9, 0), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "您好，请问有什么可以帮您？", MessageRef: "agent_ref_5"},          // i18n-ignore: test fixture
		db.SentAsUser{ID: 6, At: dayAt(1, 9, 10), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "好的，我这边马上安排处理。", MessageRef: "agent_ref_6"},         // i18n-ignore: test fixture
		// Missing message_ref -> text/timestamp fallback match!
		db.SentAsUser{ID: 7, At: dayAt(1, 10, 0).Add(30 * time.Second), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "非常感谢，已经同步给团队了。"}, // i18n-ignore: test fixture
		// Recalled row -> still excluded!
		db.SentAsUser{ID: 8, At: dayAt(1, 11, 0), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "撤回的机器人草稿内容。", MessageRef: "agent_recalled_8", RecalledAt: &recalledAt}, // i18n-ignore: test fixture
		// Exact ref with same-text human sibling (human_diff_ref must survive!)
		db.SentAsUser{ID: 9, At: dayAt(1, 15, 0), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "没问题，晚点对一下", MessageRef: "agent_ref_same_text"}, // i18n-ignore: test fixture
		// Exact ref beats text mismatch:
		db.SentAsUser{ID: 10, At: dayAt(0, 9, 10), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "completely different ledger text", MessageRef: "agent_ref_9"},
		// Cross-connector larkcli (oc_ chat, om_ ref) -> archived in lark gateway (f_team):
		db.SentAsUser{ID: 11, At: dayAt(0, 9, 20).Add(15 * time.Second), Connector: "larkcli", Target: json.RawMessage(`{"chat":"oc_team_alias","identity":"user"}`), Text: "好的，我这边已通过 CLI 通道同步进展。", MessageRef: "om_cli_10"},                                                                  // i18n-ignore: test fixture
		db.SentAsUser{ID: 12, At: dayAt(0, 9, 30), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "您好，请查收最新排期表。", MessageRef: "agent_ref_11"},                                                                                                                          // i18n-ignore: test fixture
		db.SentAsUser{ID: 13, At: dayAt(0, 9, 40), Connector: "lark", Target: json.RawMessage(`{"chat":"f_team"}`), Text: "已确认完成，欢迎随时沟通。", MessageRef: "agent_ref_12"},                                                                                                                         // i18n-ignore: test fixture
		db.SentAsUser{ID: 14, At: dayAt(1, 14, 0).Add(10 * time.Second), Connector: "larkcli", Target: json.RawMessage(`{"chat":"oc_team_alias","identity":"bot"}`), LetThrough: json.RawMessage(`{"kind":"card","selected_sender":"larkcli:bot","edited_from":"draft"}`), Text: "嗯嗯，这周先这样定吧"}, // i18n-ignore: test fixture
	)

	got := h.Service.ownerstyle().StyleSamplesIn(ctx, "lark", "f_team")
	want := []string{
		"先别急着合，等压测结果出来",   // i18n-ignore: test fixture
		"行，那按这个方案走吧",      // i18n-ignore: test fixture
		"刚看了下日志，应该是缓存过期了", // i18n-ignore: test fixture
		"可以，帮我拉个群聊下细节",    // i18n-ignore: test fixture
		"OK，晚点我直接改掉",      // i18n-ignore: test fixture
		"嗯嗯，这周先这样定吧",      // i18n-ignore: test fixture
		"没问题，晚点对一下",       // i18n-ignore: test fixture
		"看到了，先放着我一会弄",     // i18n-ignore: test fixture
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ownerStyleSamples:\n got = %#v\nwant = %#v", got, want)
	}
	// Batched ledger reads (5 days in batch 1, one read per Lark connector); a mention's card counts the same 5 days.
	if reads, days := ledger.reads.Load(), h.Service.ownerstyle().ChatDays(ctx, []string{"lark"}, "f_team", assistantwire.ToneChatGroup); reads > 3 || days == nil || *days != 5 {
		t.Fatalf("expected batched ledger reads <= 3, got %d; owner days %v, want 5", reads, days)
	}
}

func TestOwnerStyleSamplesCapsAndBounds(t *testing.T) {
	ctx := context.Background()
	h, e, _ := newOwnerStyleHub(t)

	zone := e.Store.Zone()
	now := time.Now().In(zone)
	sc := kb.SourceChat{ID: "c_caps", Name: "Long Chat", Kind: "group"}
	src := ownerStyleKBSource{name: "telegram"}

	// Seed 10 long pure human messages (each 300 runes) across 10 recent days + 1 very old day beyond 30-day cap.
	var msgs []kb.SourceMessage
	for d := 0; d < 10; d++ {
		at := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, zone).AddDate(0, 0, -d)
		msgs = append(msgs, kb.SourceMessage{
			ID: fmt.Sprintf("long_%d", d), At: at, Text: fmt.Sprintf("Sample %d: %s", d, strings.Repeat("word ", 70)),
			Mine: true,
		})
	}
	if _, err := e.Ingest(ctx, src, sc, msgs); err != nil {
		t.Fatal(err)
	}

	got := h.Service.ownerstyle().StyleSamplesIn(ctx, "telegram", "c_caps")
	if len(got) < StyleSamplesMin || len(got) > StyleSamplesTarget {
		t.Fatalf("got %d samples, want [%d, %d]", len(got), StyleSamplesMin, StyleSamplesTarget)
	}
	totalRunes := 0
	for i, s := range got {
		r := utf8.RuneCountInString(s)
		if r > StyleSampleMaxRunes {
			t.Errorf("sample %d exceeded per-sample cap (%d > %d)", i, r, StyleSampleMaxRunes)
		}
		totalRunes += r
	}
	if totalRunes > StyleSamplesTotalRunes {
		t.Fatalf("total runes %d exceeded budget %d", totalRunes, StyleSamplesTotalRunes)
	}

	// Verify batch-2 lookback when the newest 8 active days are 100% Agent-sent.
	t.Run("multi_batch_lookback_past_agent_dominated_week", func(t *testing.T) {
		h2, e2, ledger2 := newOwnerStyleHub(t)
		z2 := e2.Store.Zone()
		now2 := time.Now().In(z2)
		sc2 := kb.SourceChat{ID: "c_batch2", Name: "Batch2", Kind: "group"}
		src2 := ownerStyleKBSource{name: "telegram"}
		var batchMsgs []kb.SourceMessage
		for d := 0; d < 8; d++ {
			at := time.Date(now2.Year(), now2.Month(), now2.Day(), 10, 0, 0, 0, z2).AddDate(0, 0, -d)
			ref := fmt.Sprintf("ag_%d", d)
			text := fmt.Sprintf("Automated status update day %d.", d)
			batchMsgs = append(batchMsgs, kb.SourceMessage{ID: ref, At: at, Text: text, Mine: true})
			ledger2.addSent(db.SentAsUser{
				ID: int64(d + 1), At: at, Connector: "telegram",
				Target: json.RawMessage(`{"chat":"c_batch2"}`), Text: text, MessageRef: ref,
			})
		}
		var wantOlder []string
		for d := 12; d >= 8; d-- {
			at := time.Date(now2.Year(), now2.Month(), now2.Day(), 10, 0, 0, 0, z2).AddDate(0, 0, -d)
			text := fmt.Sprintf("Human note from day %d, looks good", d)
			batchMsgs = append(batchMsgs, kb.SourceMessage{ID: fmt.Sprintf("hm_%d", d), At: at, Text: text, Mine: true})
			wantOlder = append(wantOlder, text)
		}
		if _, err := e2.Ingest(ctx, src2, sc2, batchMsgs); err != nil {
			t.Fatal(err)
		}
		got2 := h2.Service.ownerstyle().StyleSamplesIn(ctx, "telegram", "c_batch2")
		if !slices.Equal(got2, wantOlder) {
			t.Fatalf("batch-2 lookback:\n got = %#v\nwant = %#v", got2, wantOlder)
		}
		if reads := ledger2.reads.Load(); reads != 2 {
			t.Fatalf("expected 2 batched ledger queries across 13 days, got %d", reads)
		}
	})

	// P0-2: Calendar cutoff drops files older than 30 days and clamps to sent_ledger_days - 1.
	t.Run("calendar_floor_30d_and_short_sent_ledger_days_clamping", func(t *testing.T) {
		h3, e3, _ := newOwnerStyleHub(t)
		z3 := e3.Store.Zone()
		now3 := time.Now().In(z3)
		sc3 := kb.SourceChat{ID: "c_old_only", Name: "Old", Kind: "group"}
		src3 := ownerStyleKBSource{name: "telegram"}
		if _, err := e3.Ingest(ctx, src3, sc3, []kb.SourceMessage{
			{ID: "ancient_1", At: time.Date(now3.Year(), now3.Month(), now3.Day(), 10, 0, 0, 0, z3).AddDate(0, 0, -35), Text: "太久以前的历史消息不应采纳", Mine: true}, // i18n-ignore: test fixture
		}); err != nil {
			t.Fatal(err)
		}
		if got3 := h3.Service.ownerstyle().StyleSamplesIn(ctx, "telegram", "c_old_only"); len(got3) != 0 {
			t.Fatalf("messages older than 30d must be excluded, got %#v", got3)
		}

		// With sent_ledger_days = 5, cutoff clamps to 4 days (messages from 6 days ago must be dropped, 2 days ago kept).
		sc4 := kb.SourceChat{ID: "c_short_ledger", Name: "ShortLedger", Kind: "group"}
		if _, err := e3.Ingest(ctx, src3, sc4, []kb.SourceMessage{
			{ID: "pruned_1", At: time.Date(now3.Year(), now3.Month(), now3.Day(), 10, 0, 0, 0, z3).AddDate(0, 0, -6), Text: "已超裁剪窗口的消息不能用", Mine: true}, // i18n-ignore: test fixture
			{ID: "fresh_1", At: time.Date(now3.Year(), now3.Month(), now3.Day(), 10, 0, 0, 0, z3).AddDate(0, 0, -2), Text: "窗口内的手打消息保留", Mine: true},    // i18n-ignore: test fixture
		}); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(t.TempDir(), "manager.json")
		if err := os.WriteFile(cfgPath, []byte(`{"sent_ledger_days":5}`), 0o600); err != nil {
			t.Fatal(err)
		}
		h3.Service.repositoryConfig = cfgPath
		got4 := h3.Service.ownerstyle().StyleSamplesIn(ctx, "telegram", "c_short_ledger")
		want4 := []string{"窗口内的手打消息保留"} // i18n-ignore: test fixture
		if !slices.Equal(got4, want4) {
			t.Fatalf("short sent_ledger_days=5 samples = %#v, want %#v", got4, want4)
		}

		// sent_ledger_days = 1 cannot guarantee even 1 full local calendar day survived pruning -> fail safe (nil).
		if err := os.WriteFile(cfgPath, []byte(`{"sent_ledger_days":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if got5 := h3.Service.ownerstyle().StyleSamplesIn(ctx, "telegram", "c_short_ledger"); len(got5) != 0 {
			t.Fatalf("sent_ledger_days=1 must fail safe, got %#v", got5)
		}
	})

	// P1-6: Oversized > 2 MiB day file is skipped before reading into memory without blocking older normal days.
	t.Run("oversized_day_file_skipped_via_stat_precheck", func(t *testing.T) {
		h4, e4, _ := newOwnerStyleHub(t)
		z4 := e4.Store.Zone()
		now4 := time.Now().In(z4)
		sc4 := kb.SourceChat{ID: "c_bigday", Name: "BigDay", Kind: "group"}
		src4 := ownerStyleKBSource{name: "telegram"}
		yesterday := time.Date(now4.Year(), now4.Month(), now4.Day(), 11, 0, 0, 0, z4).AddDate(0, 0, -1)
		today := time.Date(now4.Year(), now4.Month(), now4.Day(), 11, 0, 0, 0, z4)
		if _, err := e4.Ingest(ctx, src4, sc4, []kb.SourceMessage{
			{ID: "y1", At: yesterday, Text: "昨天的正常手打消息", Mine: true}, // i18n-ignore: test fixture
			{ID: "t1", At: today, Text: "今天被膨胀日志覆盖的文件", Mine: true},  // i18n-ignore: test fixture
		}); err != nil {
			t.Fatal(err)
		}
		todayPath := filepath.Join(e4.Store.Dir, kb.KindChat, kb.ChatID("telegram", "c_bigday"), "messages", today.Format("2006-01-02")+".md")
		bigContent := "- 11:00 我: " + strings.Repeat("x", StyleScanBytes+1024) + "\n" // i18n-ignore: test fixture
		if err := os.WriteFile(todayPath, []byte(bigContent), 0o600); err != nil {
			t.Fatal(err)
		}
		got := h4.Service.ownerstyle().StyleSamplesIn(ctx, "telegram", "c_bigday")
		want := []string{"昨天的正常手打消息"} // i18n-ignore: test fixture
		if !slices.Equal(got, want) {
			t.Fatalf("oversized day skip = %#v, want %#v", got, want)
		}
	})

	// P2-8: Repeated short replies on the same day do not trigger early break or swallow earlier distinct samples.
	t.Run("same_day_repeated_messages_do_not_break_early", func(t *testing.T) {
		h5, e5, _ := newOwnerStyleHub(t)
		z5 := e5.Store.Zone()
		now5 := time.Now().In(z5)
		base := time.Date(now5.Year(), now5.Month(), now5.Day(), 9, 0, 0, 0, z5)
		sc5 := kb.SourceChat{ID: "c_repeats", Name: "Repeats", Kind: "group"}
		msgs := []kb.SourceMessage{
			{ID: "d1", At: base, Text: "上午第一条不同的手打消息", Mine: true},                  // i18n-ignore: test fixture
			{ID: "d2", At: base.Add(time.Minute), Text: "上午第二条不同的手打消息", Mine: true}, // i18n-ignore: test fixture
		}
		for i := range 9 {
			msgs = append(msgs, kb.SourceMessage{
				ID:   fmt.Sprintf("rep_%d", i),
				At:   base.Add(time.Duration(10+i) * time.Minute),
				Text: "收到", // i18n-ignore: test fixture
				Mine: true,
			})
		}
		if _, err := e5.Ingest(ctx, ownerStyleKBSource{name: "telegram"}, sc5, msgs); err != nil {
			t.Fatal(err)
		}
		got := h5.Service.ownerstyle().StyleSamplesIn(ctx, "telegram", "c_repeats")
		want := []string{"上午第一条不同的手打消息", "上午第二条不同的手打消息", "收到"} // i18n-ignore: test fixture
		if !slices.Equal(got, want) {
			t.Fatalf("same-day repeat dedupe = %#v, want %#v", got, want)
		}
	})
}

func TestOwnerStyleSamplesFailOpen(t *testing.T) {
	ctx := context.Background()

	t.Run("cold_or_unknown_conversation", func(t *testing.T) {
		h, _, _ := newOwnerStyleHub(t)
		if got := h.Service.ownerstyle().StyleSamplesIn(ctx, "lark", "unknown_feed"); len(got) != 0 {
			t.Fatalf("want nil for unknown chat, got %v", got)
		}
	})

	t.Run("store_without_ledger_fails_safe", func(t *testing.T) {
		h, e := newInboxHubKB(t)
		now := time.Now().In(e.Store.Zone())
		if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, kb.SourceChat{ID: "f_no_ledger", Name: "G", Kind: "group"}, []kb.SourceMessage{
			{ID: "m1", At: now, Text: "手打消息", Mine: true}, // i18n-ignore: test fixture
		}); err != nil {
			t.Fatal(err)
		}
		if got := h.Service.ownerstyle().StyleSamplesIn(ctx, "lark", "f_no_ledger"); len(got) != 0 {
			t.Fatalf("store without ledger must omit samples, got %v", got)
		}
	})

	t.Run("ledger_error_fails_open", func(t *testing.T) {
		h, e, ledger := newOwnerStyleHub(t)
		now := time.Now().In(e.Store.Zone())
		if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, kb.SourceChat{ID: "f_err", Name: "G", Kind: "group"}, []kb.SourceMessage{
			{ID: "m1", At: now, Text: "手打消息一条", Mine: true}, // i18n-ignore: test fixture
		}); err != nil {
			t.Fatal(err)
		}
		ledger.fail = true
		if got := h.Service.ownerstyle().StyleSamplesIn(ctx, "lark", "f_err"); len(got) != 0 {
			t.Fatalf("ledger error must return nil, got %v", got)
		}
	})

	t.Run("ledger_timeout_fails_open", func(t *testing.T) {
		h, e, ledger := newOwnerStyleHub(t)
		now := time.Now().In(e.Store.Zone())
		if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, kb.SourceChat{ID: "f_slow", Name: "G", Kind: "group"}, []kb.SourceMessage{
			{ID: "m1", At: now, Text: "手打消息一条", Mine: true}, // i18n-ignore: test fixture
		}); err != nil {
			t.Fatal(err)
		}
		orig := *StyleLookupTimeout()
		*StyleLookupTimeout() = 25 * time.Millisecond
		t.Cleanup(func() { *StyleLookupTimeout() = orig })
		ledger.delay = 200 * time.Millisecond
		if got := h.Service.ownerstyle().StyleSamplesIn(ctx, "lark", "f_slow"); len(got) != 0 {
			t.Fatalf("timed-out ledger must return nil, got %v", got)
		}
	})
}

func TestOwnerStyleColdStartFallbackThresholds(t *testing.T) {
	ctx := context.Background()
	h, e, ledger := newOwnerStyleHub(t)
	now := time.Now().In(e.Store.Zone())

	// 1. True cold start (no KB chat exists yet): direct ou_ user ID and direct mail address
	//    match exact kb.Person communication_style.
	if err := e.Store.PutPerson(&kb.Person{
		ID: kb.PersonID("larksync", "ou_cold_alice"), Source: "larksync", SourceID: "ou_cold_alice", Name: "Alice",
		CommunicationStyle: "短句直说，不客套", // i18n-ignore: test fixture
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.PutPerson(&kb.Person{
		ID: kb.PersonID("mail", "alice@example.com"), Source: "mail", SourceID: "alice@example.com", Name: "Alice",
		CommunicationStyle: "Concise bullets, direct sign-off.",
	}); err != nil {
		t.Fatal(err)
	}

	gTrueColdLark := h.Service.ownerstyle().StyleGuidanceIn(ctx, "larkcli", "ou_cold_alice")
	if len(gTrueColdLark.Samples) != 0 || gTrueColdLark.Profile != "短句直说，不客套" { // i18n-ignore: test fixture
		t.Fatalf("true cold start lark ou_: got %+v", gTrueColdLark)
	}
	gTrueColdMail := h.Service.ownerstyle().StyleGuidanceIn(ctx, "mail", "alice@example.com")
	if len(gTrueColdMail.Samples) != 0 || gTrueColdMail.Profile != "Concise bullets, direct sign-off." {
		t.Fatalf("true cold start mail: got %+v", gTrueColdMail)
	}

	// 2. Threshold sweep: 0, 1, 2 pure human samples (+ Agent-sent messages) hit cold-start profile;
	//    3 pure human samples suppress cold-start profile so pure human samples dominate.
	sc := kb.SourceChat{ID: "f_thresh", Name: "Alice", Kind: "dm"}
	// Seed a DM chat with 0 human messages (only colleague message) + a person communication_style.
	if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, sc, []kb.SourceMessage{
		{ID: "o1", At: now.Add(-60 * time.Minute), SenderID: "ou_thresh", SenderName: "Alice", Text: "在吗", Mine: false}, // i18n-ignore: test fixture
	}); err != nil {
		t.Fatal(err)
	}
	pThresh, ok := e.Store.Person(kb.PersonID("lark", "ou_thresh"))
	if !ok {
		t.Fatal("expected ingested person ou_thresh")
	}
	pThresh.CommunicationStyle = "偏口语，直接给结论" // i18n-ignore: test fixture
	if err := e.Store.PutPerson(pThresh); err != nil {
		t.Fatal(err)
	}

	// 0 human samples -> falls back to Person communication_style.
	g0 := h.Service.ownerstyle().StyleGuidanceIn(ctx, "lark", "f_thresh")
	if len(g0.Samples) != 0 || g0.Profile != "偏口语，直接给结论" { // i18n-ignore: test fixture
		t.Fatalf("0 samples: got %+v", g0)
	}

	// Chat-level communication_style takes priority over Person-level when both exist.
	cThresh, ok := e.Store.Chat(kb.ChatID("lark", "f_thresh"))
	if !ok {
		t.Fatal("expected chat f_thresh")
	}
	cThresh.CommunicationStyle = "本会话偏简短确认，不加敬语" // i18n-ignore: test fixture
	if err := e.Store.PutChat(cThresh); err != nil {
		t.Fatal(err)
	}
	g0Chat := h.Service.ownerstyle().StyleGuidanceIn(ctx, "lark", "f_thresh")
	if len(g0Chat.Samples) != 0 || g0Chat.Profile != "本会话偏简短确认，不加敬语" { // i18n-ignore: test fixture
		t.Fatalf("chat priority over person: got %+v", g0Chat)
	}

	// 1 pure human sample + 3 Agent-sent messages -> still < 3 pure human samples, so Profile stays active.
	if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, sc, []kb.SourceMessage{
		{ID: "h1", At: now.Add(-50 * time.Minute), Text: "收到，下午我看下", Mine: true},         // i18n-ignore: test fixture
		{ID: "a1", At: now.Add(-45 * time.Minute), Text: "您好，我这边已经为您记录。", Mine: true},    // i18n-ignore: test fixture
		{ID: "a2", At: now.Add(-44 * time.Minute), Text: "好的，请问还有其他需要协助的吗？", Mine: true}, // i18n-ignore: test fixture
		{ID: "a3", At: now.Add(-43 * time.Minute), Text: "感谢反馈，稍后同步您最新进展。", Mine: true},  // i18n-ignore: test fixture
	}); err != nil {
		t.Fatal(err)
	}
	ledger.addSent(
		db.SentAsUser{ID: 1, At: now.Add(-45 * time.Minute), Connector: "lark", Target: json.RawMessage(`{"chat":"f_thresh"}`), Text: "您好，我这边已经为您记录。", MessageRef: "a1"},    // i18n-ignore: test fixture
		db.SentAsUser{ID: 2, At: now.Add(-44 * time.Minute), Connector: "lark", Target: json.RawMessage(`{"chat":"f_thresh"}`), Text: "好的，请问还有其他需要协助的吗？", MessageRef: "a2"}, // i18n-ignore: test fixture
		db.SentAsUser{ID: 3, At: now.Add(-43 * time.Minute), Connector: "lark", Target: json.RawMessage(`{"chat":"f_thresh"}`), Text: "感谢反馈，稍后同步您最新进展。", MessageRef: "a3"},  // i18n-ignore: test fixture
	)
	g1 := h.Service.ownerstyle().StyleGuidanceIn(ctx, "lark", "f_thresh")
	if len(g1.Samples) != 1 || g1.Profile != "本会话偏简短确认，不加敬语" { // i18n-ignore: test fixture
		t.Fatalf("1 human + 3 agent samples: got %+v", g1)
	}

	// 2 pure human samples -> still < 3, so both Samples (2) and Profile are returned.
	if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, sc, []kb.SourceMessage{
		{ID: "h2", At: now.Add(-30 * time.Minute), Text: "行，先按这个版本提测", Mine: true}, // i18n-ignore: test fixture
	}); err != nil {
		t.Fatal(err)
	}
	g2 := h.Service.ownerstyle().StyleGuidanceIn(ctx, "lark", "f_thresh")
	if len(g2.Samples) != 2 || g2.Profile != "本会话偏简短确认，不加敬语" { // i18n-ignore: test fixture
		t.Fatalf("2 human samples: got %+v", g2)
	}

	// 3 pure human samples -> threshold reached (>= 3): Profile MUST be omitted!
	if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, sc, []kb.SourceMessage{
		{ID: "h3", At: now.Add(-15 * time.Minute), Text: "看完了，没啥问题直接合吧", Mine: true}, // i18n-ignore: test fixture
	}); err != nil {
		t.Fatal(err)
	}
	g3 := h.Service.ownerstyle().StyleGuidanceIn(ctx, "lark", "f_thresh")
	if len(g3.Samples) != 3 || g3.Profile != "" {
		t.Fatalf("3 human samples must suppress cold-start profile: got %+v", g3)
	}
}

func TestOwnerStyleLanguagePartitionAndENColdStart(t *testing.T) {
	ctx := context.Background()
	h, e, _ := newOwnerStyleHub(t)
	now := time.Now().In(e.Store.Zone())

	// Bilingual chat: 10 newest ZH messages + 4 older EN messages + Chinese KB profile.
	msgs := []kb.SourceMessage{
		{ID: "en1", At: now.Add(-60 * time.Minute), Text: "Sounds good, checking now", Mine: true},
		{ID: "en2", At: now.Add(-55 * time.Minute), Text: "Can you confirm the rollout window?", Mine: true},
		{ID: "en3", At: now.Add(-50 * time.Minute), Text: "LGTM, merged to main", Mine: true},
		{ID: "en4", At: now.Add(-45 * time.Minute), Text: "Will follow up after standup", Mine: true},
	}
	for i := range 10 {
		msgs = append(msgs, kb.SourceMessage{ID: fmt.Sprintf("zh%d", i), At: now.Add(-time.Duration(30-i) * time.Minute), Text: fmt.Sprintf("收到，第%d条中文进展我下午看下", i), Mine: true}) // i18n-ignore: test fixture
	}
	if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, kb.SourceChat{ID: "f_biling", Name: "Bilingual", Kind: "group"}, msgs); err != nil {
		t.Fatal(err)
	}
	c, _ := e.Store.Chat(kb.ChatID("lark", "f_biling"))
	c.CommunicationStyle = "短句直说，不用敬语" // i18n-ignore: test fixture
	_ = e.Store.PutChat(c)

	gEN := h.Service.ownerstyle().GuidanceWithVisibility(ctx, Target{Source: "lark", Conversation: "f_biling", TargetLang: proto.VoiceLintLangEn, MsgType: "ask"}, nil)
	if len(gEN.Samples) != 4 || gEN.Profile != "" || gEN.Samples[0] != "Can you confirm the rollout window?" {
		t.Fatalf("bilingual EN guidance = %+v", gEN)
	}

	// Sparse EN (<3 EN samples) with Chinese KB profile rejects ZH profile and falls back to EN skeleton.
	if _, err := e.Ingest(ctx, ownerStyleKBSource{name: "lark"}, kb.SourceChat{ID: "f_en_sparse", Name: "SparseEN", Kind: "group"}, []kb.SourceMessage{
		{ID: "s_en1", At: now.Add(-20 * time.Minute), Text: "Got it, checking the logs now", Mine: true},
		{ID: "s_zh1", At: now.Add(-10 * time.Minute), Text: "收到，下午我看下这个配置", Mine: true}, // i18n-ignore: test fixture
	}); err != nil {
		t.Fatal(err)
	}
	cs, _ := e.Store.Chat(kb.ChatID("lark", "f_en_sparse"))
	cs.CommunicationStyle = "短句直说，绝不能注入英文草稿" // i18n-ignore: test fixture
	_ = e.Store.PutChat(cs)
	gSparse := h.Service.ownerstyle().GuidanceWithVisibility(ctx, Target{Source: "lark", Conversation: "f_en_sparse", TargetLang: proto.VoiceLintLangEn}, nil)
	if len(gSparse.Samples) != 1 || gSparse.Profile != outboundvoice.ENTechnicalSyncSkeleton("") {
		t.Fatalf("sparse EN guidance = %+v", gSparse)
	}
	cs.CommunicationStyle = "Concise technical bullets, direct sign-off."
	_ = e.Store.PutChat(cs)
	if gProf := h.Service.ownerstyle().GuidanceWithVisibility(ctx, Target{Source: "lark", Conversation: "f_en_sparse", TargetLang: proto.VoiceLintLangEn}, nil); gProf.Profile != cs.CommunicationStyle {
		t.Fatalf("expected EN KB profile, got %+v", gProf)
	}

	// Sensitive, visibility-excluded, PII-contaminated, and bot EN chats must fail closed (no EN skeleton).
	_ = e.Store.PutChat(&kb.Chat{ID: kb.ChatID("lark", "f_en_sens"), Source: "lark", SourceID: "f_en_sens", Kind: "group", Tagging: kb.Tagging{Tags: []string{"health"}}})
	_ = e.Store.PutChat(&kb.Chat{ID: kb.ChatID("lark", "f_en_pii"), Source: "lark", SourceID: "f_en_pii", Kind: "group", CommunicationStyle: "Use key sk-proj-abcdef1234567890abcd"})
	_ = e.Store.PutChat(&kb.Chat{ID: kb.ChatID("lark", "f_en_bot"), Source: "lark", SourceID: "f_en_bot", Kind: "bot"})
	vis := &assistantwire.InboxVisibilityConfig{Chats: []string{"f_en_vis"}}
	for _, tc := range []struct {
		name string
		t    Target
	}{
		{"sensitive", Target{Source: "lark", Conversation: "f_en_sens", TargetLang: proto.VoiceLintLangEn}},
		{"vis_excluded", Target{Source: "lark", Conversation: "f_en_vis", TargetLang: proto.VoiceLintLangEn}},
		{"pii_style", Target{Source: "lark", Conversation: "f_en_pii", TargetLang: proto.VoiceLintLangEn}},
		{"bot_chat", Target{Source: "lark", Conversation: "f_en_bot", TargetLang: proto.VoiceLintLangEn}},
	} {
		if g := h.Service.ownerstyle().GuidanceWithVisibility(ctx, tc.t, vis); g.Profile != "" || len(g.Samples) != 0 {
			t.Fatalf("EN fail-closed %s leaked guidance: %+v", tc.name, g)
		}
	}
}
