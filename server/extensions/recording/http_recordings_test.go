package recordingext

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
)

const httpContractID = "00000000-0000-4000-8000-000000000042"

type fakeRecordingDocs struct {
	putReq   docwriter.PutRecordingRequest
	putOut   *docwriter.WriteOutcome
	putErr   error
	putCalls int

	appendReq   docwriter.AppendDayRequest
	appendOut   *docwriter.WriteOutcome
	appendErr   error
	appendCalls int

	renameReq   docwriter.RenameRequest
	renameOut   *docwriter.WriteOutcome
	renameErr   error
	renameCalls int

	attendanceCalls int
	attendanceRole  string
	attendanceErr   error

	photoReq   docwriter.PhotoInput
	photoOut   *docwriter.PhotoOutcome
	photoErr   error
	photoCalls int

	deleteOut   *docwriter.DeleteOutcome
	deleteErr   error
	deleteCalls int
}

func (f *fakeRecordingDocs) PutRecording(_ context.Context, req docwriter.PutRecordingRequest) (*docwriter.WriteOutcome, error) {
	f.putCalls++
	f.putReq = req
	if f.putOut != nil || f.putErr != nil {
		return f.putOut, f.putErr
	}
	return &docwriter.WriteOutcome{Status: docwriter.StatusStored}, nil
}

func (f *fakeRecordingDocs) AppendDay(_ context.Context, req docwriter.AppendDayRequest) (*docwriter.WriteOutcome, error) {
	f.appendCalls++
	f.appendReq = req
	if f.appendOut != nil || f.appendErr != nil {
		return f.appendOut, f.appendErr
	}
	return &docwriter.WriteOutcome{Status: docwriter.StatusStored}, nil
}

func (f *fakeRecordingDocs) Rename(_ context.Context, req docwriter.RenameRequest) (*docwriter.WriteOutcome, error) {
	f.renameCalls++
	f.renameReq = req
	if f.renameOut != nil || f.renameErr != nil {
		return f.renameOut, f.renameErr
	}
	return &docwriter.WriteOutcome{}, nil
}

func (f *fakeRecordingDocs) SetAttendance(_ context.Context, _, role string) error {
	f.attendanceCalls++
	f.attendanceRole = role
	return f.attendanceErr
}

func (f *fakeRecordingDocs) AddPhoto(_ context.Context, _ string, in docwriter.PhotoInput, _ bool) (*docwriter.PhotoOutcome, error) {
	f.photoCalls++
	f.photoReq = in
	if f.photoOut != nil || f.photoErr != nil {
		return f.photoOut, f.photoErr
	}
	return &docwriter.PhotoOutcome{}, nil
}

func (f *fakeRecordingDocs) DeletePhoto(_ context.Context, _ string, _ int) (*docwriter.DeleteOutcome, error) {
	f.deleteCalls++
	if f.deleteOut != nil || f.deleteErr != nil {
		return f.deleteOut, f.deleteErr
	}
	return &docwriter.DeleteOutcome{}, nil
}

