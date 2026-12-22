package taint

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// Inputs queued ahead of a third-party message. A runtime that runs queued input as turns of their own, one after the
// other (Codex's queue, a Codex App's, the Antigravity companion's, a CLI's), runs an input queued ahead of the message
// (the owner's message, a wake) first. Where the node does not report which message each turn runs (node_turns.go),
// such an input takes a place in the line: sent while a turn is seen running, when it is sent; sent while none is, when
// the node answers or reports it queued (behind a turn not seen yet), where its send stood, ahead of the messages sent
// after it. A
// turn start takes a place as it takes a mark, so a message's mark behind it waits for a start of its own, and the end
// of the input's turn does not end it. The places taint nothing: a conversation with no third-party message asks the
// owner nothing more.
//
// Only the node's answer to an input's send takes its place out of the line before a turn start takes it: answered as
// not queued (the runtime took it at once, a repeat's first send too). What a list shows never makes a
// mark go sooner (fail closed): the places ahead of a mark stay until turn starts take them, so a runtime that takes
// queued input into the running turn, or into one turn, leaves the mark one turn longer for each; a list that shows the
// queue shorter ends only the places behind the line's last mark, whose inputs left the queue; and a turn end while the
// queue a list showed still holds an input gives the mark its start took back to the head of the line (queueHoldsLocked).

// queueSeen is what a session list last showed of a conversation's queue: how many inputs waited (n), and whether a
// list ever showed one waiting (shows: the runtime shows its queue, so a shorter one means inputs left it).
type queueSeen struct {
	n     int
	shows bool
	at    time.Time
}

// maxPendingSends bounds the sends of one input (one text sent again with no id) kept for the node's answer.
const maxPendingSends = 8

// unnamedSend is the input that stands, in Tracker.extDataPending, for the sends the manager heard of with neither an id
// nor words (one of a client that is not a person's): the node's answer names an input no send is known of.
const unnamedSend = "unnamed"

// pendingSends are the sends of an input made while no turn was seen running, oldest first, by when each went
// (Tracker.extDataSeq): one the node answers queued takes its place where it went (placeQueuedLocked).
type pendingSends struct {
	sent []uint64
	at   time.Time
}

// TrackInputQueued records the node's answer res to the send p of an input with no third-party content (the owner's
// message, a wake), whose place its send gave it (placeInputLocked): answered queued, the place stays, and an input
// with none gets one (placeQueuedLocked); answered not queued (an answer that says so: the runtime took it at once),
// its place goes, and the start it waited out passes to what stood behind it; an answer that does not say leaves it (the
// input may wait behind a turn). A repeat's answer (duplicate: nothing new went in) is its first send's: queued, that
// one may still wait, and takes the place its lost answer would have given it; sent_before does not say, so it may too.
// Words sent again with no id are answered in the order they went: an answer is the oldest send's still waiting for one,
// kept (pendLocked) or in the line.
func (e *Tracker) TrackInputQueued(machine string, p map[string]any, res json.RawMessage, now time.Time) {
	if e == nil || p == nil {
		return
	}
	session, _ := p["session_id"].(string)
	session, machine = strings.TrimSpace(session), strings.TrimSpace(machine)
	text, _ := p["text"].(string)
	source, _ := p["message_source"].(*proto.MessageSource)
	var answer struct {
		Queued     *bool `json:"queued"` // missing: the node did not say
		Duplicate  bool  `json:"duplicate"`
		SentBefore bool  `json:"sent_before"` // the hub's (session.send_once): a repeat it sent nothing for
	}
	key := handledHumanToken(turnMessageID(p), text)
	if session == "" || key == "" || DetectExternalDataTurn(text, source, source != nil && source.Kind == proto.SourceMeeting) != "" ||
		json.Unmarshal(res, &answer) != nil {
		return
	}
	now = e.at(now)
	e.mu.Lock()
	defer e.mu.Unlock()
	if id := turnMessageID(p); e.reportsLocked(externalDataKey{machine: machine, session: session}, now) || id != "" && e.markedLocked(machine, session, id) {
		return // a third-party message's send (named by its id alone): its own answer moves its mark (TrackSendAnswer)
	}
	line := e.extDataLines[session]
	i := slices.IndexFunc(line, func(m externalDataMark) bool { return m.reason == "" && m.id == key && m.on(machine) && !m.tried })
	if i >= 0 && e.pendingBeforeLocked(ranKey{session: session, id: key}, line[i].sent, now) {
		i = -1 // the same words sent before, while no turn was seen running, are answered first: this answer is theirs
	}
	k := ranKey{session: session, id: key}
	switch queued := answer.Queued != nil && *answer.Queued || answer.SentBefore; {
	case answer.Queued != nil && !queued && i >= 0:
		line = dropPlace(line, i)
	case i >= 0:
		line[i].tried = true
	case answer.Queued != nil && !queued, (answer.Duplicate || answer.SentBefore) && !e.pendingBeforeLocked(k, e.extDataSeq+1, now):
		e.pendingLocked(k, now) // the send is answered: not pending any more, and a repeat's first send was before
	case queued && (!strings.HasPrefix(key, "id:") || !slices.ContainsFunc(line, func(m externalDataMark) bool { return m.reason == "" && m.id == key && m.on(machine) })):
		line = e.placeQueuedLocked(machine, session, key, line, true, now) // a text sent again is another input
	default:
		e.pendingLocked(k, now) // answered: the send is not pending any more
	}
	e.setLineLocked(session, line, now)
}

