package kbhistory

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/history"
)

func TestCursorBatchLimitClampingAndDefaults(t *testing.T) {
	for _, tc := range []struct {
		cfg  int
		want int
	}{
		{0, 10},
		{-5, 10},
		{1, 1},
		{6, 6},
		{10, 10},
		{25, 10},
	} {
		if got := cursorBatchLimit(history.KBHistorySource{CursorBatchLimit: tc.cfg}); got != tc.want {
			t.Fatalf("cursorBatchLimit(%d) = %d, want %d", tc.cfg, got, tc.want)
		}
	}
}

func TestCursorBatchCapsActiveSetAtMostTenAndPreservesSingleChatPagination(t *testing.T) {
	const totalChats = 25
	chats := make([]history.HistoryChat, totalChats)
	convs := make(map[string][]history.SourceMessage, totalChats)
	for i := range totalChats {
		id := fmt.Sprintf("g%02d", i+1)
		chats[i] = history.HistoryChat{ID: id, Kind: "group", Estimate: 45}
		convs[id] = historyConv(id, 45, recentStart(45, time.Hour), time.Hour)
	}
	src := &fakeHistory{chats: chats, convs: convs, pageCap: 10}
	ht := newHistoryTest(t, src)
	// Keep switch_chat_pages = 2 so each chat reads 2 pages per turn (verifying single-chat
	// pagination is preserved while still requiring multiple batches to finish all 25 chats).
	sw := history.KBRange{2, 2}
	ht.cfg.Sources[0].SwitchChatPages = &sw
	modes := map[string]string{}
	for _, c := range chats {
		modes[c.ID] = "full"
	}
	ht.plan(true, modes)

	// Record the distinct chats visited before the first batch anchor is persisted.
	var batch1Chats []string
	var pagesPerTurn []int
	curChat := ""
	curPages := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	src.hook = func(_ int, q history.HistoryQuery) (history.HistoryPage, error, bool) {
		if st := readStatus(ht.data)[testSource]; st.CursorBatchAnchor != "" {
			cancel()
			return history.HistoryPage{}, context.Canceled, true
		}
		if q.Chat != curChat {
			if curChat != "" {
				pagesPerTurn = append(pagesPerTurn, curPages)
			}
			curChat = q.Chat
			curPages = 1
			if !slices.Contains(batch1Chats, q.Chat) {
				batch1Chats = append(batch1Chats, q.Chat)
			}
		} else {
			curPages++
		}
		return history.HistoryPage{}, nil, false
	}

	_ = ht.d.runOnce(ctx)
	if curChat != "" {
		pagesPerTurn = append(pagesPerTurn, curPages)
	}
	if len(batch1Chats) != 10 {
		t.Fatalf("first batch active cursors = %d (%v), want exactly 10", len(batch1Chats), batch1Chats)
	}
	for i, n := range pagesPerTurn {
		if n != 2 {
			t.Fatalf("turn %d read %d pages, want 2 (single-chat pagination must be preserved)", i, n)
		}
	}
	anchor1 := readStatus(ht.data)[testSource].CursorBatchAnchor
	if anchor1 == "" {
		t.Fatal("first completed batch did not persist cursor_batch_anchor")
	}

	// Simulate a process restart: a fresh driver resumes from persisted cursor_batch_anchor
	// and immediately serves the NEXT 10 distinct chats without repeating batch 1.
	var batch2Chats []string
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	src.hook = func(_ int, q history.HistoryQuery) (history.HistoryPage, error, bool) {
		if st := readStatus(ht.data)[testSource]; st.CursorBatchAnchor != anchor1 {
			cancel2()
			return history.HistoryPage{}, context.Canceled, true
		}
		if !slices.Contains(batch2Chats, q.Chat) {
			batch2Chats = append(batch2Chats, q.Chat)
		}
		return history.HistoryPage{}, nil, false
	}
	fresh := NewDriver(ht.driver.host, "restart-2").newRun(ht.data)
	fresh.now, fresh.sleep = ht.clock.Now, ht.clock.Sleep
	fresh.timeout = time.Minute
	_ = fresh.runOnce(ctx2)

	if len(batch2Chats) != 10 {
		t.Fatalf("second batch after restart active cursors = %d (%v), want exactly 10", len(batch2Chats), batch2Chats)
	}
	for _, id := range batch2Chats {
		if slices.Contains(batch1Chats, id) {
			t.Fatalf("batch 2 repeated chat %s from batch 1 instead of rotating fairly", id)
		}
	}

	// Run a third driver to completion and confirm tail chats (21..25) are served next
	// and all 25 chats complete without starvation.
	var batch3First []string
	src.hook = func(_ int, q history.HistoryQuery) (history.HistoryPage, error, bool) {
		if len(batch3First) < 5 && !slices.Contains(batch3First, q.Chat) {
			batch3First = append(batch3First, q.Chat)
		}
		return history.HistoryPage{}, nil, false
	}
	fresh3 := NewDriver(ht.driver.host, "restart-3").newRun(ht.data)
	fresh3.now, fresh3.sleep = ht.clock.Now, ht.clock.Sleep
	fresh3.timeout = time.Minute
	if err := fresh3.runOnce(context.Background()); err != nil {
		t.Fatalf("third run: %v", err)
	}
	for _, id := range batch3First {
		if slices.Contains(batch1Chats, id) || slices.Contains(batch2Chats, id) {
			t.Fatalf("batch 3 did not cover the 5 tail chats first: got %v", batch3First)
		}
	}
	for _, c := range chats {
		if st := ht.state(c.ID); st.State != history.HistoryDone {
			t.Fatalf("chat %s did not finish: %+v", c.ID, st)
		}
	}
}

