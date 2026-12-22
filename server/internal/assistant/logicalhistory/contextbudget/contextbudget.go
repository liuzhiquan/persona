// Package contextbudget bounds how long a message waits for its live context (#38846). A computer asks for
// assistant.context before every message and waits up to 8 seconds; the answer is put together from many reads
// (authority, settings, plans, memory, topics), and several of them wait on a lock or a database connection without
// looking at the caller's deadline. One slow read therefore held the message for the whole 8 seconds and it then went
// without any context. Here the reads run on their own goroutine: a message waits a few seconds at most, then goes with
// the conversation's last answer (its time brought up to now) or with none, while the read goes on and is there for the
// next message.
//
// What stands in is never more than the caller may see: only an answer the same computer was given for the same
// conversation, and only once the late read passed its own authority check (Authorized).
//
//persona:layer application
package contextbudget

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/memrecall"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/textfmt"
)

const (
	// waitStandIn and waitAlone are how long a message waits: less when the conversation's last answer can stand in.
	// The first read after a manager start has none, and waits for its connectors (3 seconds each, at most).
	waitStandIn = 2500 * time.Millisecond
	waitAlone   = 4 * time.Second
	// readFor is how long a read goes on after its message left without it.
	readFor = 10 * time.Second
	// standInFor is how old an answer may be and still stand in.
	standInFor = 5 * time.Minute
	// slowRead: an answer that took this long names its slowest steps in the log, though the message had it in time.
	slowRead = 1500 * time.Millisecond
)

// ReadFunc answers one assistant.context request, as a node request handler does.
type ReadFunc func(ctx context.Context) (any, bool, error)

type caller struct{ machine, session string }

type answer struct {
	result assistantwire.ContextResult
	asked  time.Time
}

// Book keeps each conversation's last answer and the reads that outlived their message. The zero value is ready.
type Book struct {
	mu   sync.Mutex
	last map[caller]answer
	late map[caller]*reading
}

// Answer runs read for one request of machine and answers within the budget. An ack, and the recovery a compaction hook
// asks for on its own much shorter deadline, are passed through: neither has an answer another one could stand in for.
func (b *Book) Answer(ctx context.Context, machine string, params json.RawMessage, logf func(string, ...any), read ReadFunc) (any, bool, error) {
	var p assistantwire.ContextParams
	if json.Unmarshal(params, &p) != nil || p.SessionID == "" || len(p.Ack) > 0 || p.RecoveryOnly {
		return read(ctx)
	}
	who := caller{machine, p.SessionID}
	b.mu.Lock()
	if late := b.late[who]; late != nil {
		// The last message's read is still stuck: another one would wait behind it and take a connection more.
		defer b.mu.Unlock()
		return b.standInLocked(who, late), true, nil
	}
	wait := waitAlone
	if _, ok := b.lastLocked(who); ok {
		wait = waitStandIn
	}
	b.mu.Unlock()

	r := newReading()
	work, cancel := context.WithTimeout(context.WithValue(context.WithoutCancel(ctx), readingKey{}, r), readFor)
	go func() {
		defer cancel()
		defer close(r.done)
		r.out, r.handled, r.err = guarded(work, read, logf)
		b.finish(who, r, logf)
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-r.done:
		return r.out, r.handled, r.err
	case <-timer.C:
	case <-ctx.Done():
	}
	b.mu.Lock()
	if r.finished { // it came in while the timer fired
		b.mu.Unlock()
		<-r.done
		return r.out, r.handled, r.err
	}
	if b.late == nil {
		b.late = map[caller]*reading{}
	}
	b.late[who] = r
	out := b.standInLocked(who, r)
	b.mu.Unlock()
	r.leave()
	if err := ctx.Err(); err != nil {
		return nil, true, err
	}
	logf("assistant: context of %s: not ready after %s (%s): the message goes with %s", textfmt.Short(who.session), wait, r.steps(), standInName(out))
	return out, true, nil
}

