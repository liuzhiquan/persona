package meetingbook

import (
	"context"
	"testing"
)

type uploadSpaceFake struct {
	space map[string]bool
}

func (f *uploadSpaceFake) InSpaceRecording(_ context.Context, id string) bool { return f.space[id] }

func TestClassifyRecordingUploadOwnershipAndLegacyFields(t *testing.T) {
	p := (&Ports{}).WithC5c2Assistant(&uploadSpaceFake{space: map[string]bool{"existing-track": true}})
	cases := []struct {
		name string
		id   string
		body string
		want bool // true = legacy writer
	}{
		{"existing track wins without space", "existing-track", `{"revision":3}`, true},
		{"new space upload", "new-id", `{"space":"work","revision":1}`, true},
		{"empty space stays candidate", "new-id", `{"space":"","revision":1}`, false},
		{"null space stays candidate", "new-id", `{"space":null,"revision":1}`, false},
		{"attending session stays legacy", "new-id", `{"attending_session":{"machine_id":"m","session_id":"s"}}`, true},
		{"malformed attending shape stays legacy", "new-id", `{"attending_session":42}`, true},
		{"explicit private false stays legacy", "new-id", `{"private":false}`, true},
		{"private null stays candidate", "new-id", `{"private":null}`, false},
		{"ordinary KB upload", "new-id", `{"revision":2,"kind":"meeting"}`, false},
		{"malformed JSON legacy order", "new-id", `{`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.ClassifyUpload(context.Background(), tc.id, []byte(tc.body)); got != tc.want {
				t.Fatalf("legacy = %v, want %v", got, tc.want)
			}
		})
	}

	withoutAuthority := &Ports{}
	if !withoutAuthority.ClassifyUpload(context.Background(), "new-id", []byte(`{}`)) {
		t.Fatal("missing space authority must fail closed to the legacy writer")
	}
}
