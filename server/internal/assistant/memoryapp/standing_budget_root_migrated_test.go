package memoryapp_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistant/memoryapp"
	"github.com/nwverse/persona/server/internal/assistant/sceneuse"
	"github.com/nwverse/persona/server/internal/proto"
)

// The standing extension budget is whole-entry and byte-bounded; moved from the assistant root's assembly tests
// (#34788). The root keeps the conversation/source adapters and their integration coverage.

func migratedBudgetEntries(prefix string, n, size int) []proto.AssistantEntry {
	var out []proto.AssistantEntry
	for i := range n {
		out = append(out, proto.AssistantEntry{ID: proto.AssistantEntryID(prefix + strconv.Itoa(i)), Text: "qa alpha beta " + strings.Repeat("q", size-len("qa alpha beta "))})
	}
	return out
}

func migratedBudgetIDs(prefix string, from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, prefix+strconv.Itoa(i))
	}
	return out
}

func migratedKnownGeneral(proto.AssistantEntry) sceneuse.InfoUse {
	return sceneuse.InfoUse{Known: true}
}

func migratedStandingSelection(entries []proto.AssistantEntry, budget int) []proto.AssistantEntry {
	f := memoryapp.NewAssembly(memoryapp.Scene{}, memoryapp.RoleStanding, "").
		WithSource("", true, nil, false).
		WithBudget(budget, false)
	rule := func(info sceneuse.InfoUse, scene sceneuse.Scene) sceneuse.UsageRule {
		return sceneuse.BaseUsage(info, scene, nil)
	}
	selected, _ := memoryapp.SelectEntries(entries, f, migratedKnownGeneral, rule)
	return selected
}

// Every legacy choice respects the fixed ceiling.
func TestMemoryExtensionStandingChoiceAssembles(t *testing.T) {
	const prefix = memoryapp.ExtensionEntryIDPrefix + "qa-"
	ext := migratedBudgetEntries(prefix, 40, 500) // 20000 bytes
	for _, c := range []struct {
		budget, kept int
	}{
		{4096, 8}, // 4000 of 4096
		{8192, 8},
		{16384, 8},
		{32768, 8},
		{1 << 20, 8},
	} {
		got := memoryapp.EntryIDs(migratedStandingSelection(ext, c.budget))
		want := migratedBudgetIDs(prefix, 40-c.kept, 40)
		if !slices.Equal(got, want) {
			t.Errorf("budget %d: %d entries %v, want %d", c.budget, len(got), got, c.kept)
		}
	}
}

// Multi-byte text at the boundary: an entry is carried whole or left out, never cut, so the section stays valid UTF-8 and within the budget to the byte; one exactly at the budget fits, one byte over does not.
func TestMemoryExtensionStandingChoiceUTF8Boundary(t *testing.T) {
	for _, option := range []int{memoryapp.StandingDefault, 8192, 16384, 32768} {
		budget := min(option, 4096)
		// 3-byte runes: an entry of exactly budget bytes is carried alone.
		exact := proto.AssistantEntry{ID: proto.AssistantEntryID(memoryapp.ExtensionEntryIDPrefix + "qa-exact"), Text: strings.Repeat("记", budget/3) + strings.Repeat("a", budget%3)}
		if len(exact.Text) != budget {
			t.Fatalf("exact entry is %d bytes, want %d", len(exact.Text), budget)
		}
		if got := memoryapp.EntryIDs(migratedStandingSelection([]proto.AssistantEntry{exact}, option)); !slices.Equal(got, []string{string(exact.ID)}) {
			t.Errorf("budget %d: the entry of exactly the budget = %v", option, got)
		}
		// One more 4-byte rune past it: left out whole, the smaller older one still goes.
		over := proto.AssistantEntry{ID: proto.AssistantEntryID(memoryapp.ExtensionEntryIDPrefix + "qa-over"), Text: exact.Text[:budget-3] + "😀"}
		small := proto.AssistantEntry{ID: proto.AssistantEntryID(memoryapp.ExtensionEntryIDPrefix + "qa-small"), Text: "记忆"}
		a := migratedStandingSelection([]proto.AssistantEntry{small, over}, option)
		if got := memoryapp.EntryIDs(a); !slices.Equal(got, []string{string(small.ID)}) {
			t.Errorf("budget %d: one byte over = %v, want only the small one", option, got)
		}
		// Mixed CJK entries: whole, valid, within the budget.
		var mixed []proto.AssistantEntry
		for i := range 200 {
			mixed = append(mixed, proto.AssistantEntry{ID: proto.AssistantEntryID(memoryapp.ExtensionEntryIDPrefix + "qa-cjk-" + strconv.Itoa(i)), Text: strings.Repeat("原则画像", 10+i%7) + "😀"})
		}
		mixedBytes := 0
		for _, e := range mixed {
			mixedBytes += len(e.Text)
		}
		total := 0
		for _, e := range migratedStandingSelection(mixed, option) {
			if !utf8.ValidString(e.Text) {
				t.Errorf("budget %d: %s is not valid UTF-8", option, e.ID)
			}
			total += len(e.Text)
		}
		if total > budget || (mixedBytes > budget && total < budget-200) || (mixedBytes <= budget && total != mixedBytes) {
			t.Errorf("budget %d: carried %d of %d fixture bytes", option, total, mixedBytes)
		}
	}
}