// InputQueued records that the node answered queued the send into session on machine of the input named clientMsgID
// (or text, with none), whoever sent it (an app's message too): TrackInputQueued. One that is a third-party message's
// moves no mark (its send's answer does).
func (e *Tracker) InputQueued(machine, session, clientMsgID, text string, now time.Time) {
	p := map[string]any{"session_id": session, "client_msg_id": clientMsgID, "text": text}
	e.TrackInputQueued(machine, p, json.RawMessage(`{"queued":true}`), now)
}

// placeQueuedLocked gives the input key on machine that the node answered queued (tried), which has no place in line,
// one: where its send went while no turn was seen running (ahead of the messages sent after it); with no such send
// known (one the manager heard of with no id, or late), ahead of the line's first mark, failing closed; else at the
// end. At the head of the machine's line it waits out the start the entry behind it waited out: a turn not seen yet
// runs ahead of both. The answer may come late, after turn starts took the marks of messages sent after it (it comes
// over another connection than the session list): the last mark they took comes back too, ahead of the line
// (takenAfterLocked).
func (e *Tracker) placeQueuedLocked(machine, session, key string, line []externalDataMark, tried bool, now time.Time) []externalDataMark {
	_, running := e.extDataRunning[session]
	e.extDataSeq++
	m := externalDataMark{id: key, machine: machine, wait: markWait(len(line), running), tried: tried, at: now, sent: e.extDataSeq}
	at := len(line)
	sent, pending := e.pendingLocked(ranKey{session: session, id: key}, now)
	if pending {
		m.sent = sent
	}
	if j := slices.IndexFunc(line, func(o externalDataMark) bool {
		return o.on(machine) && (pending && o.sent > sent || !pending && o.reason != "")
	}); j >= 0 {
		at, m.wait = j, 0
		if slices.IndexFunc(line, func(o externalDataMark) bool { return o.on(machine) }) == j {
			m.wait, line[j].wait = line[j].wait, 0
		}
	}
	line = slices.Insert(line, at, m)
	if !pending { // the send the manager heard of with no name is its best guess
		sent, pending = e.pendingLocked(ranKey{session: session, id: unnamedSend}, now)
	}
	if back, ok := e.takenAfterLocked(machine, session, sent, pending, now); ok {
		line = slices.Insert(line, 0, back)
	}
	return line
}

// holdPlaceLocked gives the input key, which the node writes into session on machine now after holding it, the place at
// the head of the line: the next turn start is its own. A turn that ran meanwhile (the compaction's) may have taken its
// place, or, where the node's answer to its send has not come, the mark of a message sent after it, which comes back.
func (e *Tracker) holdPlaceLocked(machine, session, key string, now time.Time) {
	if e.reportsLocked(externalDataKey{machine: machine, session: session}, now) {
		return
	}
	line := slices.DeleteFunc(e.extDataLines[session], func(m externalDataMark) bool { return m.reason == "" && m.id == key && m.on(machine) })
	if sent, pending := e.pendingLocked(ranKey{session: session, id: key}, now); pending {
		if back, ok := e.takenAfterLocked(machine, session, sent, true, now); ok {
			line = slices.Insert(line, 0, back)
		}
	}
	e.extDataSeq++
	m := externalDataMark{id: key, machine: machine, tried: true, at: now, sent: e.extDataSeq}
	e.setLineLocked(session, slices.Insert(line, 0, m), now)
}

