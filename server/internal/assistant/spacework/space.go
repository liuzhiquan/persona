package spacework

import (
	"context"
	"errors"
	"slices"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/proto"
)

// ErrHealthDisabled is returned when a caller attempts to start or write to a Health conversation while Health is off.
var ErrHealthDisabled = errors.New("health module is disabled")

// RecordingCapabilities are the manager hello capabilities owned by the recording module.
var RecordingCapabilities = []string{
	assistantwire.CapabilityMeetingAttendance, assistantwire.CapabilityMeetingConversation,
	assistantwire.CapabilityMeetingPhotos, assistantwire.CapabilityMeetingLiveView,
	assistantwire.CapabilityMeetingHighlights, assistantwire.CapabilityMeetingNotes,
	assistantwire.CapabilityMeetingEcho, assistantwire.CapabilityMeetingTranscription,
	assistantwire.CapabilityMeetingSpeakers, assistantwire.CapabilityRecordingDay,
}

// FilterRecordingCapabilities removes recording module capabilities from caps when recordingOn is false.
func FilterRecordingCapabilities(caps []string, recordingOn bool) []string {
	if recordingOn {
		return caps
	}
	return slices.DeleteFunc(caps, func(c string) bool { return slices.Contains(RecordingCapabilities, c) })
}

// FilterHealthCapabilities removes Health module capabilities from caps when healthOn is false.
func FilterHealthCapabilities(caps []string, healthOn bool) []string {
	if healthOn {
		return caps
	}
	return slices.DeleteFunc(caps, func(c string) bool {
		return c == assistantwire.CapabilityHealthTell || c == assistantwire.CapabilityHealthIntake ||
			c == assistantwire.CapabilityHealthItems || c == assistantwire.CapabilityHealthStrength
	})
}

// HealthWriteDisabled reports whether writes/sends/resumes into (machine, sid) are blocked because Health is off.
func HealthWriteDisabled(
	ctx context.Context,
	healthOn bool,
	machine, sid string,
	session func(context.Context, string, string) (proto.Session, bool),
	selfSpace func(context.Context, string) (string, bool),
	notedSpaces func(context.Context, []string) (map[string]string, error),
) bool {
	if healthOn || sid == "" {
		return false
	}
	if machine != "" {
		if c, ok := session(ctx, machine, sid); ok {
			return RunSpace(c) == identity.SpaceHealth
		}
	}
	if space, known := selfSpace(ctx, sid); known && space == identity.SpaceHealth {
		return true
	}
	if noted, err := notedSpaces(ctx, []string{sid}); err == nil && noted[sid] == identity.SpaceHealth {
		return true
	}
	return false
}

// SpaceOf is the space of an assistant conversation: its own Space when the hub set it, else its
// directory's. It is the state-independent form of the assistant root package's spaceOf.
func SpaceOf(c proto.Session) string {
	if c.Space != "" {
		return c.Space
	}
	return identity.SpaceOf(c.Cwd)
}

// RunSpace is the space a session works in for hiding and confirming: its own Space or its
// directory's, a directory inside a space counting as the space (SpaceAt: this only hides, so a
// subfolder counts).
func RunSpace(c proto.Session) string {
	if sp := SpaceOf(c); sp != "" {
		return sp
	}
	return identity.SpaceAt(c.Cwd)
}

// RunSessionSpace finds sid in a live session listing and returns its run space. A missing sid is not found.
func RunSessionSpace(list []proto.Session, sid string) (string, bool) {
	for _, c := range list {
		if c.SessionID == sid {
			return RunSpace(c), true
		}
	}
	return "", false
}
