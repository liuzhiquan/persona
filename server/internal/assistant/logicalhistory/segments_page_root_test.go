//go:build !assistant_shard || assistant_fleet

package logicalhistory

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/durablehistory"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/transcript"
)

func TestLogicalUserInputsKeepsExcerptsWithinVisibleSegments(t *testing.T) {
	s, f, d, _ := logicalPair(t, "pi")
	c := activatePair(t, d)
	f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		var p durablehistory.Params
		if err := json.Unmarshal(raw, &p); err != nil || !p.UserInputs {
			t.Fatalf("not an input index request: %s, %v", raw, err)
		}
		if p.SessionID == "target-chat" {
			if p.Before != nil {
				t.Fatalf("active source was bounded: %s", raw)
			}
			return proto.UserInputIndex{Total: 2, History: "h2", Inputs: []proto.UserInputPosition{
				{ID: "input#0", Seq: 1, Attachments: 2, Answer: "I see the files."},
				{ID: "legacy#0", Seq: 4},
			}}, nil
		}
		if p.SessionID != "side-chat" || p.Before == nil || *p.Before != 7 {
			t.Fatalf("retired source must stop at its frozen boundary: %s", raw)
		}
		items := []proto.Item{
			{ID: "input#0", Seq: 1, Role: "user", Kind: proto.KindText, Text: "First question"},
			{ID: "reply#0", Seq: 6, Role: "assistant", Kind: proto.KindText, Text: "**Visible** reply"},
			{ID: "late#0", Seq: 7, Role: "assistant", Kind: proto.KindText, Text: "Private retired reply"},
		}
		items = slices.DeleteFunc(items, func(it proto.Item) bool { return it.Seq >= *p.Before })
		inputs := transcript.UserInputPositions(items)
		return proto.UserInputIndex{Total: len(inputs), History: "h1", Inputs: inputs}, nil
	})
	raw, err := s.logicalHistory().Call(t.Context(), d, c, DeviceSessionItems, json.RawMessage(`{"user_inputs":true}`))
	if err != nil {
		t.Fatal(err)
	}
	var index proto.UserInputIndex
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatal(err)
	}
	want := []proto.UserInputPosition{
		{ID: "input#0", Seq: 1, Preview: "First question", Answer: "Visible reply"},
		{ID: "segment:two:input#0", Seq: 7, Attachments: 2, Answer: "I see the files."},
		{ID: "segment:two:legacy#0", Seq: 10},
	}
	if index.Total != len(want) || !slices.EqualFunc(index.Inputs, want, proto.UserInputPosition.Equal) || index.History != c.History {
		t.Fatalf("user input index %+v, want %+v", index, want)
	}
}

func TestLogicalHistoryFoldRangeFinishesFrozenSegmentBeforeSuccessor(t *testing.T) {
	service, fleet, store, _ := logicalPair(t, "claude")
	conversation := activatePair(t, store)
	var called []string
	fleet.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		var params durablehistory.Params
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		called = append(called, params.SessionID)
		if params.SessionID != "side-chat" {
			t.Fatalf("successor queried before frozen segment completed: %s", raw)
		}
		fromSeq, toSeq := 1, 6
		return durablehistory.Page{
			History: "h1", FromSeq: &fromSeq, ToSeq: &toSeq, More: true,
			Items: []proto.Item{{ID: "step#0", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "progress"}},
		}, nil
	})
	from, through := 2, 9
	page, err := service.logicalHistory().Page(t.Context(), store, conversation, durablehistory.Params{From: &from, Through: &through, LazyImages: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(called, []string{"side-chat"}) || len(page.Items) != 1 || page.Items[0].Seq != 2 || !page.More {
		t.Fatalf("incomplete frozen fold page = %+v, calls = %v", page, called)
	}
}