// takenAfterLocked takes back, for the head of the line, the last mark that a turn's start took in session on machine of
// a message sent after sent, whether that turn runs still, ended, or the owner's words ended its marks. An input sent at
// sent was queued ahead of the message, so each start that took such a mark ran the input before it: the message of the
// last one has not run, or runs now. It waits out no start: the one that took it went by. With no send known, any
// message may stand behind the input: the last mark comes back, once for each message (given).
func (e *Tracker) takenAfterLocked(machine, session string, sent uint64, known bool, now time.Time) (externalDataMark, bool) {
	var last externalDataMark
	drop := func() {}
	look := func(m externalDataMark, d func()) {
		if m.on(machine) && m.taken > last.taken && !m.expired(now) && (known && m.sent > sent || !known && !m.given) {
			last, drop = m, d
		}
	}
	forTurnKeys(e.extDataTaken, machine, session, func(k externalDataKey, m externalDataMark) {
		look(m, func() { delete(e.extDataTaken, k) })
	})
	for k, m := range e.extDataRan {
		if k.session == session {
			look(m, func() { delete(e.extDataRan, k) })
		}
	}
	drop()
	last.wait, last.given, last.at = 0, !known, now
	return last, last.taken > 0
}

// pendingLocked takes the oldest send of input k still waiting for the node's answer, within ExternalDataTurnTTL.
func (e *Tracker) pendingLocked(k ranKey, now time.Time) (uint64, bool) {
	p, ok := e.extDataPending[k]
	if !ok || now.Sub(p.at) > ExternalDataTurnTTL || len(p.sent) == 0 {
		delete(e.extDataPending, k)
		return 0, false
	}
	if sent := p.sent[0]; len(p.sent) > 1 {
		p.sent = p.sent[1:]
		e.extDataPending[k] = p
		return sent, true
	}
	delete(e.extDataPending, k)
	return p.sent[0], true
}

// pendingBeforeLocked reports whether a send of input k that went before sent, while no turn was seen running, still
// waits for the node's answer (within ExternalDataTurnTTL): a send's answer comes before the answer to one sent after it.
func (e *Tracker) pendingBeforeLocked(k ranKey, sent uint64, now time.Time) bool {
	p, ok := e.extDataPending[k]
	return ok && len(p.sent) > 0 && p.sent[0] < sent && now.Sub(p.at) <= ExternalDataTurnTTL
}

// pendLocked keeps the send of input k that went as sent, while no turn was seen running, for the node's answer. An id
// sent again while its send waits keeps that one.
func (e *Tracker) pendLocked(k ranKey, sent uint64, now time.Time) {
	p, ok := e.extDataPending[k]
	if ok && now.Sub(p.at) > ExternalDataTurnTTL {
		p, ok = pendingSends{}, false
	}
	if ok && len(p.sent) > 0 && strings.HasPrefix(k.id, "id:") {
		return
	}
	if e.extDataPending == nil {
		e.extDataPending = map[ranKey]pendingSends{}
	}
	if _, exists := e.extDataPending[k]; !exists && len(e.extDataPending) >= maxExternalDataMarks {
		for o, q := range e.extDataPending {
			if now.Sub(q.at) > ExternalDataTurnTTL || len(e.extDataPending) >= maxExternalDataMarks {
				delete(e.extDataPending, o)
			}
		}
	}
	if len(p.sent) >= maxPendingSends {
		p.sent = p.sent[1:]
	}
	p.sent, p.at = append(p.sent, sent), now
	e.extDataPending[k] = p
}

// markedLocked reports whether message id sent into session on machine has a mark: in the line, taken by a turn's
// start, or given to a turn the node reported.
func (e *Tracker) markedLocked(machine, session, id string) bool {
	_, _, taken := e.takenMarkLocked(machine, session, id)
	_, _, reported := e.nodeMarkLocked(machine, session, id)
	return lineIndex(e.extDataLines[session], machine, id) >= 0 || taken || reported
}

// dropPlace takes the place or mark at i out of line: a start it waited out passes to what stood behind it on its
// machine.
func dropPlace(line []externalDataMark, i int) []externalDataMark {
	m := line[i]
	line = slices.Delete(line, i, i+1)
	for j := i; m.wait > 0 && j < len(line); j++ {
		if line[j].on(m.machine) {
			line[j].wait = max(line[j].wait, m.wait)
			break
		}
	}
	return line
}

// InputSent records that an input with no third-party content (key: its id, or its text's digest, handledHumanToken)
// was sent into session on machine: it may wait behind a turn, and takes a place in the line (placeInputLocked).
func (e *Tracker) InputSent(machine, session, key string, now time.Time) {
	session, machine = strings.TrimSpace(session), strings.TrimSpace(machine)
	if e == nil || session == "" {
		return
	}
	now = e.at(now)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.placeInputLocked(machine, session, key, now)
}

