package usagemeter

import "testing"

func TestCodexRolloutID(t *testing.T) {
	const id = "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/h/.codex/sessions/2026/01/02/rollout-2026-01-02T03-04-05-" + id + ".jsonl", id},
		{"/h/.codex/archived_sessions/rollout-time-" + id + "_11111111-2222-3333-4444-555555555555.jsonl", id},
		{"/h/rollout-" + id + ".jsonl.zst", id},
		{`C:\Users\u\.codex\rollout-` + id + `.jsonl`, id},
		{"/h/rollout-" + id + "g.jsonl", ""},
		{"/h/rollout-plain.jsonl", ""},
	} {
		if got := CodexRolloutID(tc.path); got != tc.want {
			t.Errorf("CodexRolloutID(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestIsCodexUUID(t *testing.T) {
	for _, id := range []string{
		"0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
		"0199A1B2-C3D4-7E5F-8A9B-0C1D2E3F4A5B",
	} {
		if !IsCodexUUID(id) {
			t.Errorf("IsCodexUUID(%q) = false, want true", id)
		}
	}
	for _, id := range []string{
		"0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5",
		"0199a1b2_c3d4-7e5f-8a9b-0c1d2e3f4a5b",
		"0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5g",
		"",
	} {
		if IsCodexUUID(id) {
			t.Errorf("IsCodexUUID(%q) = true, want false", id)
		}
	}
}
