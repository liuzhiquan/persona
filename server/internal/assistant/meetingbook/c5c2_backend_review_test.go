package meetingbook

import (
	"context"
	"errors"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type c5c2ReviewFake struct {
	C5c2Assistant
	machine, main string

	starts       []assistantwire.StartParams
	signedStarts []assistantwire.StartParams
	sentParams   []map[string]any
	sendErr      error
	userSpoke    int
}

func (f *c5c2ReviewFake) MainSession(context.Context) (string, string) { return f.machine, f.main }
func (f *c5c2ReviewFake) SameMachine(a, b string) bool                 { return a == b }

func (f *c5c2ReviewFake) Start(_ context.Context, p assistantwire.StartParams) (proto.Session, error) {
	f.starts = append(f.starts, p)
	return proto.Session{MachineID: p.MachineID, SessionID: p.NewSessionID}, nil
}

func (f *c5c2ReviewFake) StartSignedIn(_ context.Context, p assistantwire.StartParams) (proto.Session, error) {
	f.signedStarts = append(f.signedStarts, p)
	return proto.Session{MachineID: p.MachineID, SessionID: p.NewSessionID}, nil
}

func (f *c5c2ReviewFake) SendParams(_ context.Context, p assistantwire.SendParams) (map[string]any, error) {
	return p.Params, nil
}

func (f *c5c2ReviewFake) SendOnce(_ context.Context, _ string, params map[string]any) error {
	f.sentParams = append(f.sentParams, params)
	return f.sendErr
}

func (f *c5c2ReviewFake) UserSpoke(context.Context, assistantwire.SessionRef) { f.userSpoke++ }

func newC5c2ReviewBackend(t *testing.T, f *c5c2ReviewFake, deps C5c2Deps) *c5c2Backend {
	t.Helper()
	if deps.JustMeMarkE == nil {
		deps.JustMeMarkE = func(string, string) (func(), error) { return func() {}, nil }
	}
	assistant := NewC5c2Assistant(f, deps)
	return &c5c2Backend{ports: (&Ports{}).WithC5c2Assistant(assistant)}
}

func TestBoundSendsForwardImages(t *testing.T) {
	images := []proto.Image{{Mime: "image/png", Data: "image-bytes"}}
	for _, start := range []bool{true, false} {
		for _, withText := range []bool{true, false} {
			name := "send"
			if start {
				name = "start"
			}
			text := ""
			if withText {
				text = "caption"
				name += "_with_text"
			} else {
				name += "_image_only"
			}
			t.Run(name, func(t *testing.T) {
				f := &c5c2ReviewFake{machine: "m1", main: "s1"}
				backend := newC5c2ReviewBackend(t, f, C5c2Deps{})
				req := SendBoundRequest{
					DomainRef: DomainRef{RecordingID: "rec-1"}, Target: SessionRef{MachineID: "m1", SessionID: "s1"},
					Mode: BoundModeMain, ClientMessageID: "msg-1", Text: text, Images: images,
				}
				ctx := context.Background()
				if start {
					_, err := backend.StartBound(ctx, StartBoundRequest{
						DomainRef: req.DomainRef, Mode: req.Mode, ClientMessageID: req.ClientMessageID,
						Text: req.Text, Images: req.Images,
					})
					if err != nil {
						t.Fatal(err)
					}
				} else {
					out, err := backend.SendBound(ctx, req)
					if err != nil || out.State != BoundDeliverySent {
						t.Fatalf("send = %+v, %v", out, err)
					}
				}
				if len(f.sentParams) != 1 {
					t.Fatalf("send calls = %d, want 1", len(f.sentParams))
				}
				gotImages, ok := f.sentParams[0]["images"].([]proto.Image)
				if !ok || len(gotImages) != 1 || gotImages[0].Data != images[0].Data {
					t.Fatalf("images = %#v, want the original attachment", f.sentParams[0]["images"])
				}
				if gotText := f.sentParams[0]["text"]; gotText != text {
					t.Fatalf("text = %#v, want %q", gotText, text)
				}
			})
		}
	}
}

func TestStartBoundFollowupUsesSignedInProfile(t *testing.T) {
	f := &c5c2ReviewFake{machine: "m1"}
	backend := newC5c2ReviewBackend(t, f, C5c2Deps{})
	images := []proto.Image{{Mime: "image/png", Data: "followup-image"}}
	_, err := backend.StartBound(context.Background(), StartBoundRequest{
		DomainRef: DomainRef{RecordingID: "rec-1"}, Mode: BoundModeFollowup,
		Text: "follow up", Images: images, ClientMessageID: "msg-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.signedStarts) != 1 || len(f.starts) != 0 {
		t.Fatalf("signed-in starts=%d ordinary starts=%d, want 1/0", len(f.signedStarts), len(f.starts))
	}
	got := f.signedStarts[0]
	if got.Origin != c5c2OriginFollowup || got.OriginRef != "rec-1" || len(got.Images) != 1 {
		t.Fatalf("signed-in start = %+v", got)
	}
}

func TestSendBoundMainMarkFailureIsNotSent(t *testing.T) {
	f := &c5c2ReviewFake{machine: "m1", main: "s1"}
	backend := newC5c2ReviewBackend(t, f, C5c2Deps{
		JustMeMarkE: func(string, string) (func(), error) { return func() {}, errors.New("mark failed") },
	})
	out, err := backend.SendBound(context.Background(), SendBoundRequest{
		DomainRef: DomainRef{RecordingID: "rec-1"}, Target: SessionRef{MachineID: "m1", SessionID: "s1"},
		Mode: BoundModeMain, ClientMessageID: "msg-3", Text: "hello",
	})
	if err != nil || out.State != BoundDeliveryNotSent {
		t.Fatalf("result=%+v err=%v, want not_sent", out, err)
	}
	if len(f.sentParams) != 0 || f.userSpoke != 0 {
		t.Fatalf("send calls=%d userSpoke=%d, want 0/0", len(f.sentParams), f.userSpoke)
	}
}

func TestSendBoundMainUndoWhenNotDelivered(t *testing.T) {
	f := &c5c2ReviewFake{machine: "m1", main: "s1", sendErr: assistantwire.ErrNoDevice}
	undone := 0
	backend := newC5c2ReviewBackend(t, f, C5c2Deps{
		JustMeMarkE: func(string, string) (func(), error) {
			return func() { undone++ }, nil
		},
	})
	out, err := backend.SendBound(context.Background(), SendBoundRequest{
		DomainRef: DomainRef{RecordingID: "rec-1"}, Target: SessionRef{MachineID: "m1", SessionID: "s1"},
		Mode: BoundModeMain, ClientMessageID: "msg-4", Text: "hello",
	})
	if err != nil || out.State != BoundDeliveryNotSent {
		t.Fatalf("result=%+v err=%v, want not_sent", out, err)
	}
	if undone != 1 {
		t.Fatalf("undo calls=%d, want 1", undone)
	}
}

func TestSendBoundMainRollbackOnlyWhenDefinitelyNotSent(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		state  string
		undone int
	}{
		{"dropped", rpc.ErrDropped, BoundDeliveryUnknown, 0},
		{"bare closed", rpc.ErrClosed, BoundDeliveryUnknown, 0},
		{"node closed", &rpc.Error{Code: assistantwire.CodeNodeClosed}, BoundDeliveryUnknown, 0},
		{"bad request", &rpc.Error{Code: assistantwire.CodeBadRequest}, BoundDeliveryNotSent, 1},
		{"machine offline", &rpc.Error{Code: assistantwire.CodeMachineOffline}, BoundDeliveryNotSent, 1},
		{"no device", assistantwire.ErrNoDevice, BoundDeliveryNotSent, 1},
		{"not sent before close", rpc.NotSent(rpc.ErrClosed), BoundDeliveryNotSent, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &c5c2ReviewFake{machine: "m1", main: "s1", sendErr: tc.err}
			undone := 0
			backend := newC5c2ReviewBackend(t, f, C5c2Deps{
				JustMeMarkE: func(string, string) (func(), error) {
					return func() { undone++ }, nil
				},
			})
			out, err := backend.SendBound(context.Background(), SendBoundRequest{
				DomainRef: DomainRef{RecordingID: "rec-1"}, Target: SessionRef{MachineID: "m1", SessionID: "s1"},
				Mode: BoundModeMain, ClientMessageID: "msg-5", Text: "hello",
			})
			if err != nil || out.State != tc.state {
				t.Fatalf("result=%+v err=%v, want state %q", out, err, tc.state)
			}
			if undone != tc.undone {
				t.Fatalf("undo calls=%d, want %d", undone, tc.undone)
			}
		})
	}
}

func TestEnsureSourceTodoDeletedReplayKeepsClaimedID(t *testing.T) {
	const claimed = "todo_random_claimed"
	backend := newC5c2ReviewBackend(t, &c5c2ReviewFake{}, C5c2Deps{
		EnsureTodo: func(context.Context, string, string, string, string, string) (db.TodoRow, bool, bool, error) {
			return db.TodoRow{ID: claimed}, false, true, nil
		},
	})
	out, err := backend.EnsureSourceTodo(context.Background(), EnsureSourceTodoRequest{
		SourceRef: "rec-1", Revision: 1, ItemKey: "a1", Title: "Title",
	})
	if err != nil || out.State != SourceTodoDeleted || out.ID != claimed {
		t.Fatalf("result=%+v err=%v, want deleted %q", out, err, claimed)
	}
}