// finish files what read r came to: a context to stand in later, or anything else (a refusal, a guest's empty answer, a
// failure), after which what the conversation had before no longer stands in.
func (b *Book) finish(who caller, r *reading, logf func(string, ...any)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r.finished = true
	wasLate := b.late[who] == r
	if wasLate {
		delete(b.late, who)
	}
	if took := time.Since(r.asked); wasLate || took >= slowRead {
		logf("assistant: context of %s took %s (%s)", textfmt.Short(who.session), took.Round(time.Millisecond), r.steps())
	}
	res, ok := r.out.(assistantwire.ContextResult)
	if !ok || r.err != nil || res.Text == "" {
		delete(b.last, who)
		return
	}
	for k, a := range b.last { // conversations nobody writes to any more
		if time.Since(a.asked) > standInFor {
			delete(b.last, k)
		}
	}
	if b.last[who].asked.After(r.asked) {
		return
	}
	if b.last == nil {
		b.last = map[caller]answer{}
	}
	b.last[who] = answer{result: res, asked: r.asked}
}

func (b *Book) lastLocked(who caller) (answer, bool) {
	a, ok := b.last[who]
	return a, ok && time.Since(a.asked) <= standInFor
}

// standInLocked is what a message goes with instead of read r's answer. It is the last text alone: no revision (it is
// not a new read, so it orders nothing), no recovery (a pending one stays pending), no receipts and no compaction
// instructions (nil leaves the node's own). An empty text changes nothing the conversation has seen, so a context is
// left out whole rather than sent in part: the node reads a missing section as one that is gone.
func (b *Book) standInLocked(who caller, r *reading) assistantwire.ContextResult {
	a, ok := b.lastLocked(who)
	if !ok || !r.mayStandIn() {
		return assistantwire.ContextResult{}
	}
	text, ok := atTime(a.result.Text, time.Now())
	if !ok {
		return assistantwire.ContextResult{}
	}
	return assistantwire.ContextResult{Text: text}
}

func standInName(out assistantwire.ContextResult) string {
	if out.Text == "" {
		return "no context"
	}
	return "the last one"
}

// guarded runs read and turns its panic into an error: on this goroutine the RPC peer's own recovery does not see it.
func guarded(ctx context.Context, read ReadFunc, logf func(string, ...any)) (out any, handled bool, err error) {
	defer func() {
		if v := recover(); v != nil {
			logf("assistant: context panicked: %v\n%s", v, debug.Stack())
			out, handled, err = nil, true, fmt.Errorf("assistant.context panicked: %v", v)
		}
	}()
	return read(ctx)
}

type readingKey struct{}

// reading is one read under way, carried in its context.
type reading struct {
	asked    time.Time
	done     chan struct{} // closed once out, handled and err are in
	out      any
	handled  bool
	err      error
	finished bool // under Book.mu

	mu         sync.Mutex
	authorized bool
	left       bool // the message went without this read
	begin      func(*memrecall.TurnDedup)
	step       string
	stepAt     time.Time
	took       []string
}

func newReading() *reading {
	now := time.Now()
	return &reading{asked: now, done: make(chan struct{}), step: "authority", stepAt: now}
}

func readingOf(ctx context.Context) *reading {
	r, _ := ctx.Value(readingKey{}).(*reading)
	return r
}

// Step names what the read in ctx does from here on, for the log of a slow one.
func Step(ctx context.Context, name string) {
	r := readingOf(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.took = append(r.took, r.stepLocked())
	r.step, r.stepAt = name, time.Now()
}

// Authorized says the caller of the read in ctx passed its checks and may see the conversation's context: from here on
// the last answer may stand in for this one.
func Authorized(ctx context.Context) {
	if r := readingOf(ctx); r != nil {
		r.mu.Lock()
		r.authorized = true
		r.mu.Unlock()
	}
	Step(ctx, "roles")
}

// BeginTurn runs begin with what the message carries already, which the turn's own recall then leaves out. A message
// that went without this read carries none of it, so begin gets nil then, whichever comes first.
func BeginTurn(ctx context.Context, sent *memrecall.TurnDedup, begin func(*memrecall.TurnDedup)) {
	r := readingOf(ctx)
	if r == nil {
		begin(sent)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.left {
		sent = nil
	}
	begin(sent)
	r.begin = begin
}

func (r *reading) leave() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.left = true
	if r.begin != nil {
		r.begin(nil)
	}
}

func (r *reading) mayStandIn() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.authorized
}

func (r *reading) steps() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(append(r.took[:len(r.took):len(r.took)], r.stepLocked()), ", ")
}

func (r *reading) stepLocked() string {
	return r.step + " " + time.Since(r.stepAt).Round(time.Millisecond).String()
}
