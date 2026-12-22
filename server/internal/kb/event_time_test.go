package kb

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEventEffectiveEndAtAndURLParsing(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 22, 0, 30, 0, 0, time.UTC) // 2026-12-21 16:30 PST

	t.Run("explicit end_at takes precedence", func(t *testing.T) {
		explicit := start.Add(2 * time.Hour)
		it := &Item{
			Kind:    KindEvent,
			ID:      "ev-explicit",
			Title:   "Team sync",
			At:      start,
			EndAt:   explicit,
			Content: "开始：2026-12-21 16:30 PST；结束：2026-12-21 18:00 PST（America/Los_Angeles）",
		}
		if got := it.EffectiveEndAt(time.UTC); !got.Equal(explicit) {
			t.Fatalf("got %v, want %v", got, explicit)
		}
	})

	t.Run("chinese header with IANA zone and join link", func(t *testing.T) {
		it := &Item{
			Kind:    KindEvent,
			ID:      "ev-zh",
			Title:   "Weekly planning",
			At:      start,
			Where:   "calendar",
			Content: "开始：2026-12-21 16:30 PST；结束：2026-12-21 18:00 PST（America/Los_Angeles）；全天：否；地点：Room 4B\n\n https://meetings.example.com/j/123456",
		}
		wantEnd := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC) // 18:00 PST
		if got := it.EffectiveEndAt(time.UTC); !got.Equal(wantEnd) {
			t.Fatalf("EffectiveEndAt = %v, want %v", got, wantEnd)
		}
		if got := it.EffectiveURL(); got != "https://meetings.example.com/j/123456" {
			t.Fatalf("EffectiveURL = %q", got)
		}
		if got := it.EffectiveWhere(); got != "Room 4B" {
			t.Fatalf("EffectiveWhere = %q, want %q", got, "Room 4B")
		}
	})

	t.Run("english header with IANA zone and trailing punctuation on link", func(t *testing.T) {
		it := &Item{
			Kind:    KindEvent,
			ID:      "ev-en",
			Title:   "Architecture sync",
			At:      start,
			Content: "Start: 2026-12-21 16:30 PST; End: 2026-12-21 18:00 PST (America/Los_Angeles); Location: Bridge A\nJoin at https://vc.example.org/room/abc123.",
		}
		wantEnd := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
		if got := it.EffectiveEndAt(time.UTC); !got.Equal(wantEnd) {
			t.Fatalf("EffectiveEndAt = %v, want %v", got, wantEnd)
		}
		if got := it.EffectiveURL(); got != "https://vc.example.org/room/abc123" {
			t.Fatalf("EffectiveURL = %q", got)
		}
		if got := it.EffectiveWhere(); got != "Bridge A" {
			t.Fatalf("EffectiveWhere = %q, want %q", got, "Bridge A")
		}
	})

	t.Run("RFC3339 end timestamp", func(t *testing.T) {
		it := &Item{
			Kind:    KindEvent,
			ID:      "ev-rfc",
			Title:   "Design review",
			At:      start,
			Content: "End: 2026-12-21T18:00:00-08:00",
		}
		wantEnd := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
		if got := it.EffectiveEndAt(time.UTC); !got.Equal(wantEnd) {
			t.Fatalf("EffectiveEndAt = %v, want %v", got, wantEnd)
		}
	})

	t.Run("zoneless end timestamp uses store zone", func(t *testing.T) {
		it := &Item{
			Kind:    KindEvent,
			ID:      "ev-local",
			Title:   "Standup",
			At:      start,
			Content: "结束：2026-12-21 17:15",
		}
		wantEnd := time.Date(2026, 12, 21, 17, 15, 0, 0, la).UTC()
		if got := it.EffectiveEndAt(la); !got.Equal(wantEnd) {
			t.Fatalf("EffectiveEndAt = %v, want %v", got, wantEnd)
		}
	})

	t.Run("ambiguous CST infers offset from start", func(t *testing.T) {
		shanghaiStart := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC) // 09:00 +08:00
		it := &Item{
			Kind:    KindEvent,
			ID:      "ev-cst",
			Title:   "Morning check-in",
			At:      shanghaiStart,
			Content: "开始：2026-12-21 09:00 CST；结束：2026-12-21 10:30 CST",
		}
		wantEnd := time.Date(2026, 12, 21, 2, 30, 0, 0, time.UTC)
		if got := it.EffectiveEndAt(time.UTC); !got.Equal(wantEnd) {
			t.Fatalf("EffectiveEndAt = %v, want %v", got, wantEnd)
		}
	})

	t.Run("end not after start is ignored", func(t *testing.T) {
		it := &Item{
			Kind:    KindEvent,
			ID:      "ev-bad-end",
			Title:   "Broken event",
			At:      start,
			Content: "结束：2026-12-21 16:00 PST（America/Los_Angeles）",
		}
		if got := it.EffectiveEndAt(la); !got.IsZero() {
			t.Fatalf("expected zero end for reversed span, got %v", got)
		}
	})

	t.Run("unsafe URLs are rejected", func(t *testing.T) {
		cases := []struct {
			name string
			url  string
			body string
		}{
			{"javascript explicit", "javascript:alert(1)", "https://meetings.example.com/j/1"},
			{"data explicit", "data:text/html,<script>alert(1)</script>", ""},
			{"vbscript explicit", "vbscript:msgbox(1)", ""},
			{"control char explicit", "https://meetings.example.com/j/1\nfoo", ""},
			{"javascript in content", "", "Join: javascript:alert(1)"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				it := &Item{Kind: KindEvent, ID: "u", Title: "T", URL: tc.url, Content: tc.body}
				if got := it.EffectiveURL(); got != "" {
					t.Fatalf("got unsafe URL %q, want empty", got)
				}
			})
		}
	})
}

