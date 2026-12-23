package docwriter

import (
	"errors"
	"fmt"
)

// Domain failures of the live-log, meeting-conversation and speaker writers.
// They mirror the legacy writers' contract sentinels so HTTP handlers map them
// to the same status codes and wire codes.
var (
	// ErrNotAttending reports that a recording's stored attendance is off.
	ErrNotAttending = errors.New("Persona does not attend this recording")
	// ErrLiveGap reports that the upload starts past the positions held; a
	// LiveGapError carries how many positions the hub holds.
	ErrLiveGap = errors.New("live sentences are missing before from")
	// ErrLiveFull reports that the live log reached its position or byte cap.
	ErrLiveFull = errors.New("the live log of this recording is full")
	// ErrBadLive reports an invalid live request (negative from or too many sentences).
	ErrBadLive = errors.New("invalid live sentences")
	// ErrHubTranscribes reports a phone live append on a hub-transcribed meeting.
	ErrHubTranscribes = errors.New("the hub transcribes this meeting")
	// ErrNotHub reports an audio operation on a recording not transcribed on the hub.
	ErrNotHub = errors.New("this recording is not transcribed on the hub")
	// ErrTranscriptionFinal reports that the final pass has started or run.
	ErrTranscriptionFinal = errors.New("the final pass has started")
	// ErrRecordingStopped reports that the hub closed the meeting and refuses audio past its end.
	ErrRecordingStopped = errors.New("the recording was stopped by the hub")
	// ErrSpeakersStale reports a speaker edit built from an old speakers revision.
	ErrSpeakersStale = errors.New("speakers changed; reload and try again")
	// ErrSpeakersCleared reports an edit or import after speakers were cleared.
	ErrSpeakersCleared = errors.New("speakers were cleared for this meeting")
	// ErrBadSpeakers reports an invalid speaker edit or timeline import.
	ErrBadSpeakers = errors.New("invalid speaker request")
	// ErrSpeakersTooLarge reports a timeline import over the turn cap.
	ErrSpeakersTooLarge = errors.New("too many speaker turns")
	// ErrReadOnly reports a write refused because the knowledge base is read-only.
	ErrReadOnly = errors.New("knowledge base is read-only")
	// ErrRecordingDeleted reports that the recording was deleted (tombstoned)
	// rather than never uploaded (ErrNotFound).
	ErrRecordingDeleted = errors.New("recording was deleted")
)

// liveGapError is ErrLiveGap with the number of positions the hub holds.
type liveGapError struct{ Next int }

// LiveGapError is the exported alias of the gap error shape.
type LiveGapError = liveGapError

func (e liveGapError) Error() string { return fmt.Sprintf("%v: send from %d", ErrLiveGap, e.Next) }

func (e liveGapError) Unwrap() error { return ErrLiveGap }

// As lets errors.As find both LiveGapError and *LiveGapError.
func (e liveGapError) As(target any) bool {
	if p, ok := target.(**LiveGapError); ok {
		c := e
		*p = &c
		return true
	}
	return false
}