func TestCursorBatchConfiguredCustomLimitAndWaitingRotation(t *testing.T) {
	const totalChats = 9
	chats := make([]history.HistoryChat, totalChats)
	convs := make(map[string][]history.SourceMessage, totalChats)
	for i := range totalChats {
		id := fmt.Sprintf("c%02d", i+1)
		chats[i] = history.HistoryChat{ID: id, Kind: "group", Estimate: 25}
		convs[id] = historyConv(id, 25, recentStart(25, time.Hour), time.Hour)
	}
	src := &fakeHistory{chats: chats, convs: convs, pageCap: 10}
	ht := newHistoryTest(t, src)
	ht.cfg.Sources[0].CursorBatchLimit = 3
	sw := history.KBRange{1, 1}
	ht.cfg.Sources[0].SwitchChatPages = &sw
	modes := map[string]string{}
	for _, c := range chats {
		modes[c.ID] = "full"
	}
	ht.plan(true, modes)

	// Make the first batch's chats return retryable deferred responses once; verify the
	// scheduler rotates to the next batch's ready chats instead of idling on retry_wait.
	deferredOnce := map[string]bool{}
	var seenBeforeSleep []string
	src.hook = func(_ int, q history.HistoryQuery) (history.HistoryPage, error, bool) {
		if len(seenBeforeSleep) < 6 && !slices.Contains(seenBeforeSleep, q.Chat) {
			seenBeforeSleep = append(seenBeforeSleep, q.Chat)
		}
		if len(deferredOnce) < 3 && !deferredOnce[q.Chat] {
			deferredOnce[q.Chat] = true
			return history.HistoryPage{Deferred: true, Retry: true, Remaining: 25}, nil, true
		}
		return history.HistoryPage{}, nil, false
	}

	ht.run()
	if len(seenBeforeSleep) < 6 {
		t.Fatalf("expected ready chats from subsequent batch to run without waiting on first batch retries, saw %v", seenBeforeSleep)
	}
	for _, c := range chats {
		if st := ht.state(c.ID); st.State != history.HistoryDone {
			t.Fatalf("chat %s state = %q, want done", c.ID, st.State)
		}
	}
}

func TestCursorBatchPreservesRunLastAcrossMultiTurnRegularChats(t *testing.T) {
	t.Run("run_last waits until multi-turn regular chats finish even inside a single batch", func(t *testing.T) {
		// 2 regular chats + 1 run_last chat (total 3 <= 10), each needing 3 turns (60 msgs, 2 pages/turn, 10 msgs/page).
		// run_last must NEVER be admitted into the batch or read while regular chats still have ready work.
		chats := []history.HistoryChat{
			{ID: "a", Kind: "group", Estimate: 60},
			{ID: "0big", Kind: "group", Estimate: 60},
			{ID: "b", Kind: "group", Estimate: 60},
		}
		convs := map[string][]history.SourceMessage{
			"a":    historyConv("a", 60, recentStart(60, time.Hour), time.Hour),
			"0big": historyConv("0big", 60, recentStart(60, time.Hour), time.Hour),
			"b":    historyConv("b", 60, recentStart(60, time.Hour), time.Hour),
		}
		src := &fakeHistory{chats: chats, convs: convs, pageCap: 10}
		ht := newHistoryTest(t, src)
		sw := history.KBRange{2, 2}
		ht.cfg.Sources[0].SwitchChatPages = &sw
		ht.cfg.Sources[0].RunLast = []string{"0big"}
		ht.plan(true, map[string]string{"a": "full", "0big": "full", "b": "full"})
		ht.run()

		firstBig, lastRegular := firstAndLast(src.queries, "0big")
		if firstBig < 0 || firstBig < lastRegular {
			t.Fatalf("run_last chat ran before multi-turn regular chats finished: firstBig=%d lastRegular=%d queries=%v",
				firstBig, lastRegular, src.calls)
		}
		for _, c := range chats {
			if st := ht.state(c.ID); st.State != history.HistoryDone {
				t.Fatalf("chat %s state = %q, want done", c.ID, st.State)
			}
		}
	})

	t.Run("run_last waits across multiple regular batches (>10) and yields immediately when regular becomes ready", func(t *testing.T) {
		const regularCount = 12
		chats := make([]history.HistoryChat, 0, regularCount+1)
		convs := make(map[string][]history.SourceMessage, regularCount+1)
		modes := make(map[string]string, regularCount+1)
		for i := range regularCount {
			id := fmt.Sprintf("r%02d", i+1)
			chats = append(chats, history.HistoryChat{ID: id, Kind: "group", Estimate: 35})
			convs[id] = historyConv(id, 35, recentStart(35, time.Hour), time.Hour)
			modes[id] = "full"
		}
		chats = append(chats, history.HistoryChat{ID: "0tail", Kind: "group", Estimate: 35})
		convs["0tail"] = historyConv("0tail", 35, recentStart(35, time.Hour), time.Hour)
		modes["0tail"] = "full"

		src := &fakeHistory{chats: chats, convs: convs, pageCap: 10}
		ht := newHistoryTest(t, src)
		ht.cfg.Sources[0].CursorBatchLimit = 5
		sw := history.KBRange{2, 2}
		ht.cfg.Sources[0].SwitchChatPages = &sw
		ht.cfg.Sources[0].RunLast = []string{"0tail"}
		ht.plan(true, modes)
		ht.run()

		firstTail, lastRegular := firstAndLast(src.queries, "0tail")
		if firstTail < 0 || firstTail < lastRegular {
			t.Fatalf("run_last ran before multi-batch regular chats finished: firstTail=%d lastRegular=%d", firstTail, lastRegular)
		}
		for _, c := range chats {
			if st := ht.state(c.ID); st.State != history.HistoryDone {
				t.Fatalf("chat %s state = %q, want done", c.ID, st.State)
			}
		}
	})
}
