package kb

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

//persona:layer testkit

func TestProjectAppendWithCreateFalse(t *testing.T) {
	for _, op := range []string{"", "append-1"} {
		e := testEngine(t, nil)
		u := UserUpdate{Create: new(false), OpID: op, Update: Update{Log: "progress"}}
		if _, err := e.ApplyUser(KindProject, "missing", u); !errors.Is(err, ErrNotFound) {
			t.Fatalf("op %q: unknown project returned %v", op, err)
		}
		if _, ok := e.Store.Project("missing"); ok {
			t.Fatal("created unknown project")
		}
		id, err := e.ApplyUser(KindProject, "known", UserUpdate{Update: Update{Name: "known"}})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := e.ApplyUser(KindProject, id, u); err != nil || got != id {
			t.Fatalf("op %q: append %q: %v", op, got, err)
		}
		if op != "" {
			if _, err := e.ApplyUser(KindProject, id, u); err != nil {
				t.Fatal(err)
			}
		}
		if lines := e.Store.Log(id, 10); len(lines) != 1 {
			t.Fatalf("op %q: expected one timeline entry, got %d", op, len(lines))
		}
	}
}

func TestProjectAppendReplaysAfterMerge(t *testing.T) {
	e := testEngine(t, nil)
	for _, id := range []string{"keep", "drop"} {
		if err := e.Store.PutProject(&Project{Slug: id, Name: id, Kind: "short", Status: "active"}); err != nil {
			t.Fatal(err)
		}
	}
	u := UserUpdate{OpID: "once", Create: new(false), Update: Update{Log: "scheduled result"}}
	if _, err := e.ApplyUser(KindProject, "drop", u); err != nil {
		t.Fatal(err)
	}
	if err := e.MergeProjects("keep", "drop", "test merge"); err != nil {
		t.Fatal(err)
	}
	if id, err := e.ApplyUser(KindProject, "drop", u); err != nil || id != "drop" {
		t.Fatalf("completed replay: %q, %v", id, err)
	}
	// A crash can leave the log on disk before the receipt is complete.
	// The saved target must still win over a fresh lookup of the merged ID.
	path := e.Store.replayPath(u.OpID)
	var receipt opReplayEntry
	if found, err := readRegularJSONStrict(path, &receipt); !found || err != nil {
		t.Fatalf("read receipt: %v, %v", found, err)
	}
	receipt.Completed, receipt.Result = false, ""
	if err := saveOpReplay(path, receipt); err != nil {
		t.Fatal(err)
	}
	if id, err := e.ApplyUser(KindProject, "drop", u); err != nil || id != "drop" {
		t.Fatalf("pending replay: %q, %v", id, err)
	}
	changed := u
	changed.Log = "different"
	if _, err := e.ApplyUser(KindProject, "drop", changed); !errors.Is(err, ErrReplayPayloadConflict) {
		t.Fatalf("payload conflict: %v", err)
	}
	changed.OpID = "new"
	if _, err := e.ApplyUser(KindProject, "drop", changed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("new operation on a merged project: %v", err)
	}
	if got := strings.Count(strings.Join(e.Store.Log("keep", 20), "\n"), u.Log); got != 1 {
		t.Fatalf("merged timeline has %d copies", got)
	}
}

func TestProjectAppendReservedBeforeMerge(t *testing.T) {
	t.Run("existing project only", func(t *testing.T) { testReservedAppend(t, new(false), false, false) })
	t.Run("implicit existing target", func(t *testing.T) { testReservedAppend(t, nil, false, false) })
	t.Run("contradictory binding", func(t *testing.T) { testReservedAppend(t, new(false), true, false) })
	t.Run("line written before metadata", func(t *testing.T) { testReservedAppend(t, new(false), false, true) })
}

