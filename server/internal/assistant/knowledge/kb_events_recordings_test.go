package knowledge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/recordingwire"
)

func TestKBEventsAndRecordingsBidirectionalLinks(t *testing.T) {
	s := newKBService(t, newFakeHub())
	e := kbEng(t, s)

	start := time.Date(2026, 12, 22, 0, 30, 0, 0, time.UTC) // 2026-12-21 16:30 PST
	ev := &kb.Item{
		Kind:    kb.KindEvent,
		ID:      "ev-sync-1",
		Title:   "Team sync",
		At:      start,
		Where:   "calendar",
		Content: "开始：2026-12-21 16:30 PST；结束：2026-12-21 18:00 PST（America/Los_Angeles）；地点：Room 5\n\nhttps://meetings.example.com/j/987654",
	}
	unsafeEv := &kb.Item{
		Kind:    kb.KindEvent,
		ID:      "ev-unsafe",
		Title:   "Unsafe link event",
		At:      start.Add(3 * time.Hour),
		URL:     "javascript:alert(1)",
		Content: "End: 2026-12-21 21:00 PST (America/Los_Angeles)",
	}
	for _, it := range []*kb.Item{ev, unsafeEv} {
		if err := e.Store.PutItem(it); err != nil {
			t.Fatal(err)
		}
	}

	r1Start := start.Add(59 * time.Minute)
	r1End := r1Start.Add(10 * time.Minute)
	r2Start := start.Add(75 * time.Minute)
	r2End := r2Start.Add(5 * time.Minute)
	for _, r := range []*recordingwire.Recording{
		{
			ID: "11111111-1111-4111-8111-111111111111", Name: "Part 1", Kind: recordingwire.RecordingMeeting,
			StartedAt: r1Start, EndedAt: &r1End, Duration: 600, Complete: true, Revision: 1,
			MinutesVersion: 1, MinutesState: recordingwire.MinutesReady,
			Meeting: &recordingwire.MeetingRef{Kind: recordingwire.MeetingRefEvents, ID: "ev-sync-1", Name: "Team sync"},
		},
		{
			ID: "22222222-2222-4222-8222-222222222222", Name: "Part 2", Kind: recordingwire.RecordingMeeting,
			StartedAt: r2Start, EndedAt: &r2End, Duration: 300, Complete: true, Revision: 1,
			MinutesState: recordingwire.MinutesPending,
			Meeting:      &recordingwire.MeetingRef{Kind: recordingwire.MeetingRefEvents, ID: "ev-sync-1", Name: "Team sync"},
		},
	} {
		metaPath := e.Store.Path(kb.KindRecording, string(r.ID), "meta.json")
		if err := os.MkdirAll(filepath.Dir(metaPath), 0o700); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(metaPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// GET /api/v1/kb/events exposes end_at, safe url, where, and linked recordings.
	evRec := httptest.NewRecorder()
	serveHTTP(s, evRec, httptest.NewRequest(http.MethodGet, "/api/v1/kb/events", nil))
	if evRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/kb/events: %d %s", evRec.Code, evRec.Body.String())
	}
	var evResp struct {
		Items []struct {
			ID         string    `json:"id"`
			StartAt    time.Time `json:"start_at"`
			EndAt      time.Time `json:"end_at"`
			URL        string    `json:"url"`
			Where      string    `json:"where"`
			Recordings []struct {
				ID             string `json:"id"`
				Name           string `json:"name"`
				MinutesVersion int    `json:"minutes_version"`
				MinutesState   string `json:"minutes_state"`
			} `json:"recordings"`
		} `json:"items"`
	}
	if err := json.Unmarshal(evRec.Body.Bytes(), &evResp); err != nil {
		t.Fatal(err)
	}
	if len(evResp.Items) != 2 {
		t.Fatalf("got %d events, want 2", len(evResp.Items))
	}
	for _, it := range evResp.Items {
		switch it.ID {
		case "ev-sync-1":
			wantEnd := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
			if !it.StartAt.Equal(start) || !it.EndAt.Equal(wantEnd) {
				t.Fatalf("ev-sync-1 span = %v..%v, want %v..%v", it.StartAt, it.EndAt, start, wantEnd)
			}
			if it.URL != "https://meetings.example.com/j/987654" {
				t.Fatalf("ev-sync-1 url = %q", it.URL)
			}
			if it.Where != "Room 5" {
				t.Fatalf("ev-sync-1 where = %q", it.Where)
			}
			if len(it.Recordings) != 2 || it.Recordings[0].ID != "11111111-1111-4111-8111-111111111111" || it.Recordings[1].ID != "22222222-2222-4222-8222-222222222222" {
				t.Fatalf("ev-sync-1 recordings = %+v", it.Recordings)
			}
			if it.Recordings[0].MinutesVersion != 1 || it.Recordings[0].MinutesState != "ready" || it.Recordings[1].MinutesState != "pending" {
				t.Fatalf("ev-sync-1 minutes fields = %+v", it.Recordings)
			}
		case "ev-unsafe":
			if it.URL != "" {
				t.Fatalf("unsafe URL leaked: %q", it.URL)
			}
		}
	}

	// GET /api/v1/kb/recordings exposes meeting_ref, start_at, end_at, duration, minutes_state.
	recW := httptest.NewRecorder()
	serveHTTP(s, recW, httptest.NewRequest(http.MethodGet, "/api/v1/kb/recordings", nil))
	if recW.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/kb/recordings: %d %s", recW.Code, recW.Body.String())
	}
	var recResp struct {
		Items []struct {
			ID           string    `json:"id"`
			StartAt      time.Time `json:"start_at"`
			EndAt        time.Time `json:"end_at"`
			Duration     float64   `json:"duration"`
			MinutesState string    `json:"minutes_state"`
			MeetingRef   *struct {
				Kind string `json:"kind"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"meeting_ref"`
		} `json:"items"`
	}
	if err := json.Unmarshal(recW.Body.Bytes(), &recResp); err != nil {
		t.Fatal(err)
	}
	if len(recResp.Items) != 2 {
		t.Fatalf("got %d recordings, want 2", len(recResp.Items))
	}
	for _, r := range recResp.Items {
		if r.MeetingRef == nil || r.MeetingRef.Kind != "events" || r.MeetingRef.ID != "ev-sync-1" || r.MeetingRef.Name != "Team sync" {
			t.Fatalf("recording %s meeting_ref = %+v", r.ID, r.MeetingRef)
		}
		if r.StartAt.IsZero() || r.EndAt.IsZero() || r.Duration <= 0 {
			t.Fatalf("recording %s missing span/duration: %+v", r.ID, r)
		}
	}
}
