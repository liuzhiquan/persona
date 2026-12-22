package channelpace

import (
	"time"

	"github.com/nwverse/persona/server/internal/assistant/writerlease"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/proto"
)

// answeredKeepFor is how long a completed channel answer suppresses the same turn's mirror and stays in the
// channels report.
const answeredKeepFor = time.Hour

// EndedAsk is the latest ask that ended in a channel without being answered there.
type EndedAsk struct {
	ask *channel.Ask
	at  time.Time
}

// NewEndedAsk records a at.
func NewEndedAsk(a *channel.Ask, at time.Time) EndedAsk { return EndedAsk{ask: a, at: at} }

// Ask is the ended ask.
func (e EndedAsk) Ask() *channel.Ask { return e.ask }

// At is when it ended.
func (e EndedAsk) At() time.Time { return e.at }

// Ledger owns the channels' in-memory dedupe, occurrence and follow marks. It has no lock of its own: every method
// runs under the channels book mutex, after routingMu where that lock is taken, so the existing routingMu -> book
// order is unchanged. The zero value is ready for use.
type Ledger struct {
	// answered: conversation -> when its last run was answered (no "finished" push, no mirror for it).
	answered map[[2]string]time.Time
	// notified: channel + conversation (machine, session) -> when its notify_user copy arrived.
	notified map[[3]string]time.Time
	// answering: the runs whose answer is going out now (finishChannelRun): a later message is not folded into them.
	answering map[string]bool
	// follows: how many runs follow each conversation (session.follow).
	follows map[[2]string]int
	// followRetry: the followed conversations whose session.follow failed -> when a run's watcher asks again.
	followRetry map[[2]string]time.Time
	// announced: the cards this process heard of; announcedOccurrence distinguishes a same-ID replacement.
	announced           map[string]bool
	announcedOccurrence map[string]time.Time
	// ended: the cards that ended lately; endedOccurrence distinguishes a same-ID replacement.
	ended           map[string]time.Time
	endedOccurrence map[string]time.Time
	// lastEnded: channel -> its latest ask that ended without being answered there.
	lastEnded map[string]EndedAsk
	connected bool
}

// SetAnswering marks run id as sending its answer, or clears that mark.
func (l *Ledger) SetAnswering(id string, on bool) {
	if on {
		if l.answering == nil {
			l.answering = map[string]bool{}
		}
		l.answering[id] = true
		return
	}
	delete(l.answering, id)
}

// Answering reports whether id's answer is going out now.
func (l *Ledger) Answering(id string) bool { return l.answering[id] }

// AnsweringCount reports how many answers are going out now.
func (l *Ledger) AnsweringCount() int { return len(l.answering) }

// MarkAnswered records that a run answered machine/session, pruning expired answer marks.
func (l *Ledger) MarkAnswered(machine, session string, now time.Time) {
	if l.answered == nil {
		l.answered = map[[2]string]time.Time{}
	}
	for k, at := range l.answered {
		if now.Sub(at) > answeredKeepFor {
			delete(l.answered, k)
		}
	}
	l.answered[[2]string{machine, session}] = now
}

// AnsweredAt returns the recorded answer time for machine/session.
func (l *Ledger) AnsweredAt(machine, session string) (time.Time, bool) {
	at, ok := l.answered[[2]string{machine, session}]
	return at, ok
}

// AnsweredWithin reports whether machine/session was answered within window before now.
func (l *Ledger) AnsweredWithin(machine, session string, window time.Duration, now time.Time) bool {
	at, ok := l.answered[[2]string{machine, session}]
	return ok && now.Sub(at) < window
}

// AnsweredRecent prunes answer marks older than an hour and returns a copy of the rest for the channels report.
func (l *Ledger) AnsweredRecent(now time.Time) map[[2]string]time.Time {
	for k, at := range l.answered {
		if now.Sub(at) > answeredKeepFor {
			delete(l.answered, k)
		}
	}
	out := make(map[[2]string]time.Time, len(l.answered))
	for k, at := range l.answered {
		out[k] = at
	}
	return out
}

// MarkPushed records a delivered notify_user copy for channel/machine/session.
func (l *Ledger) MarkPushed(channel, machine, session string, now time.Time) {
	if l.notified == nil {
		l.notified = map[[3]string]time.Time{}
	}
	MarkPushed(l.notified, [3]string{channel, machine, session}, now)
}

// PushedLately reports whether a notify_user copy reached channel/machine/session in the recent window.
func (l *Ledger) PushedLately(channel, machine, session string, now time.Time) bool {
	return PushedLately(l.notified, [3]string{channel, machine, session}, now)
}

// Follow adds one run following machine/session and reports whether this is the first.
func (l *Ledger) Follow(machine, session string) bool {
	k := [2]string{machine, session}
	if l.follows == nil {
		l.follows = map[[2]string]int{}
	}
	l.follows[k]++
	return l.follows[k] == 1
}

// Followers reports how many runs currently follow machine/session.
func (l *Ledger) Followers(machine, session string) int {
	return l.follows[[2]string{machine, session}]
}

// FollowResult records the outcome of a session.follow call. A failed call is retried at retryAt while a run still
// follows the conversation; success or no remaining follower clears the retry.
func (l *Ledger) FollowResult(machine, session string, failed bool, retryAt time.Time) {
	k := [2]string{machine, session}
	if !failed || l.follows[k] <= 0 {
		delete(l.followRetry, k)
		return
	}
	if l.followRetry == nil {
		l.followRetry = map[[2]string]time.Time{}
	}
	l.followRetry[k] = retryAt
}