func testReservedAppend(t *testing.T, create *bool, corrupt, written bool) {
	e := testEngine(t, nil)
	for _, slug := range []string{"source", "middle", "target"} {
		if err := e.Store.PutProject(&Project{Slug: slug, Name: slug, Kind: "short", Status: "active"}); err != nil {
			t.Fatal(err)
		}
	}
	u := UserUpdate{OpID: "interrupted", Create: create, LockLists: new(false), Update: Update{Log: "routine finished", Source: "fixture"}}
	if written {
		u.SensitiveCategories = []string{"finance"}
	}
	sum, err := replayPayload(KindProject, "source", u)
	if err != nil {
		t.Fatal(err)
	}
	target, err := e.bindReplayProject("source", u)
	if err != nil {
		t.Fatal(err)
	}
	path := e.Store.replayPath(u.OpID)
	if corrupt {
		target.MustExist = false
	}
	receipt := opReplayEntry{Version: opReplayVersion, Payload: sum, ProjectTarget: target}
	if err := e.Store.saveInitialReplay(path, KindProject, "source", "", &receipt); err != nil {
		t.Fatal(err)
	}
	if written {
		if err := e.Store.appendProjectLog("source", time.Now(), u.Source, u.Log, u.OpID); err != nil {
			t.Fatal(err)
		}
	}
	// The process exits before the metadata write. Both merges precede recovery.
	for _, pair := range [][2]string{{"middle", "source"}, {"target", "middle"}} {
		if err := e.MergeProjects(pair[0], pair[1], "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	if written {
		if _, err := e.ApplyUser(KindProject, "target", UserUpdate{SensitiveCategories: []string{"health"}}); err != nil {
			t.Fatal(err)
		}
	}
	reopenReplayStore(t, e)
	if corrupt {
		if _, err := e.ApplyUser(KindProject, "source", u); !errors.Is(err, ErrReplayCorruptReceipt) {
			t.Fatalf("contradictory binding: %v", err)
		}
		if strings.Contains(strings.Join(e.Store.Log("target", 20), "\n"), u.Log) {
			t.Fatal("an invalid receipt wrote to the surviving project")
		}
		return
	}
	for range 2 {
		if id, err := e.ApplyUser(KindProject, "source", u); err != nil || id != "source" {
			t.Fatalf("replay %q: %v", id, err)
		}
	}
	if got := strings.Count(strings.Join(e.Store.Log("target", 20), "\n"), u.Log); got != 1 {
		t.Fatalf("merged timeline has %d copies", got)
	}
	if written {
		for _, slug := range []string{"source", "middle", "target"} {
			if p, ok := e.Store.Project(slug); !ok || !slices.Contains(p.SensitiveCategories, "finance") {
				t.Errorf("%s has an unmarked log copy", slug)
			}
		}
	}
	// Lose the final receipt, then undo both merges before retry.
	var saved opReplayEntry
	if ok, err := readRegularJSONStrict(path, &saved); err != nil || !ok {
		t.Fatalf("read append receipt: %v", err)
	}
	if written && (saved.ProjectTarget == nil || saved.ProjectTarget.AppendSlug != "") {
		t.Fatal("moved a reservation away from its existing log line")
	}
	saved.Completed, saved.Result = false, ""
	if err := saveOpReplay(path, saved); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"middle", "source"} {
		if _, err := e.Unmerge(slug); err != nil {
			t.Fatal(err)
		}
	}
	reopenReplayStore(t, e)
	if id, err := e.ApplyUser(KindProject, "source", u); err != nil || id != "source" {
		t.Fatalf("replay after unmerge %q: %v", id, err)
	}
	counts := map[string]int{"source": 0, "middle": 0, "target": 1}
	if written {
		counts["source"], counts["target"] = 1, 0
	}
	for slug, want := range counts {
		if got := strings.Count(strings.Join(e.Store.Log(slug, 20), "\n"), u.Log); got != want {
			t.Errorf("%s got %d appends, want %d", slug, got, want)
		}
		if written {
			if p, ok := e.Store.Project(slug); !ok || !slices.Contains(p.SensitiveCategories, "finance") {
				t.Errorf("%s lost its sensitivity after a split", slug)
			} else if slug == "target" && !slices.Contains(p.SensitiveCategories, "health") {
				t.Error("dropped original category")
			}
		}
	}
}

