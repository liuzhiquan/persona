package contextbudget_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/logicalhistory/contextbudget"
	"github.com/nwverse/persona/server/internal/assistant/memrecall"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/prompts"
)

// nodeWaits is how long a computer waits for assistant.context (internal/node assistant_context.go).
const nodeWaits = 8 * time.Second

func request(session string) json.RawMessage {
	return json.RawMessage(`{"session_id":"` + session + `","prepare_recovery":true}`)
}

func snapshotAt(now time.Time, section string) string {
	return prompts.RenderSnapshotDirect(prompts.Snapshot{Now: now, Zone: now.Location().String()}, "English") + "\n" + section
}

// ready answers with a full context at once.
func ready(section string) contextbudget.ReadFunc {
	return func(ctx context.Context) (any, bool, error) {
		contextbudget.Authorized(ctx)
		instructions := "keep the decisions"
		return assistantwire.ContextResult{Text: snapshotAt(time.Now().UTC(), section), Revision: 7, Recovery: "recovered", RecoveryID: "r1",
			CompactInstructions: &instructions, Receipts: []assistantwire.ViewErrorReceipt{{ItemID: "i"}}}, true, nil
	}
}

// stuck answers only once release is closed, whatever its context says: a wait on a lock.
func stuck(release <-chan struct{}, then contextbudget.ReadFunc) contextbudget.ReadFunc {
	return func(ctx context.Context) (any, bool, error) {
		contextbudget.Authorized(ctx)
		<-release
		return then(ctx)
	}
}

func ask(t *testing.T, b *contextbudget.Book, machine, session string, read contextbudget.ReadFunc) (assistantwire.ContextResult, time.Duration) {
	t.Helper()
	start := time.Now()
	out, handled, err := b.Answer(t.Context(), machine, request(session), t.Logf, read)
	res, ok := out.(assistantwire.ContextResult)
	if !handled || err != nil || !ok {
		t.Fatalf("answer = %T, %v, %v", out, handled, err)
	}
	return res, time.Since(start)
}

// A read stuck on a lock costs a message its budget once. The conversation's last context stands in with its time
// brought up to now, the messages after it do not wait at all, and the read that was stuck is there for the next one.
func TestStuckReadGoesWithTheLastContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b contextbudget.Book
		if res, took := ask(t, &b, "mac", "s1", ready("- Tasks: first")); took != 0 || res.Revision != 7 || res.Recovery == "" {
			t.Fatalf("a ready context was held or changed: %s, %+v", took, res)
		}
		<-time.After(2 * time.Minute)
		release := make(chan struct{})
		defer func() { synctest.Wait() }()
		for i, most := range []time.Duration{nodeWaits / 3, 0, 0} {
			res, took := ask(t, &b, "mac", "s1", stuck(release, ready("- Tasks: second")))
			if took > most {
				t.Fatalf("message %d waited %s, want at most %s", i, took, most)
			}
			if want := snapshotAt(time.Now().UTC(), "- Tasks: first"); res.Text != want {
				t.Fatalf("message %d went with\n%s\nwant\n%s", i, res.Text, want)
			}
			if res.Revision != 0 || res.Recovery != "" || res.RecoveryID != "" || res.Receipts != nil || res.CompactInstructions != nil {
				t.Fatalf("a stand-in claims to be a new read: %+v", res)
			}
		}
		close(release)
		synctest.Wait()
		again := make(chan struct{})
		defer close(again)
		if res, _ := ask(t, &b, "mac", "s1", stuck(again, ready(""))); !strings.Contains(res.Text, "- Tasks: second") {
			t.Fatalf("the late read was thrown away:\n%s", res.Text)
		}
	})
}

// Nothing stands in across computers or conversations, before the caller is authorized, after a refusal, or once old:
// the message then goes without context, still well inside the computer's own wait.
func TestStandInNeedsTheSameAuthorizedCaller(t *testing.T) {
	seen := func(t *testing.T, b *contextbudget.Book) { ask(t, b, "mac", "s1", ready("- Tasks: private")) }
	for name, tc := range map[string]struct {
		machine, session string
		before           func(*testing.T, *contextbudget.Book)
		unchecked        bool
	}{
		"another computer":     {machine: "linux", session: "s1", before: seen},
		"another conversation": {machine: "mac", session: "s2", before: seen},
		"first message":        {machine: "mac", session: "s1", before: func(*testing.T, *contextbudget.Book) {}},
		"not authorized yet":   {machine: "mac", session: "s1", before: seen, unchecked: true},
		"refused since": {machine: "mac", session: "s1", before: func(t *testing.T, b *contextbudget.Book) {
			seen(t, b)
			refused := errors.New("retired")
			if _, _, err := b.Answer(t.Context(), "mac", request("s1"), t.Logf, func(context.Context) (any, bool, error) { return nil, true, refused }); !errors.Is(err, refused) {
				t.Fatalf("refusal = %v", err)
			}
		}},
		"a guest since": {machine: "mac", session: "s1", before: func(t *testing.T, b *contextbudget.Book) {
			seen(t, b)
			if _, _, err := b.Answer(t.Context(), "mac", request("s1"), t.Logf, func(context.Context) (any, bool, error) { return map[string]any{}, true, nil }); err != nil {
				t.Fatal(err)
			}
		}},
		"old": {machine: "mac", session: "s1", before: func(t *testing.T, b *contextbudget.Book) { seen(t, b); <-time.After(6 * time.Minute) }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var b contextbudget.Book
				tc.before(t, &b)
				release := make(chan struct{})
				read := stuck(release, ready(""))
				if tc.unchecked {
					read = func(ctx context.Context) (any, bool, error) { <-release; return ready("")(ctx) }
				}
				res, took := ask(t, &b, tc.machine, tc.session, read)
				if res.Text != "" || took > nodeWaits/2 {
					t.Fatalf("after %s: %q, want no context within %s", took, res.Text, nodeWaits/2)
				}
				if tc.machine != "mac" || tc.session != "s1" { // and the one stuck here holds no other conversation up
					if res, took := ask(t, &b, "mac", "s1", ready("- Tasks: private")); took != 0 || res.Text == "" {
						t.Fatalf("another conversation waited %s", took)
					}
				}
				close(release)
				synctest.Wait()
			})
		})
	}
}

