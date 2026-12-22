package extterminal_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/extterminal"
)

func frames(seqs ...int) []extterminal.Frame {
	var out []extterminal.Frame
	for i, s := range seqs {
		out = append(out, extterminal.Frame{Seq: s, Full: i == 0})
	}
	return out
}

func TestTerminalReplay(t *testing.T) {
	cached := frames(4, 5, 6, 7)
	seqs := func(fs []extterminal.Frame) []int {
		var out []int
		for _, f := range fs {
			out = append(out, f.Seq)
		}
		return out
	}
	for _, tc := range []struct {
		epoch string
		after int
		want  []int
	}{
		{"e1", 5, []int{6, 7}},       // continues after its last frame
		{"e1", 7, nil},               // has everything
		{"e1", 2, []int{4, 5, 6, 7}}, // fell behind the kept frames: from the whole one
		{"e0", 6, []int{4, 5, 6, 7}}, // another stream
		{"", 0, []int{4, 5, 6, 7}},   // first subscribe
	} {
		if got := seqs(extterminal.ReplayFrames("e1", tc.epoch, tc.after, cached)); !slices.Equal(got, tc.want) {
			t.Errorf("replay(%q, %d) = %v, want %v", tc.epoch, tc.after, got, tc.want)
		}
	}
	if extterminal.ReplayFrames("", "", 0, nil) != nil {
		t.Error("an empty relay replays nothing")
	}
}

// TestTerminalPushEncodesAsItsMap: the typed frame push is byte for byte what the map[string]any it replaced was, so
// the apps read the same JSON.
func TestTerminalPushEncodesAsItsMap(t *testing.T) {
	for _, f := range []extterminal.Frame{
		{Seq: 7, Full: true, Cols: 120, Rows: 40, Data: "eA=="},
		{Seq: 0, Full: false, Data: "a <b> & \"c\"\n\u2028 中文 ↓ \x1b[0m"},
		{},
	} {
		for _, ids := range [][3]string{{"m1", "s1", "e1"}, {"<m>", "s&1", "\u2029"}, {}} {
			got, err := json.Marshal(extterminal.FrameMessage(ids[0], ids[1], ids[2], f))
			if err != nil {
				t.Fatal(err)
			}
			want, err := json.Marshal(map[string]any{"type": "terminal", "machine_id": ids[0], "session_id": ids[1], "epoch": ids[2],
				"seq": f.Seq, "full": f.Full, "cols": f.Cols, "rows": f.Rows, "data": f.Data})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("\n got  %s\n want %s", got, want)
			}
		}
	}
}