// TakeFollowRetry reports whether a due follow retry should run and consumes its schedule so only one watcher asks.
func (l *Ledger) TakeFollowRetry(machine, session string, now time.Time) bool {
	k := [2]string{machine, session}
	at, ok := l.followRetry[k]
	if !ok || now.Before(at) {
		return false
	}
	delete(l.followRetry, k)
	return true
}

// Unfollow removes one follow and reports whether it was the last, in which case the caller unbinds the session.
func (l *Ledger) Unfollow(machine, session string) bool {
	k := [2]string{machine, session}
	l.follows[k]--
	if l.follows[k] > 0 {
		return false
	}
	delete(l.follows, k)
	delete(l.followRetry, k)
	return true
}

// FollowKeys returns the conversations with at least one follower.
func (l *Ledger) FollowKeys() [][2]string {
	keys := make([][2]string, 0, len(l.follows))
	for k := range l.follows {
		keys = append(keys, k)
	}
	return keys
}

// CatchUp folds a hub interaction snapshot into the announcement and terminal occurrence maps. It returns the
// interactions to announce and the asks to close; the first snapshot since connection only notes the current state.
func (l *Ledger) CatchUp(interactions []proto.Interaction, asks []*channel.Ask) CatchUpResult {
	first := !l.connected
	l.connected = true
	if l.announced == nil {
		l.announced, l.announcedOccurrence = EnsureAnnounceMaps(l.announced, l.announcedOccurrence)
	}
	return ReconcileCatchUp(first, interactions, asks, l.announced, l.announcedOccurrence, l.endedOccurrence)
}

// AcceptAnnouncement applies an interaction announcement and reports whether it is a new occurrence to fan out.
func (l *Ledger) AcceptAnnouncement(ix proto.Interaction) bool {
	accept, announced, occurrence := AnnounceAccept(l.announced, l.announcedOccurrence, l.ended, l.endedOccurrence, ix.ID, ix.CreatedAt)
	l.announced, l.announcedOccurrence = announced, occurrence
	return accept
}

// Announced reports whether id was announced or held as announced.
func (l *Ledger) Announced(id string) bool { return l.announced[id] }

// AnnouncedAt returns the occurrence timestamp recorded for id's announcement, or the zero time.
func (l *Ledger) AnnouncedAt(id string) time.Time { return l.announcedOccurrence[id] }

// HoldAnnounced marks id as announced without an occurrence timestamp, for a card seen before the node acknowledged it.
func (l *Ledger) HoldAnnounced(id string) {
	l.announced = HoldAnnounced(l.announced, id)
}

// ApplyEnded records an interaction ending and clears the matching announcement state.
func (l *Ledger) ApplyEnded(ix proto.Interaction, now time.Time) {
	l.ended, l.endedOccurrence = EndedApplyMaps(l.ended, l.endedOccurrence, l.announced, l.announcedOccurrence, ix.ID, ix.CreatedAt, now)
}

// Ended reports whether id ended lately.
func (l *Ledger) Ended(id string) bool {
	_, ok := l.ended[id]
	return ok
}

// EndedAt returns the recorded occurrence time of id's end, or the zero time.
func (l *Ledger) EndedAt(id string) time.Time { return l.endedOccurrence[id] }

// EndedFor reports whether ix is an old occurrence whose end should suppress it.
func (l *Ledger) EndedFor(ix proto.Interaction) bool {
	return EndedFor(ix, l.ended, l.endedOccurrence, l.announcedOccurrence)
}

// ReopenScreenEnd clears an ended marker when a screen card is explicitly escalated again as a new occurrence.
func (l *Ledger) ReopenScreenEnd(ix proto.Interaction) {
	if endedAt, ok := l.endedOccurrence[ix.ID]; ok {
		if !endedAt.Equal(ix.CreatedAt) {
			delete(l.ended, ix.ID)
			delete(l.endedOccurrence, ix.ID)
		}
	} else if ended, ok := l.ended[ix.ID]; ok && ended.Before(ix.CreatedAt) {
		delete(l.ended, ix.ID)
	}
}

// NoteEnded remembers a as its channel's latest ask that ended without being answered there.
func (l *Ledger) NoteEnded(a *channel.Ask, now time.Time) {
	if l.lastEnded == nil {
		l.lastEnded = map[string]EndedAsk{}
	}
	if previous, ok := l.lastEnded[a.Channel]; ok && EndedAskStale(previous.ask, a) {
		return
	}
	l.lastEnded[a.Channel] = NewEndedAsk(a, now)
}

// LastEnded returns channel's latest ended ask and when it was recorded.
func (l *Ledger) LastEnded(id string) (*channel.Ask, time.Time, bool) {
	e, ok := l.lastEnded[id]
	return e.ask, e.at, ok
}

// DeleteLastEnded forgets channel's latest ended ask.
func (l *Ledger) DeleteLastEnded(id string) { delete(l.lastEnded, id) }

// HandoverSnapshot packs the Class-C answered/notified marks for the channel_and_push_mem participant. The caller
// holds the channels book lock.
func (l *Ledger) HandoverSnapshot(keep func(time.Time) bool, limit int) (map[string]time.Time, map[string]time.Time) {
	return writerlease.PackMap2(l.answered, keep, limit), writerlease.PackMap3(l.notified, keep, limit)
}

// HandoverRestore merges packed answered/notified marks into the live ledger, filtering stale entries. The caller
// holds the channels book lock.
func (l *Ledger) HandoverRestore(answered, notified map[string]time.Time, keep func(time.Time) bool) {
	writerlease.UnpackMap2(&l.answered, answered, keep)
	writerlease.UnpackMap3(&l.notified, notified, keep)
}