// The read's own context ends too, so what does look at it (a wait for a database connection) lets go.
func TestLateReadIsCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b contextbudget.Book
		start := time.Now()
		var ended time.Duration
		ask(t, &b, "mac", "s1", func(ctx context.Context) (any, bool, error) {
			<-ctx.Done()
			ended = time.Since(start)
			return nil, true, ctx.Err()
		})
		<-time.After(time.Minute)
		synctest.Wait()
		if ended == 0 || ended > 15*time.Second {
			t.Fatalf("the late read ended after %s", ended)
		}
	})
}

// An ack and a compaction hook's recovery are not a message's context: they run on the caller's own deadline.
func TestAckAndRecoveryPassThrough(t *testing.T) {
	var b contextbudget.Book
	for _, params := range []string{`{"session_id":"s1","ack":[{"item_id":"i"}]}`, `{"session_id":"s1","recovery_only":true,"recovery_id":"r"}`, `not json`} {
		ctx, cancel := context.WithCancel(t.Context())
		_, _, err := b.Answer(ctx, "mac", json.RawMessage(params), t.Logf, func(got context.Context) (any, bool, error) {
			cancel()
			return nil, true, got.Err()
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s ran on another context: %v", params, err)
		}
	}
}

func TestPanicIsTheRequestsError(t *testing.T) {
	var b contextbudget.Book
	_, handled, err := b.Answer(t.Context(), "mac", request("s1"), t.Logf, func(context.Context) (any, bool, error) { panic("synthetic") })
	if !handled || err == nil || !strings.Contains(err.Error(), "synthetic") {
		t.Fatalf("panic = %v, %v", handled, err)
	}
}

// What a late read put together never reached the model, so the turn's own recall must not leave it out, whether the
// turn was begun before the message left or after.
func TestLateReadDeliversNothingToRecall(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprint(before), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var b contextbudget.Book
				release := make(chan struct{})
				var last *memrecall.TurnDedup
				sent := memrecall.NewTurnDedup()
				begin := func(ctx context.Context) {
					contextbudget.BeginTurn(ctx, sent, func(d *memrecall.TurnDedup) { last = d })
				}
				ask(t, &b, "mac", "s1", func(ctx context.Context) (any, bool, error) {
					if before {
						begin(ctx)
					}
					<-release
					if !before {
						begin(ctx)
					}
					return ready("")(ctx)
				})
				close(release)
				synctest.Wait()
				if last != nil {
					t.Fatal("recall was told an undelivered context was delivered")
				}
				ask(t, &b, "mac", "s1", func(ctx context.Context) (any, bool, error) { begin(ctx); return ready("")(ctx) })
				if last != sent {
					t.Fatal("recall was not told what a delivered context carries")
				}
			})
		})
	}
}

// Every template's time line is brought up to now; a new form of it must be added to the package's pattern.
func TestStandInTimeInEveryTemplate(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	for name, render := range map[string]func(time.Time) string{
		"snapshot": func(now time.Time) string {
			return prompts.RenderSnapshot(prompts.Snapshot{Now: now, Zone: zone.String()})
		},
		"direct en": func(now time.Time) string { return directIn(now, "English") },
		"direct ja": func(now time.Time) string { return directIn(now, "日本語") },
		"direct zh": func(now time.Time) string { return directIn(now, "简体中文") },
		"space en":  func(now time.Time) string { return spaceIn(now, "English") },
		"space ja":  func(now time.Time) string { return spaceIn(now, "日本語") },
		"space zh":  func(now time.Time) string { return spaceIn(now, "简体中文") },
		"no time":   func(time.Time) string { return "- Task: example" },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var b contextbudget.Book
				ask(t, &b, "mac", "s1", func(ctx context.Context) (any, bool, error) {
					return assistantwire.ContextResult{Text: render(time.Now().In(zone))}, true, nil
				})
				<-time.After(4 * time.Minute)
				release := make(chan struct{})
				res, _ := ask(t, &b, "mac", "s1", stuck(release, ready("")))
				if want := render(time.Now().In(zone)); res.Text != want {
					t.Errorf("stand-in\n%s\nwant\n%s", res.Text, want)
				}
				close(release)
				synctest.Wait()
			})
		})
	}
}

func directIn(now time.Time, language string) string {
	return prompts.RenderSnapshotDirect(prompts.Snapshot{Now: now, Zone: now.Location().String()}, language)
}

func spaceIn(now time.Time, language string) string {
	return prompts.RenderSpaceContext(prompts.SpaceContext{Now: now, Zone: now.Location().String(), Title: "Example", Language: language})
}
