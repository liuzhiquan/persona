package docwriter_test

import (
	"context"
	"testing"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/materialalgo"
)

func TestPutRecordingPersistsTopLevelAttendance(t *testing.T) {
	for _, role := range []string{"off", "participant", "listener"} {
		t.Run(role, func(t *testing.T) {
			ctx := context.Background()
			st, svc := newMemService(t)

			first := meetingUpload()
			if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
				ID: testDomain, Upload: first, Attendance: "participant",
			}); err != nil {
				t.Fatalf("seed upload: %v", err)
			}

			second := meetingUpload()
			second.Revision = 2
			out, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
				ID: testDomain, Upload: second, Attendance: role,
			})
			if err != nil {
				t.Fatalf("second upload: %v", err)
			}
			wantStored := role
			wantResponse := role
			if role == "off" {
				wantStored = ""
				wantResponse = "off"
			}
			meta := metaOf(t, st, testDomain)
			if meta.Attendance != wantStored {
				t.Fatalf("meta.attendance = %q, want %q", meta.Attendance, wantStored)
			}
			if meta.AttendingSession != nil {
				t.Fatalf("meta.attending_session = %+v, want nil for main-chat upload", meta.AttendingSession)
			}
			if out.Attendance != wantResponse || out.AttendanceProblem != "" {
				t.Fatalf("out attendance/problem = %q/%q, want %q/empty", out.Attendance, out.AttendanceProblem, wantResponse)
			}
		})
	}
}

func TestPutRecordingAttendanceNormalizationDoesNotFailUpload(t *testing.T) {
	tests := []struct {
		name     string
		kind     string
		role     string
		bad      bool
		problem  string
		wantMeta string
	}{
		{name: "unknown role", kind: "meeting", role: "host", problem: "unknown_role"},
		{name: "wrong json type", kind: "meeting", bad: true, problem: "unknown_role"},
		{name: "day recording", kind: "day", role: "participant", problem: "not_meeting"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st, svc := newMemService(t)
			u := meetingUpload()
			u.Kind = materialalgo.UploadKind(tc.kind)
			if tc.kind == "day" {
				u.Day, u.TZ = "2026-11-11", "Asia/Shanghai"
			}
			out, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
				ID: testDomain, Upload: u, Attendance: tc.role, AttendanceBad: tc.bad,
			})
			if err != nil {
				t.Fatalf("upload rejected: %v", err)
			}
			if out.Attendance != "off" || out.AttendanceProblem != tc.problem {
				t.Fatalf("attendance/problem = %q/%q, want off/%q", out.Attendance, out.AttendanceProblem, tc.problem)
			}
			if got := metaOf(t, st, testDomain).Attendance; got != tc.wantMeta {
				t.Fatalf("meta.attendance = %q, want empty", got)
			}
		})
	}
}

func TestPutRecordingReturnsBusinessRevisionOnStoredAndStaleWrites(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	u := meetingUpload()
	u.Revision = 5
	if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{ID: testDomain, Upload: u}); err != nil {
		t.Fatalf("seed revision 5: %v", err)
	}
	snap, err := st.ReadSnapshot(ctx, did(testDomain), kbdoc.DocMeta)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision == 0 {
		t.Fatal("seed CAS revision is zero")
	}

	stale := meetingUpload()
	stale.Revision = 4
	out, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{ID: testDomain, Upload: stale})
	if err != nil {
		t.Fatalf("stale put: %v", err)
	}
	if out.MetaRevision != 5 {
		t.Fatalf("stale MetaRevision = %d, want 5", out.MetaRevision)
	}
	if out.Revision != snap.Revision {
		t.Fatalf("stale CAS revision = %d, want %d", out.Revision, snap.Revision)
	}
	if out.MetaRevision == out.Revision {
		t.Fatalf("test did not distinguish business and CAS revisions: both %d", out.Revision)
	}

	next := meetingUpload()
	next.Revision = 6
	out, err = svc.PutRecording(ctx, docwriter.PutRecordingRequest{ID: testDomain, Upload: next})
	if err != nil {
		t.Fatalf("newer put: %v", err)
	}
	if out.MetaRevision != 6 || metaOf(t, st, testDomain).Revision != 6 {
		t.Fatalf("stored/out business revision = %d/%d, want 6", metaOf(t, st, testDomain).Revision, out.MetaRevision)
	}
	if out.Revision == out.MetaRevision {
		t.Fatalf("successful CAS and business revisions unexpectedly equal: %d", out.Revision)
	}
}

func TestAppendDayReturnsBusinessRevisionNotCASRevision(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	u := meetingUpload()
	u.Kind = materialalgo.KindDay
	u.Day, u.TZ = "2026-11-11", "Asia/Shanghai"
	u.Revision = 5
	u.Segments = nil
	if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{ID: dayID, Upload: u}); err != nil {
		t.Fatalf("seed day: %v", err)
	}
	from := 0
	out, err := svc.AppendDay(ctx, docwriter.AppendDayRequest{
		ID: dayID,
		Append: materialalgo.Append{
			Base: 5, Revision: 6, From: &from,
			Segments: []materialalgo.Segment{{Start: 0, End: 1, Text: "one"}},
		},
	})
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	if out.MetaRevision != 6 || metaOf(t, st, dayID).Revision != 6 {
		t.Fatalf("business revision out/meta = %d/%d, want 6", out.MetaRevision, metaOf(t, st, dayID).Revision)
	}
	if out.Revision == out.MetaRevision {
		t.Fatalf("CAS and business revisions unexpectedly equal: %d", out.Revision)
	}
}
