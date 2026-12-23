package recordingext

import (
	"net/http"

	"github.com/nwverse/persona/server/extensions/recording/meetingroom"
)

func (a *recordingAPI) handleStop(w http.ResponseWriter, r *http.Request) {
	out, err := a.app.rooms.StopMeeting(r.Context(), r.PathValue("id"), meetingroom.StopOptions{})
	if err != nil {
		writeRecordingError(w, err)
		return
	}
	// A stop from any client immediately closes an already-connected phone
	// audio socket so no PCM or live-transcription feed continues after stop.
	a.app.stopPhoneAudio(r.PathValue("id"), "recording_stopped")
	writeJSON(w, http.StatusOK, struct {
		State string `json:"state"`
	}{State: string(out.State)})
}