// placeInputLocked gives the input key sent into session on machine a place at the end of the line when a turn is seen
// running there: it may wait behind that turn. Sent while none is, it waits for the node's answer (placeQueuedLocked).
// An id sent again keeps the place of its first send (the manager hears of one send both as the owner's words and as
// the app's message): the place it has, or, first heard of while no turn was seen running, where that send went, ahead
// of the messages sent after it, now that a turn is seen running as it goes in. A text sent again with no id gets a
// place of its own. A send with neither (key "") gets none, only its answer does: it is kept for that (unnamedSend).
// None where the node reports the conversation's turns.
func (e *Tracker) placeInputLocked(machine, session, key string, now time.Time) {
	if e.reportsLocked(externalDataKey{machine: machine, session: session}, now) {
		return
	}
	line, k, id := e.extDataLines[session], ranKey{session: session, id: key}, strings.HasPrefix(key, "id:")
	if id && slices.ContainsFunc(line, func(m externalDataMark) bool { return m.reason == "" && m.id == key && m.on(machine) }) {
		return
	}
	e.extDataSeq++
	_, running := e.extDataRunning[session]
	switch {
	case key == "":
		e.pendLocked(ranKey{session: session, id: unnamedSend}, e.extDataSeq, now)
	case !running:
		e.pendLocked(k, e.extDataSeq, now)
	case id && e.pendingBeforeLocked(k, e.extDataSeq, now):
		e.setLineLocked(session, e.placeQueuedLocked(machine, session, key, line, false, now), now) // the node's answer is to come
	default:
		e.setLineLocked(session, append(line, externalDataMark{id: key, machine: machine, at: now, sent: e.extDataSeq}), now)
	}
}

// NoteExternalDataQueue records how many inputs a session list row of the conversation on (machine, session) shows
// queued: a row whose turn runs (status working or blocked), or a stopped one (idle, interrupted, offline) that shows
// none. A done row leaves it as it was: a runtime may show a turn's end before its queue drains. Once a list showed one
// waiting, the places behind the line's last mark that a list showed waiting go once a later one shows fewer: their
// inputs left the queue (taken into another's turn, or taken back). The places ahead of a mark stay: what a list shows
// never lets a mark go sooner.
func (e *Tracker) NoteExternalDataQueue(machine, session, status string, queued int) {
	session, machine, queued = strings.TrimSpace(session), strings.TrimSpace(machine), max(queued, 0)
	runs := status == proto.StatusWorking || status == proto.StatusBlocked
	stopped := queued == 0 && (status == proto.StatusIdle || status == proto.StatusInterrupted || status == proto.StatusOffline)
	if e == nil || session == "" || !runs && !stopped {
		return
	}
	key := externalDataKey{machine: machine, session: session}
	now := e.nowUTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	q, had := e.extDataQueues[key]
	line := e.extDataLines[session]
	if _, holds := e.extDataTaken[key]; !had && (stopped || !holds && len(line) == 0) {
		return // nothing waits here for the queue to account for
	}
	if !had && len(e.extDataQueues) >= maxExternalDataMarks {
		e.pruneQueuesLocked(now)
	}
	if e.extDataQueues == nil {
		e.extDataQueues = map[externalDataKey]queueSeen{}
	}
	q.n, q.shows, q.at = queued, q.shows || queued > 0, now
	e.extDataQueues[key] = q
	if !q.shows {
		return
	}
	keep := queued // the newest places behind the last mark stand for the inputs still queued
	for i := len(line) - 1; i >= 0 && (line[i].reason == "" || !line[i].on(machine)); i-- {
		switch {
		case line[i].reason != "" || !line[i].on(machine):
		case keep > 0:
			keep--
			line[i].seen = true
		case line[i].seen:
			line = slices.Delete(line, i, i+1)
		}
	}
	e.setLineLocked(session, line, now)
}

// queueHoldsLocked reports whether the queue a list last showed for the conversation on k, within
// ExternalDataTurnTTL, held an input: the message of the mark the ending turn's start took may still wait in it (a
// runtime that shows a turn's end before its queue drains, or an input the list does not tell apart from it), so that
// turn may not have run it. A queue seen longer ago goes.
func (e *Tracker) queueHoldsLocked(k externalDataKey, now time.Time) bool {
	q, ok := e.extDataQueues[k]
	if ok && now.Sub(q.at) > ExternalDataTurnTTL {
		delete(e.extDataQueues, k)
		return false
	}
	return ok && q.n > 0
}

// pruneQueuesLocked drops the queues seen over ExternalDataTurnTTL ago and, while still full, the oldest.
func (e *Tracker) pruneQueuesLocked(now time.Time) {
	for k, q := range e.extDataQueues {
		if now.Sub(q.at) > ExternalDataTurnTTL {
			delete(e.extDataQueues, k)
		}
	}
	for len(e.extDataQueues) >= maxExternalDataMarks {
		oldest, first := externalDataKey{}, true
		for k, q := range e.extDataQueues {
			if at := e.extDataQueues[oldest].at; first || q.at.Before(at) || q.at.Equal(at) && k.before(oldest) {
				oldest, first = k, false
			}
		}
		delete(e.extDataQueues, oldest)
	}
}