func TestEventMetadataCacheMatchesFullReadWithDerivedMeta(t *testing.T) {
	st := metaCacheTestStore(t)
	start := time.Date(2026, 12, 22, 0, 30, 0, 0, time.UTC)
	ev := &Item{
		Kind:    KindEvent,
		ID:      "ev-cache-1",
		Title:   "Project sync",
		At:      start,
		Where:   "calendar",
		Content: "开始：2026-12-21 16:30 PST；结束：2026-12-21 18:00 PST（America/Los_Angeles）；地点：Room 2\n\nhttps://meetings.example.com/j/555\n" + strings.Repeat("多字节内容", 1200),
	}
	if err := st.PutItem(ev); err != nil {
		t.Fatal(err)
	}
	list := st.Items(KindEvent)
	if len(list) != 1 {
		t.Fatalf("got %d events, want 1", len(list))
	}
	cached := list[0]
	full, ok := st.Item(KindEvent, ev.ID)
	if !ok {
		t.Fatal("full read missing")
	}
	full.Content = ""
	full.contentOmitted = true
	if !reflect.DeepEqual(cached, full) {
		t.Fatalf("cached event differs from full read:\ncached: %#v\nfull:   %#v", cached, full)
	}
	wantEnd := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	if got := cached.EffectiveEndAt(time.UTC); !got.Equal(wantEnd) {
		t.Fatalf("cached EffectiveEndAt = %v, want %v", got, wantEnd)
	}
	if got := cached.EffectiveURL(); got != "https://meetings.example.com/j/555" {
		t.Fatalf("cached EffectiveURL = %q", got)
	}
	if got := cached.EffectiveWhere(); got != "Room 2" {
		t.Fatalf("cached EffectiveWhere = %q", got)
	}
	// Verify file on disk still matches clean JSON without leaking derived fields.
	raw, err := os.ReadFile(filepath.Join(st.Dir, KindEvent, SafeID(ev.ID)+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "derived") {
		t.Fatalf("derived fields leaked into JSON: %s", raw)
	}
}