func TestProjectAppendReservesDestinationBeforeWriting(t *testing.T) {
	e := testEngine(t, nil)
	for _, id := range []string{"source", "target", "later"} {
		if err := e.Store.PutProject(&Project{Slug: id, Name: id, Status: "active"}); err != nil {
			t.Fatal(err)
		}
	}
	u := UserUpdate{OpID: "retry", Create: new(false), Update: Update{Log: "progress"}}
	sum, err := replayPayload(KindProject, "source", u)
	if err != nil {
		t.Fatal(err)
	}
	path := e.Store.replayPath(u.OpID)
	r := opReplayEntry{Version: opReplayVersion, Payload: sum, ProjectTarget: &replayProjectTarget{Slug: "source", MustExist: true}}
	if err := saveOpReplay(path, r); err != nil {
		t.Fatal(err)
	}
	if err := e.MergeProjects("target", "source", "fixture"); err != nil {
		t.Fatal(err)
	}
	// A failed read must leave the reservation at the original project.
	original := e.Store.path(KindProject, "source", "log.md")
	if err := os.Mkdir(original, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyUser(KindProject, "source", u); !isReplayIOError(err) {
		t.Fatalf("expected read failure, got %v", err)
	}
	var unchanged opReplayEntry
	if ok, err := readRegularJSONStrict(path, &unchanged); err != nil || !ok || unchanged.Completed ||
		unchanged.ProjectTarget == nil || unchanged.ProjectTarget.AppendSlug != "" {
		t.Fatalf("reservation moved after a read error: %+v, %v", unchanged, err)
	}
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	// Force the append itself to fail. The on-disk reservation must already
	// name the destination and must survive another change to the chain.
	blocked := e.Store.path(KindProject, "target", "log.md")
	if err := os.Rename(blocked, blocked+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyUser(KindProject, "source", u); !isReplayIOError(err) {
		t.Fatalf("expected append failure, got %v", err)
	}
	var saved opReplayEntry
	if ok, err := readRegularJSONStrict(path, &saved); err != nil || !ok || saved.Completed || saved.Version != 4 ||
		saved.ProjectTarget == nil || saved.ProjectTarget.Slug != "source" || saved.ProjectTarget.AppendSlug != "target" {
		t.Fatalf("missing pending reservation: %+v, %v", saved, err)
	}
	// An earlier build could leave a v3 reservation with the same route.
	// Even a failed retry must put it beyond the reach of older readers.
	saved.Version = 3
	if err := saveOpReplay(path, saved); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyUser(KindProject, "source", u); !isReplayIOError(err) {
		t.Fatalf("expected retry failure, got %v", err)
	}
	var upgraded opReplayEntry
	if ok, err := readRegularJSONStrict(path, &upgraded); err != nil || !ok || upgraded.Version != 4 || upgraded.Completed ||
		upgraded.ProjectTarget == nil || upgraded.ProjectTarget.AppendSlug != "target" {
		t.Fatalf("unprotected redirect: %+v, %v", upgraded, err)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(blocked+".saved", blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Unmerge("source"); err != nil {
		t.Fatal(err)
	}
	if err := e.MergeProjects("later", "target", "fixture"); err != nil {
		t.Fatal(err)
	}
	reopenReplayStore(t, e)
	if id, err := e.ApplyUser(KindProject, "source", u); err != nil || id != "source" {
		t.Fatalf("replay %q: %v", id, err)
	}
	var completed opReplayEntry
	if ok, err := readRegularJSONStrict(path, &completed); err != nil || !ok || !completed.Completed ||
		completed.Version != 3 || completed.Result != "source" {
		t.Fatalf("completed result incompatible with prior readers: %+v, %v", completed, err)
	}
	for slug, want := range map[string]int{"source": 0, "target": 0, "later": 1} {
		if got := strings.Count(strings.Join(e.Store.Log(slug, 20), "\n"), u.Log); got != want {
			t.Errorf("%s got %d appends, want %d", slug, got, want)
		}
	}
}

func TestPendingRedirectRequiresDestination(t *testing.T) {
	e := testEngine(t, nil)
	u := UserUpdate{OpID: "incomplete", Create: new(false), Update: Update{Log: "note"}}
	sum, err := replayPayload(KindProject, "source", u)
	if err != nil {
		t.Fatal(err)
	}
	path := e.Store.replayPath(u.OpID)
	for _, target := range []*replayProjectTarget{nil, {Slug: "source", MustExist: true}} {
		if err := saveOpReplay(path, opReplayEntry{Version: 4, Payload: sum, ProjectTarget: target}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.ApplyUser(KindProject, "source", u); !errors.Is(err, ErrReplayCorruptReceipt) {
			t.Fatalf("missing destination: %v", err)
		}
	}
}

func TestPendingProjectAppendScope(t *testing.T) {
	u := UserUpdate{OpID: "receipt", Create: new(false), Update: Update{Log: "note"}}
	r := opReplayEntry{ProjectTarget: &replayProjectTarget{Slug: "source", MustExist: true, AppendSlug: "../outside"}}
	if r.hasReplayBindings(KindProject, u) {
		t.Fatal("unsafe append destination")
	}
	r.ProjectTarget.AppendSlug = "target"
	if r.hasReplayBindings(KindChat, u) {
		t.Fatal("unexpected append destination on a chat")
	}
	for _, change := range []func(*UserUpdate){
		func(u *UserUpdate) { u.Create = new(true) },
		func(u *UserUpdate) { u.Goal = "new goal" },
		func(u *UserUpdate) { u.Tags = []string{} },
		func(u *UserUpdate) { u.Chats = []string{"chat"} },
		func(u *UserUpdate) { u.Parent = new("parent") },
	} {
		mixed := u
		change(&mixed)
		if mixed.projectLogOnly() || r.hasReplayBindings(KindProject, mixed) {
			t.Fatalf("mixed update accepted: %+v", mixed)
		}
	}
	e := testEngine(t, nil)
	for _, next := range []string{"", "missing", "../outside", "source"} {
		if err := e.Store.PutProject(&Project{Slug: "source", Name: "old", Status: "merged", MergedInto: next}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Store.replayMergeChain(&replayProjectTarget{Slug: "source", MustExist: true}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unsafe link %q: %v", next, err)
		}
	}
}
