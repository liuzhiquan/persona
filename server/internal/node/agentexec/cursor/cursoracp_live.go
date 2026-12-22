package cursor

import (
	"math"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

const (
	cursorLiveThrottle  = 600 * time.Millisecond
	cursorLiveHeartbeat = 5 * time.Second
	cursorLiveAtMillis  = "2006-01-02T15:04:05.000Z"
)

// estimateCursorChunkTokens estimates output tokens for a streamed text chunk using the same
// character-class weights as the Antigravity live-TPS tracker (integrations/antigravity/src/live-tps.ts).
func estimateCursorChunkTokens(text string) float64 {
	if text == "" {
		return 0
	}
	var total float64
	for _, r := range text {
		switch {
		case r > 0xFFFF:
			total += 1.0
		case (r >= 0x3000 && r <= 0x30FF) ||
			(r >= 0x3400 && r <= 0x4DBF) ||
			(r >= 0x4E00 && r <= 0x9FFF) ||
			(r >= 0xAC00 && r <= 0xD7AF) ||
			(r >= 0xF900 && r <= 0xFAFF) ||
			(r >= 0xFF00 && r <= 0xFFEF):
			total += 0.85
		case r == '\n' || r == '\r':
			total += 0.5
		case r == ' ' || r == '\t':
			total += 0.15
		case (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
			total += 0.25
		case r < 0x80:
			total += 0.45
		default:
			total += 0.6
		}
	}
	return total
}

type cursorTurnLiveOptions struct {
	startedAt  time.Time
	throttle   time.Duration
	heartbeat  time.Duration
	now        func() time.Time
	isWatching func() bool
	onEmit     func(*proto.SessionLive)
}

// cursorTurnLiveTracker tracks streaming token velocity, thinking state, and tool-execution pauses
// for one active Cursor ACP turn and pushes throttled session.live updates.
type cursorTurnLiveTracker struct {
	mu          sync.Mutex
	startedAt   time.Time
	throttle    time.Duration
	heartbeat   time.Duration
	now         func() time.Time
	isWatching  func() bool
	onEmit      func(*proto.SessionLive)
	estFloat    float64
	calibrated  int
	tokensDown  int
	thinking    bool
	paused      bool
	verb        string
	hasActivity bool
	hasEmitted  bool
	closed      bool
	lastEmit    time.Time
	lastEmitAt  string
	emitTimer   *time.Timer
	hbTimer     *time.Timer
	activeTools map[string]struct{}
}

func newCursorTurnLiveTracker(opts cursorTurnLiveOptions) *cursorTurnLiveTracker {
	nowFn := opts.now
	if nowFn == nil {
		nowFn = time.Now
	}
	startedAt := opts.startedAt
	if startedAt.IsZero() {
		startedAt = nowFn()
	}
	throttle := opts.throttle
	if throttle <= 0 {
		throttle = cursorLiveThrottle
	}
	heartbeat := opts.heartbeat
	if heartbeat <= 0 {
		heartbeat = cursorLiveHeartbeat
	}
	isWatching := opts.isWatching
	if isWatching == nil {
		isWatching = func() bool { return true }
	}
	onEmit := opts.onEmit
	if onEmit == nil {
		onEmit = func(*proto.SessionLive) {}
	}
	return &cursorTurnLiveTracker{
		startedAt:   startedAt,
		throttle:    throttle,
		heartbeat:   heartbeat,
		now:         nowFn,
		isWatching:  isWatching,
		onEmit:      onEmit,
		activeTools: make(map[string]struct{}),
	}
}

func (t *cursorTurnLiveTracker) clearTimersLocked() {
	if t.emitTimer != nil {
		t.emitTimer.Stop()
		t.emitTimer = nil
	}
	if t.hbTimer != nil {
		t.hbTimer.Stop()
		t.hbTimer = nil
	}
}

func (t *cursorTurnLiveTracker) scheduleHeartbeatLocked() {
	if t.hbTimer != nil {
		t.hbTimer.Stop()
		t.hbTimer = nil
	}
	if t.closed || !t.paused || !t.hasEmitted || t.heartbeat <= 0 || !t.isWatching() {
		return
	}
	t.hbTimer = time.AfterFunc(t.heartbeat, func() {
		t.mu.Lock()
		t.hbTimer = nil
		if t.closed || !t.paused || !t.isWatching() {
			t.mu.Unlock()
			return
		}
		payload := t.prepareEmitLocked(false)
		t.mu.Unlock()
		if payload != nil {
			t.onEmit(payload)
		}
	})
}

func (t *cursorTurnLiveTracker) buildPayloadLocked(now time.Time, reuseAt bool) *proto.SessionLive {
	elapsedS := int(now.Sub(t.startedAt) / time.Second)
	if elapsedS < 0 {
		elapsedS = 0
	}
	at := now.UTC().Format(cursorLiveAtMillis)
	if reuseAt && t.lastEmitAt != "" {
		at = t.lastEmitAt
	}
	return &proto.SessionLive{
		Verb:       t.verb,
		ElapsedS:   elapsedS,
		TokensDown: t.tokensDown,
		Thinking:   t.thinking,
		Paused:     t.paused,
		At:         at,
	}
}

func (t *cursorTurnLiveTracker) prepareEmitLocked(reuseAt bool) *proto.SessionLive {
	if t.closed || !t.hasActivity {
		return nil
	}
	if t.emitTimer != nil {
		t.emitTimer.Stop()
		t.emitTimer = nil
	}
	if !t.isWatching() {
		if t.hbTimer != nil {
			t.hbTimer.Stop()
			t.hbTimer = nil
		}
		return nil
	}
	now := t.now()
	payload := t.buildPayloadLocked(now, reuseAt)
	t.hasEmitted = true
	t.lastEmit = now
	t.lastEmitAt = payload.At
	if t.paused {
		t.scheduleHeartbeatLocked()
	} else if t.hbTimer != nil {
		t.hbTimer.Stop()
		t.hbTimer = nil
	}
	return payload
}

func (t *cursorTurnLiveTracker) scheduleEmitLocked() *proto.SessionLive {
	if t.closed || !t.hasActivity || !t.isWatching() {
		return nil
	}
	now := t.now()
	if t.lastEmit.IsZero() {
		return t.prepareEmitLocked(false)
	}
	wait := t.lastEmit.Add(t.throttle).Sub(now)
	if wait <= 0 {
		return t.prepareEmitLocked(false)
	}
	if t.emitTimer != nil {
		return nil
	}
	t.emitTimer = time.AfterFunc(wait, func() {
		t.mu.Lock()
		t.emitTimer = nil
		payload := t.prepareEmitLocked(false)
		t.mu.Unlock()
		if payload != nil {
			t.onEmit(payload)
		}
	})
	return nil
}

func (t *cursorTurnLiveTracker) onChunk(kind, text string) {
	if text == "" {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.hasActivity = true
	wasPaused := t.paused
	nextThinking := kind == "thought"
	phaseChanged := wasPaused || t.thinking != nextThinking || !t.hasEmitted
	clear(t.activeTools)
	t.paused = false
	t.thinking = nextThinking
	if nextThinking {
		t.verb = "Thinking"
	} else {
		t.verb = "Generating"
	}
	t.estFloat += estimateCursorChunkTokens(text)
	nextTokens := max(t.tokensDown, t.calibrated, int(math.Floor(t.estFloat)))
	becamePositive := t.tokensDown == 0 && nextTokens > 0
	t.tokensDown = nextTokens
	var payload *proto.SessionLive
	if phaseChanged || becamePositive {
		payload = t.prepareEmitLocked(false)
	} else {
		payload = t.scheduleEmitLocked()
	}
	t.mu.Unlock()
	if payload != nil {
		t.onEmit(payload)
	}
}

func (t *cursorTurnLiveTracker) onToolStart(toolCallID string) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.hasActivity = true
	if toolCallID == "" {
		toolCallID = "__tool__"
	}
	t.activeTools[toolCallID] = struct{}{}
	changed := !t.paused || t.thinking || t.verb != "Working" || !t.hasEmitted
	t.paused = true
	t.thinking = false
	t.verb = "Working"
	var payload *proto.SessionLive
	if changed {
		payload = t.prepareEmitLocked(false)
	}
	t.mu.Unlock()
	if payload != nil {
		t.onEmit(payload)
	}
}

func (t *cursorTurnLiveTracker) onToolEnd(toolCallID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if toolCallID != "" {
		delete(t.activeTools, toolCallID)
	} else {
		clear(t.activeTools)
	}
}

func (t *cursorTurnLiveTracker) calibrate(realTotal int) bool {
	if realTotal <= 0 {
		return false
	}
	t.mu.Lock()
	if t.closed || realTotal <= t.calibrated {
		t.mu.Unlock()
		return false
	}
	t.calibrated = realTotal
	if float64(realTotal) > t.estFloat {
		t.estFloat = float64(realTotal)
	}
	if realTotal <= t.tokensDown {
		t.mu.Unlock()
		return false
	}
	t.hasActivity = true
	t.tokensDown = realTotal
	if t.verb == "" {
		switch {
		case t.paused:
			t.verb = "Working"
		case t.thinking:
			t.verb = "Thinking"
		default:
			t.verb = "Generating"
		}
	}
	// Reuse lastEmitAt so clients apply the calibration with gap <= 0 (no TPS spike).
	payload := t.prepareEmitLocked(t.lastEmitAt != "")
	t.mu.Unlock()
	if payload != nil {
		t.onEmit(payload)
	}
	return true
}

func (t *cursorTurnLiveTracker) syncWatch() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	if !t.isWatching() {
		t.clearTimersLocked()
		t.mu.Unlock()
		return
	}
	payload := t.prepareEmitLocked(false)
	t.mu.Unlock()
	if payload != nil {
		t.onEmit(payload)
	}
}

func (t *cursorTurnLiveTracker) end() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.clearTimersLocked()
	emitClear := t.hasEmitted
	t.hasEmitted = false
	t.mu.Unlock()
	if emitClear {
		t.onEmit(nil)
	}
}
