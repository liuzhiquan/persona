package conversationhistory

import (
	"encoding/json"
	"testing"
	"time"
)

type heldNote struct {
	Origin string    `json:"origin"`
	DM     string    `json:"dm,omitempty"`
	At     time.Time `json:"at"`
}

// holdBook is an origin book as the assistant keeps one: notes by session id, written as noteOrigin writes them.
type holdBook struct {
	holds OriginHolds[heldNote]
	m     map[string]*heldNote
}

func newHoldBook() *holdBook { return &holdBook{m: map[string]*heldNote{}} }

// note writes n for id unless the book has the same already, as a start's note does.
func (b *holdBook) note(id string, n heldNote) {
	old := b.m[id]
	if old != nil && old.Origin == n.Origin && old.DM == n.DM {
		return
	}
	n.At = time.Now().UTC()
	b.m[id] = &n
	b.holds.Noted(id, old == nil, n)
}

// start is one start of id up to its request: held and noted.
func (b *holdBook) start(id string) {
	b.holds.Begin(id)
	b.note(id, heldNote{Origin: "spawned", DM: "visit-1"})
}

func (b *holdBook) end(t *testing.T, id string, wantGone bool) {
	t.Helper()
	gone := b.holds.End(b.m, id, true)
	if _, has := b.m[id]; gone != wantGone || has == wantGone {
		t.Fatalf("End(%s) = %v with the note in the book: %v; want gone %v", id, gone, has, wantGone)
	}
}

func TestOriginHoldTakesBackTheNoteOfAStartNeverSent(t *testing.T) {
	for name, answer := range map[string]func(*holdBook){
		"failed before asking":      func(*holdBook) {},
		"answered as never written": func(b *holdBook) { b.holds.Answered("s1", true) },
	} {
		t.Run(name, func(t *testing.T) {
			b := newHoldBook()
			for range 3 { // a retry starts from an empty place again: nothing piles up
				b.start("s1")
				answer(b)
				b.end(t, "s1", true)
			}
			if len(b.m) != 0 || len(b.holds.held) != 0 {
				t.Fatalf("left behind: %d notes, %d holds", len(b.m), len(b.holds.held))
			}
		})
	}
}

func TestOriginHoldKeepsTheNoteOfAStartThatMayRun(t *testing.T) {
	for name, answer := range map[string]func(*holdBook){
		"answered or lost": func(b *holdBook) { b.holds.Answered("s1", false) },
		"noted again once answered": func(b *holdBook) {
			b.holds.Answered("s1", false)
			b.note("s1", heldNote{Origin: "spawned", DM: "visit-1"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newHoldBook()
			b.start("s1")
			answer(b)
			b.end(t, "s1", false)
			if b.m["s1"].DM != "visit-1" || len(b.holds.held) != 0 {
				t.Fatalf("note %+v, %d holds", b.m["s1"], len(b.holds.held))
			}
		})
	}
}

func TestOriginHoldKeepsWhatItDidNotWrite(t *testing.T) {
	t.Run("noted before the start", func(t *testing.T) {
		b := newHoldBook()
		b.note("s1", heldNote{Origin: "spawned", DM: "visit-1"})
		before := b.m["s1"]
		b.start("s1") // the same note: nothing is written
		b.end(t, "s1", false)
		if b.m["s1"] != before {
			t.Fatal("the earlier note was replaced")
		}
	})
	t.Run("another origin replaced by the start", func(t *testing.T) {
		b := newHoldBook()
		b.note("s1", heldNote{Origin: "user"})
		b.start("s1")
		b.end(t, "s1", false)
	})
	t.Run("written again under the hold", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		b.note("s1", heldNote{Origin: "task", DM: "visit-1"})
		b.end(t, "s1", false)
	})
	t.Run("replaced without a note", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		b.m["s1"] = &heldNote{Origin: "user", At: b.m["s1"].At}
		b.end(t, "s1", false)
	})
	t.Run("dropped meanwhile", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		delete(b.m, "s1")
		if b.holds.End(b.m, "s1", true) {
			t.Fatal("End reported a note gone that was not there")
		}
	})
	t.Run("the book cannot be read", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		if b.holds.End(b.m, "s1", false) || b.m["s1"] == nil {
			t.Fatal("the note went while the book could not be read")
		}
	})
	t.Run("not held", func(t *testing.T) {
		b := newHoldBook()
		b.note("s1", heldNote{Origin: "spawned", DM: "visit-1"})
		b.holds.Answered("s1", true)
		if b.holds.End(b.m, "s1", true) || b.m["s1"] == nil {
			t.Fatal("an End without a Begin took a note")
		}
		b.holds.Begin("")
		if len(b.holds.held) != 0 {
			t.Fatal("no id was held")
		}
	})
}

// Two starts of one id (a retry racing the first try): the note goes only when the last one ends, and only if none of
// them may have reached its computer, in whatever order they end.
func TestOriginHoldSharedByStartsOfOneID(t *testing.T) {
	t.Run("one refused while the other is asked", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		b.start("s1")
		b.holds.Answered("s1", true)
		b.end(t, "s1", false) // the other still holds it
		b.holds.Answered("s1", false)
		b.end(t, "s1", false)
	})
	t.Run("the first answers, then the second is refused", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		b.start("s1")
		b.holds.Answered("s1", false)
		b.end(t, "s1", false)
		b.end(t, "s1", false) // failed before asking: the first one's conversation may run
	})
	t.Run("both refused", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		b.start("s1")
		b.end(t, "s1", false)
		b.holds.Answered("s1", true)
		b.end(t, "s1", true)
	})
	t.Run("another id is left alone", func(t *testing.T) {
		b := newHoldBook()
		b.start("s1")
		b.start("s2")
		b.holds.Answered("s2", false)
		b.end(t, "s1", true)
		b.end(t, "s2", false)
	})
}

// The book is read again from its store after a failed save: the note read back is the one the hold wrote.
func TestOriginHoldKnowsItsNoteReadBack(t *testing.T) {
	b := newHoldBook()
	b.start("s1")
	raw, err := json.Marshal(b.m)
	if err != nil {
		t.Fatal(err)
	}
	b.m = nil
	if err := json.Unmarshal(raw, &b.m); err != nil {
		t.Fatal(err)
	}
	b.end(t, "s1", true)
}
