package recordingext

import (
	"context"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/nwverse/persona/server/extensions/recording/livealgo"
	"github.com/nwverse/persona/server/extensions/recording/sessionport"
)

// goPhotoForward forwards queued room photos and pending withdrawals in a
// background task admitted through the extension's drain boundary.
func (a *runtimeApp) goPhotoForward(id string) {
	if a == nil || a.docs == nil {
		return
	}
	go func() {
		release, err := a.gate.admit()
		if err != nil {
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		a.forwardRoomPhotos(ctx, id)
	}()
}

// forwardRoomPhotos sends the recording's queued photos and pending
// withdrawals to its ready room conversation, advancing the photo book only
// after the host confirms the send.
func (a *runtimeApp) forwardRoomPhotos(ctx context.Context, id string) {
	if a == nil || a.sessions == nil || a.docs == nil {
		return
	}
	state, err := a.recordingState(ctx, id)
	if err != nil || state == nil || state.Room == nil || state.Room.State != "ready" ||
		state.Room.SessionID == "" || state.Room.MachineID == "" {
		return
	}
	queued, withdraw, err := a.photosForRoom(ctx, id)
	if err != nil || (len(queued) == 0 && len(withdraw) == 0) {
		return
	}
	target := sessionport.SessionRef{MachineID: state.Room.MachineID, SessionID: state.Room.SessionID}
	for _, w := range withdraw {
		msgID := fmt.Sprintf("photo-withdrawn-%s", w.ID)
		res, err := a.sessions.SendBound(ctx, sessionport.SendBoundRequest{
			DomainRef:       sessionport.DomainRef{RecordingID: id},
			Target:          target,
			Mode:            sessionport.BoundModeRoom,
			ClientMessageID: msgID,
			Text:            fmt.Sprintf("Photo %d was withdrawn.", w.N),
		})
		if err == nil && res.State == sessionport.BoundDeliverySent {
			_ = a.photoWithdrawn(ctx, id, w.N)
		}
	}
	for _, p := range queued {
		mime, data, err := a.photoImage(ctx, id, p.N)
		if err != nil {
			continue
		}
		if err := a.photoSending(ctx, id, p.N); err != nil {
			continue
		}
		msgID := fmt.Sprintf("photo-%s", p.ID)
		text := fmt.Sprintf("Photo %d at %s: caption %q, text %q. Call meeting_photo_note to store a note on it.",
			p.N, livealgo.MeetingClock(p.At), p.Caption, p.Text)
		res, err := a.sessions.SendBound(ctx, sessionport.SendBoundRequest{
			DomainRef:       sessionport.DomainRef{RecordingID: id},
			Target:          target,
			Mode:            sessionport.BoundModeRoom,
			ClientMessageID: msgID,
			Text:            text,
			Images:          []sessionport.Image{{Mime: mime, Data: base64.StdEncoding.EncodeToString(data)}},
		})
		if err == nil && res.State == sessionport.BoundDeliverySent {
			_ = a.photoForwarded(ctx, id, p.N)
		}
	}
}