func serveRecordingHTTP(t *testing.T, docs recordingDocs, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	handler := newRecordingAPI(&runtimeApp{docs: docs})
	req := httptest.NewRequest(method, recordingAPIPrefix+path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeAPIError(t *testing.T, rec *httptest.ResponseRecorder) recordingAPIError {
	t.Helper()
	var body recordingAPIError
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body
}

func TestPhotoUploadDerivesDimensionsAndDigest(t *testing.T) {
	var pngBytes bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 3))
	if err := png.Encode(&pngBytes, img); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(pngBytes.Bytes())
	docs := &fakeRecordingDocs{}
	body, err := json.Marshal(struct {
		ID      string  `json:"id"`
		At      float64 `json:"at"`
		Mime    string  `json:"mime"`
		Data    string  `json:"data"`
		Text    string  `json:"text"`
		Caption string  `json:"caption"`
	}{
		ID: httpContractID, At: 1.5, Mime: "image/png", Data: data,
		Text: "  recognized text  ", Caption: " caption ",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := serveRecordingHTTP(t, docs, http.MethodPost, "/"+httpContractID+"/photos", string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if docs.photoCalls != 1 {
		t.Fatalf("AddPhoto calls = %d, want 1", docs.photoCalls)
	}
	got := docs.photoReq
	if got.Width != 2 || got.Height != 3 {
		t.Fatalf("dimensions = %dx%d, want 2x3", got.Width, got.Height)
	}
	if !bytes.Equal(got.Data, pngBytes.Bytes()) {
		t.Fatal("decoded image bytes differ")
	}
	if got.Text != "recognized text" || got.Caption != "caption" {
		t.Fatalf("text/caption = %q/%q, want trimmed values", got.Text, got.Caption)
	}
	canonical, err := json.Marshal([]any{1.5, "image/png", data, "  recognized text  ", " caption "})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(canonical)
	wantDigest := hex.EncodeToString(sum[:])
	if got.Digest != wantDigest {
		t.Fatalf("digest = %q, want %q", got.Digest, wantDigest)
	}
}

func TestPhotoUploadRejectsCorruptImageBeforeWrite(t *testing.T) {
	docs := &fakeRecordingDocs{}
	body := fmt.Sprintf(`{"id":%q,"at":1,"mime":"image/png","data":%q}`,
		httpContractID, base64.StdEncoding.EncodeToString([]byte("not a png")))
	rec := serveRecordingHTTP(t, docs, http.MethodPost, "/"+httpContractID+"/photos", body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if got := decodeAPIError(t, rec).Code; got != "bad_photo_data" {
		t.Fatalf("code = %q, want bad_photo_data", got)
	}
	if docs.photoCalls != 0 {
		t.Fatalf("AddPhoto calls = %d, want 0", docs.photoCalls)
	}
}

func TestPutUploadAttendanceGoesThroughDocumentWrite(t *testing.T) {
	for _, role := range []string{"off", "participant", "listener"} {
		t.Run(role, func(t *testing.T) {
			docs := &fakeRecordingDocs{putOut: &docwriter.WriteOutcome{
				Status: docwriter.StatusStored, Attendance: role,
			}}
			body := fmt.Sprintf(`{"revision":2,"kind":"meeting","attendance":%q}`, role)
			rec := serveRecordingHTTP(t, docs, http.MethodPut, "/"+httpContractID, body)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
			}
			if docs.putCalls != 1 || docs.putReq.Attendance != role || docs.putReq.AttendanceBad {
				t.Fatalf("put attendance = %q bad=%v calls=%d", docs.putReq.Attendance, docs.putReq.AttendanceBad, docs.putCalls)
			}
			if docs.attendanceCalls != 0 {
				t.Fatalf("meeting-room setter calls = %d, want 0", docs.attendanceCalls)
			}
			var response putRecordingResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Attendance != role {
				t.Fatalf("response attendance = %q, want %q", response.Attendance, role)
			}
		})
	}
}

func TestPutAndAppendReturnMetaRevisionNotCASRevision(t *testing.T) {
	t.Run("stale put", func(t *testing.T) {
		docs := &fakeRecordingDocs{putOut: &docwriter.WriteOutcome{
			Status: docwriter.StatusStale, Revision: 3, MetaRevision: 9, Attendance: "off",
		}}
		rec := serveRecordingHTTP(t, docs, http.MethodPut, "/"+httpContractID,
			`{"revision":4,"kind":"day"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
		var body struct {
			Revision int64 `json:"revision"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Revision != 9 {
			t.Fatalf("revision = %d, want business meta revision 9 (CAS was 3)", body.Revision)
		}
	})

	t.Run("append", func(t *testing.T) {
		docs := &fakeRecordingDocs{appendOut: &docwriter.WriteOutcome{
			Revision: 2, MetaRevision: 6, Next: 7, Status: docwriter.StatusStored,
		}}
		rec := serveRecordingHTTP(t, docs, http.MethodPost, "/"+httpContractID+"/segments",
			`{"base":5,"revision":6,"from":6.0,"segments":[]}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
		var body struct {
			Revision int64 `json:"revision"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Revision != 6 {
			t.Fatalf("revision = %d, want business meta revision 6 (CAS was 2)", body.Revision)
		}
		if docs.appendReq.Append.From == nil || *docs.appendReq.Append.From != 6 {
			t.Fatalf("from = %v, want parsed integral 6.0", docs.appendReq.Append.From)
		}
	})
}

func TestAppendRejectsNonIntegralFrom(t *testing.T) {
	docs := &fakeRecordingDocs{}
	rec := serveRecordingHTTP(t, docs, http.MethodPost, "/"+httpContractID+"/segments",
		`{"base":1,"revision":2,"from":12.5,"segments":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if got := decodeAPIError(t, rec).Code; got != "bad_from" {
		t.Fatalf("code = %q, want bad_from", got)
	}
	if docs.appendCalls != 0 {
		t.Fatalf("AppendDay calls = %d, want 0", docs.appendCalls)
	}
}

func TestAppendBodyLimitIs1MiBAndReturns413TooLarge(t *testing.T) {
	docs := &fakeRecordingDocs{}
	body := fmt.Sprintf(`{"base":1,"revision":2,"segments":[{"text":%q}]}`,
		strings.Repeat("x", maxSegmentsBody))
	rec := serveRecordingHTTP(t, docs, http.MethodPost, "/"+httpContractID+"/segments", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413; body=%s", rec.Code, rec.Body.String())
	}
	apiErr := decodeAPIError(t, rec)
	if apiErr.Code != "too_large" || apiErr.Error != "too_large" {
		t.Fatalf("code/error = %q/%q, want too_large", apiErr.Code, apiErr.Error)
	}
	if docs.appendCalls != 0 {
		t.Fatalf("AppendDay calls = %d, want 0", docs.appendCalls)
	}
}

func TestRenameRequiresExplicitTitle(t *testing.T) {
	for _, body := range []string{`{}`, `{"title":null}`} {
		docs := &fakeRecordingDocs{}
		rec := serveRecordingHTTP(t, docs, http.MethodPut, "/"+httpContractID+"/title", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400", body, rec.Code)
		}
		if got := decodeAPIError(t, rec).Code; got != "bad_title" {
			t.Fatalf("code = %q, want bad_title", got)
		}
		if docs.renameCalls != 0 {
			t.Fatalf("Rename calls = %d, want 0", docs.renameCalls)
		}
	}

	docs := &fakeRecordingDocs{}
	rec := serveRecordingHTTP(t, docs, http.MethodPut, "/"+httpContractID+"/title", `{"title":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("explicit empty title status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if docs.renameCalls != 1 {
		t.Fatalf("Rename calls = %d, want 1", docs.renameCalls)
	}
}

func TestRecordingErrorsAlwaysIncludeTopLevelCode(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "base changed", err: docwriter.BaseChangedError{Base: 4, Next: 7}, status: 409, code: "base_changed"},
		{name: "segments gap", err: docwriter.SegmentsGapError{Next: 7}, status: 409, code: "segments_gap"},
		{name: "day full", err: docwriter.DayFullError{Next: 9}, status: 413, code: "day_full"},
		{name: "not found", err: docwriter.ErrNotFound, status: 404, code: "recording_not_found"},
		{name: "expired", err: docwriter.ErrTranscriptExpired, status: 409, code: "transcript_expired"},
		{name: "not meeting", err: docwriter.ErrNotMeeting, status: 409, code: "not_meeting"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeRecordingError(rec, tc.err)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			body := decodeAPIError(t, rec)
			if body.Code != tc.code || body.Error != tc.code {
				t.Fatalf("code/error = %q/%q, want %q", body.Code, body.Error, tc.code)
			}
		})
	}
}

type codedDayAudioError string

func (e codedDayAudioError) Error() string { return string(e) }
func (e codedDayAudioError) Code() string  { return string(e) }

func TestDayAudioPublicErrorMapping(t *testing.T) {
	tests := []struct {
		bridgeCode string
		status     int
		code       string
	}{
		{bridgeCode: "not_found", status: 404, code: "recording_not_found"},
		{bridgeCode: "no_day_audio", status: 404, code: "no_day_audio"},
		{bridgeCode: "audio_changed", status: 409, code: "audio_changed"},
		{bridgeCode: "final", status: 409, code: "final"},
		{bridgeCode: "expired", status: 410, code: "expired"},
		{bridgeCode: "kb_read_only", status: 403, code: "kb_read_only"},
	}
	for _, tc := range tests {
		t.Run(tc.bridgeCode, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeDayAudioError(rec, codedDayAudioError(tc.bridgeCode))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			body := decodeAPIError(t, rec)
			if body.Code != tc.code || body.Error != tc.code {
				t.Fatalf("code/error = %q/%q, want %q", body.Code, body.Error, tc.code)
			}
		})
	}
}
