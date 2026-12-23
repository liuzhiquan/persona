package cursor

import (
	"context"
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestEstimateCursorChunkTokens(t *testing.T) {
	if got := estimateCursorChunkTokens(""); got != 0 {
		t.Fatalf("empty = %v, want 0", got)
	}
	// 4 ASCII letters = 1.0 token.
	if got := estimateCursorChunkTokens("abcd"); math.Abs(got-1.0) > 1e-9 {
		t.Fatalf("ascii = %v, want 1.0", got)
	}
	// 2 CJK runes = 1.7 tokens.
	if got := estimateCursorChunkTokens("你好"); math.Abs(got-1.7) > 1e-9 {
		t.Fatalf("cjk = %v, want 1.7", got)
	}
	// Emoji (non-BMP) = 1.0, newline = 0.5, space = 0.15, punctuation = 0.45.
	if got := estimateCursorChunkTokens("🚀\n !"); math.Abs(got-2.10) > 1e-9 {
		t.Fatalf("mixed = %v, want 2.10", got)
	}
}

func TestCursorTurnLiveTrackerThrottlePhasesAndCalibrate(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var mu sync.Mutex
	var emitted []*proto.SessionLive
	watching := true
	tr := newCursorTurnLiveTracker(cursorTurnLiveOptions{
		startedAt: now,
		throttle:  40 * time.Millisecond,
		heartbeat: 60 * time.Millisecond,
		now:       getNow,
		isWatching: func() bool {
			mu.Lock()
			defer mu.Unlock()
			return watching
		},
		onEmit: func(l *proto.SessionLive) {
			mu.Lock()
			if l != nil {
				cp := *l
				emitted = append(emitted, &cp)
			} else {
				emitted = append(emitted, nil)
			}
			mu.Unlock()
		},
	})
	snapshot := func() []*proto.SessionLive {
		mu.Lock()
		defer mu.Unlock()
		out := make([]*proto.SessionLive, len(emitted))
		copy(out, emitted)
		return out
	}

	// First thought chunk emits immediately.
	advance(1200 * time.Millisecond)
	tr.onChunk("thought", "Thinking carefully about the design.")
	got := snapshot()
	if len(got) != 1 || got[0] == nil || !got[0].Thinking || got[0].Paused || got[0].Verb != "Thinking" || got[0].TokensDown <= 0 || got[0].ElapsedS != 1 {
		t.Fatalf("after first thought chunk: %+v", got)
	}
	firstTokens := got[0].TokensDown

	// Same-phase chunk within throttle window does not emit immediately; timer flushes after throttle.
	advance(10 * time.Millisecond)
	tr.onChunk("thought", " More detailed reasoning steps here.")
	if len(snapshot()) != 1 {
		t.Fatalf("expected throttled chunk to wait, got %d emits", len(snapshot()))
	}
	advance(50 * time.Millisecond)
	pollCursorACPCondition(t, time.Second, 5*time.Millisecond, func() bool {
		return len(snapshot()) >= 2
	})
	got = snapshot()
	if got[1].TokensDown <= firstTokens || !got[1].Thinking {
		t.Fatalf("expected throttled flush with higher tokens: %+v", got[1])
	}

	// Switching from thought -> text emits immediately with thinking=false.
	advance(10 * time.Millisecond)
	tr.onChunk("text", "Here is the final answer.")
	got = snapshot()
	if len(got) != 3 || got[2].Thinking || got[2].Paused || got[2].Verb != "Generating" {
		t.Fatalf("after text phase switch: %+v", got)
	}

	// Tool start pauses generation immediately and starts paused heartbeat.
	advance(500 * time.Millisecond)
	tr.onToolStart("call-1")
	got = snapshot()
	if len(got) != 4 || !got[3].Paused || got[3].Thinking || got[3].Verb != "Working" {
		t.Fatalf("after tool start: %+v", got)
	}
	// Heartbeat fires while paused.
	advance(1000 * time.Millisecond)
	pollCursorACPCondition(t, time.Second, 5*time.Millisecond, func() bool {
		return len(snapshot()) >= 5
	})
	got = snapshot()
	if !got[4].Paused || got[4].ElapsedS < 2 {
		t.Fatalf("expected paused heartbeat with updated elapsed_s: %+v", got[4])
	}

	// Tool end keeps paused until next text chunk resumes generation.
	tr.onToolEnd("call-1")
	advance(200 * time.Millisecond)
	tr.onChunk("text", "Continuing after tool result.")
	got = snapshot()
	last := got[len(got)-1]
	if last.Paused || last.Thinking || last.Verb != "Generating" {
		t.Fatalf("expected resumed generating state: %+v", last)
	}

	// Calibrate reuses lastEmitAt so clients do not see a TPS spike.
	prevAt := last.At
	advance(2 * time.Second)
	if !tr.calibrate(last.TokensDown + 100) {
		t.Fatal("expected calibrate to update tokens_down")
	}
	got = snapshot()
	cal := got[len(got)-1]
	if cal.TokensDown != last.TokensDown+100 || cal.At != prevAt {
		t.Fatalf("calibrate got %+v, want tokens=%d at=%q", cal, last.TokensDown+100, prevAt)
	}

	// End emits nil once and ignores subsequent events.
	tr.end()
	tr.end()
	tr.onChunk("text", "ignored after end")
	got = snapshot()
	if got[len(got)-1] != nil {
		t.Fatalf("expected final nil clear event, got %+v", got[len(got)-1])
	}
	if len(got) >= 2 && got[len(got)-2] == nil {
		t.Fatalf("expected single nil clear event, got duplicate nil")
	}
}

func TestCursorACPBridgeLiveEventsAndLoadingGuard(t *testing.T) {
	var mu sync.Mutex
	type liveEvt struct {
		SessionID string             `json:"session_id"`
		Live      *proto.SessionLive `json:"live"`
	}
	var evts []liveEvt
	peer := cursorACPTestPeerPair(t, nil, func(method string, params json.RawMessage) {
		if method != "session.live" {
			return
		}
		var e liveEvt
		if err := json.Unmarshal(params, &e); err == nil {
			mu.Lock()
			evts = append(evts, e)
			mu.Unlock()
		}
	})
	getEvts := func() []liveEvt {
		mu.Lock()
		defer mu.Unlock()
		out := make([]liveEvt, len(evts))
		copy(out, evts)
		return out
	}

	b := newCursorBridgeForTest(t.TempDir(), peer)
	b.liveThrottle = 20 * time.Millisecond
	b.liveHeartbeat = time.Hour

	s := newCursorSessionForTest("cursor-cli-12345678-1234-1234-1234-1234567890ab", "12345678-1234-1234-1234-1234567890ab", proto.StatusWorking, false, nil)
	s.watched = true
	s.loading = true
	b.mu.Lock()
	b.sessions[s.id] = s
	b.mu.Unlock()

	notify := func(update map[string]any) {
		raw, err := json.Marshal(map[string]any{
			"sessionId": s.uuid,
			"update":    update,
		})
		if err != nil {
			t.Fatal(err)
		}
		b.handleACPNotify(s, "session/update", raw)
	}

	// History replay (loading == true) must never emit session.live.
	notify(map[string]any{
		"sessionUpdate": "agent_thought_chunk",
		"content":       map[string]any{"type": "text", "text": "Historical thought"},
	})
	notify(map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Historical message"},
	})
	notify(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "hist-tool",
		"title":         "Read",
		"status":        "in_progress",
	})
	s.mu.Lock()
	loadingTracker := s.live
	s.mu.Unlock()
	if loadingTracker != nil {
		t.Fatalf("expected nil live tracker during loading, got %+v", loadingTracker)
	}
	if got := getEvts(); len(got) != 0 {
		t.Fatalf("expected 0 live events during loading, got %+v", got)
	}

	// Active turn (loading == false): unwatched suppresses until handleWatch turns on.
	s.mu.Lock()
	s.loading = false
	s.watched = false
	s.mu.Unlock()

	notify(map[string]any{
		"sessionUpdate": "agent_thought_chunk",
		"content":       map[string]any{"type": "text", "text": "Planning step one carefully."},
	})
	s.mu.Lock()
	unwatchedTracker := s.live
	s.mu.Unlock()
	if unwatchedTracker == nil {
		t.Fatal("expected live tracker to be initialized during active turn")
	}
	unwatchedTracker.mu.Lock()
	emittedWhileUnwatched := unwatchedTracker.hasEmitted
	unwatchedTracker.mu.Unlock()
	if emittedWhileUnwatched {
		t.Fatal("expected liveTracker not to emit while unwatched")
	}
	if got := getEvts(); len(got) != 0 {
		t.Fatalf("expected 0 live events while unwatched, got %+v", got)
	}

	// Watch turns on -> immediately pushes current thinking state.
	watchParams, _ := json.Marshal(map[string]any{"session_id": s.id})
	if _, err := b.handleWatch(context.Background(), watchParams, true); err != nil {
		t.Fatalf("handleWatch: %v", err)
	}
	pollCursorACPCondition(t, time.Second, 5*time.Millisecond, func() bool {
		return len(getEvts()) >= 1
	})
	got := getEvts()
	if got[0].SessionID != s.id || got[0].Live == nil || !got[0].Live.Thinking || got[0].Live.TokensDown <= 0 {
		t.Fatalf("unexpected initial live event after watch: %+v", got[0])
	}

	// Message chunk switches thinking -> false.
	notify(map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Writing the implementation now."},
	})
	pollCursorACPCondition(t, time.Second, 5*time.Millisecond, func() bool {
		return len(getEvts()) >= 2
	})
	got = getEvts()
	if got[1].Live == nil || got[1].Live.Thinking || got[1].Live.Paused || got[1].Live.Verb != "Generating" {
		t.Fatalf("unexpected text live event: %+v", got[1])
	}

	// Tool call pauses generation.
	notify(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "tc-1",
		"title":         "Shell",
		"status":        "in_progress",
	})
	pollCursorACPCondition(t, time.Second, 5*time.Millisecond, func() bool {
		return len(getEvts()) >= 3
	})
	got = getEvts()
	if got[2].Live == nil || !got[2].Live.Paused || got[2].Live.Verb != "Working" {
		t.Fatalf("unexpected tool paused live event: %+v", got[2])
	}

	// Tool completes and next message chunk resumes generation.
	notify(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-1",
		"status":        "completed",
		"rawOutput":     "ok",
	})
	notify(map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Done!"},
	})
	pollCursorACPCondition(t, time.Second, 5*time.Millisecond, func() bool {
		return len(getEvts()) >= 4
	})
	got = getEvts()
	if got[3].Live == nil || got[3].Live.Paused || got[3].Live.Thinking {
		t.Fatalf("unexpected resumed live event: %+v", got[3])
	}

	// Worker exit clears session.live with nil so clients never get stuck.
	b.onProcExit(s, nil)
	pollCursorACPCondition(t, time.Second, 5*time.Millisecond, func() bool {
		es := getEvts()
		return len(es) >= 5 && es[len(es)-1].Live == nil
	})
	got = getEvts()
	if got[len(got)-1].SessionID != s.id || got[len(got)-1].Live != nil {
		t.Fatalf("expected final live:nil clear on exit, got %+v", got[len(got)-1])
	}
}
