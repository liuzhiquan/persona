package docwriter_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
)

func meetingJSON(t *testing.T, ctx context.Context, st *memKBStore, id string) map[string]json.RawMessage {
	t.Helper()
	snap, err := st.ReadSnapshot(ctx, did(id), "meeting")
	if err != nil {
		t.Fatalf("read meeting: %v", err)
	}
	out := map[string]json.RawMessage{}
	for _, p := range snap.Parts {
		if string(p.Kind) == "meeting" && len(p.Content) > 0 {
			if err := json.Unmarshal(p.Content, &out); err != nil {
				t.Fatalf("decode meeting: %v", err)
			}
		}
	}
	return out
}

func TestPutRecordingAttendingSessionAndPrivateFields(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	u := meetingUpload()
	ref := &docwriter.SessionRef{MachineID: "m1", SessionID: "s1"}
	out, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
		ID: testDomain, Upload: u, Attendance: "participant", AttendingSession: ref, PrivateSet: true, Private: true,
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if out.Attendance != "participant" || out.AttendanceProblem != "" {
		t.Fatalf("attendance = %q problem=%q", out.Attendance, out.AttendanceProblem)
	}
	meta := metaOf(t, st, testDomain)
	if meta.Attendance != "participant" || meta.AttendingSession == nil ||
		meta.AttendingSession.MachineID != "m1" || meta.AttendingSession.SessionID != "s1" {
		t.Fatalf("meta attendance/session = %+v", meta.AttendingSession)
	}
	meet := meetingJSON(t, ctx, st, testDomain)
	if string(meet["private"]) != "true" {
		t.Fatalf("private = %s", meet["private"])
	}

	// A later upload cannot clear the first private mark.
	u2 := meetingUpload()
	u2.Revision = 2
	if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
		ID: testDomain, Upload: u2, Attendance: "participant", PrivateSet: true, Private: false,
	}); err != nil {
		t.Fatalf("second put: %v", err)
	}
	if got := string(meetingJSON(t, ctx, st, testDomain)["private"]); got != "true" {
		t.Fatalf("private changed to %s", got)
	}
}

func TestPutRecordingAttendingSessionProblemsDoNotFailUpload(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		role    string
		ref     *docwriter.SessionRef
		bad     bool
		problem string
	}{
		{"one id", "participant", &docwriter.SessionRef{MachineID: "m1"}, false, "bad_session"},
		{"wrong shape", "participant", nil, true, "bad_session"},
		{"unknown role", "host", nil, false, "unknown_role"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, svc := newMemService(t)
			out, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
				ID: testDomain, Upload: meetingUpload(), Attendance: tc.role,
				AttendingSession: tc.ref, AttendingSessionBad: tc.bad,
			})
			if err != nil {
				t.Fatalf("upload failed: %v", err)
			}
			if out.Attendance != "off" || out.AttendanceProblem != tc.problem {
				t.Fatalf("attendance/problem = %q/%q, want off/%q", out.Attendance, out.AttendanceProblem, tc.problem)
			}
			meta := metaOf(t, st, testDomain)
			if meta.Attendance != "" || meta.AttendingSession != nil {
				t.Fatalf("stored attendance/session = %q/%+v", meta.Attendance, meta.AttendingSession)
			}
		})
	}
}

func TestPutRecordingRoomUploadClearsTopLevelAttendance(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	out, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
		ID: testDomain, Upload: meetingUpload(), Attendance: "participant",
		Room: &docwriter.RoomUpload{Attendance: "notes"},
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if !out.Room || out.RoomProblem != "" {
		t.Fatalf("room = %v problem=%q", out.Room, out.RoomProblem)
	}
	if out.Attendance != "notes" {
		t.Fatalf("attendance = %q, want notes", out.Attendance)
	}
	meta := metaOf(t, st, testDomain)
	if meta.Attendance != "" || meta.AttendingSession != nil {
		t.Fatalf("top-level attendance survived room upload: %q", meta.Attendance)
	}
	meet := meetingJSON(t, ctx, st, testDomain)
	if string(meet["room"]) == "" {
		t.Fatal("meeting.json has no room block")
	}
	var room struct {
		State      string `json:"state"`
		Attendance string `json:"attendance"`
	}
	_ = json.Unmarshal(meet["room"], &room)
	if room.State != "none" || room.Attendance != "notes" {
		t.Fatalf("room = %+v", room)
	}
}

func TestPutRecordingTranscriptionModeResponse(t *testing.T) {
	ctx := context.Background()
	_, svc := newMemService(t)
	out, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
		ID: testDomain, Upload: meetingUpload(), Transcription: "hub",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if out.Transcription != "hub" || out.TranscriptionProblem != "" {
		t.Fatalf("transcription = %q problem=%q", out.Transcription, out.TranscriptionProblem)
	}
}
