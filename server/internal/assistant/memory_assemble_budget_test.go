package assistant

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistant/memoryapp"
	"github.com/nwverse/persona/server/internal/extmgr"
	"github.com/nwverse/persona/server/internal/proto"
)

func budgetEntries(prefix string, n, size int) []proto.AssistantEntry {
	var out []proto.AssistantEntry
	for i := range n {
		out = append(out, proto.AssistantEntry{ID: proto.AssistantEntryID(prefix + strconv.Itoa(i)), Text: "qa alpha beta " + strings.Repeat("q", size-len("qa alpha beta "))})
	}
	return out
}

func budgetIDs(prefix string, from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, prefix+strconv.Itoa(i))
	}
	return out
}

func knownGeneral(proto.AssistantEntry) infoUse { return infoUse{Known: true} }

var standingMain = assembleFor{Role: memoryapp.RoleStanding, SpaceKnown: true}

// The largest stated source budget reaches the assembler through merged sources and standingOnly;
// one source's pages' own maximum is covered by memoryapp.TestMemoryExtensionBatchOfStandingBytes.
func TestMemoryExtensionStandingBytesCarried(t *testing.T) {
	page := func(n int) wire.MemoryEntriesResult {
		return wire.MemoryEntriesResult{Tagged: true, StandingBytes: n,
			Entries: []wire.MemoryEntry{{ID: "qa-" + strconv.Itoa(n), Text: "qa: entry", Status: "active", Standing: true}}}
	}
	b, failed := memoryExtensionMerge([]extmgr.MemorySourceRead{
		{Name: "qa-one", Pages: []wire.MemoryEntriesResult{page(1000)}},
		{Name: "qa-two", Pages: []wire.MemoryEntriesResult{page(5000)}},
	})
	if failed || b.StandingBytes != 5000 {
		t.Errorf("merged standing_bytes = %d (failed %v), want 5000", b.StandingBytes, failed)
	}
	if got := b.standingOnly().StandingBytes; got != 5000 {
		t.Errorf("standingOnly kept %d", got)
	}
}

func TestMemoryExtensionStandingDefaultEndToEnd(t *testing.T) {
	ctx := context.Background()
	s, src := memoryExtensionService(t, true)
	var ext []wire.MemoryEntry
	for i := range 9 { // 9 × 450 = 4050 bytes
		ext = append(ext, wire.MemoryEntry{ID: "qa-standing-" + strconv.Itoa(i), Text: "qa: " + strings.Repeat("r", 446), Standing: true})
	}
	src.batch = memoryExtensionBatch{Entries: qaSourceEntries(ext...), Tagged: true}
	s.memoryEntries = &memEntrySource{entries: []proto.AssistantEntry{entryQAPlain, entryQAMain}}
	a, err := s.standingMemory(ctx, "qa-main")
	if err != nil {
		t.Fatal(err)
	}
	got := entryIDList(a.Entries)
	for _, e := range ext {
		if !slices.Contains(got, memoryExtensionIDPrefix+e.ID) {
			t.Errorf("standing = %v, missing %s", got, e.ID)
		}
	}
	if !slices.Contains(got, string(entryQAPlain.ID)) || !slices.Contains(got, string(entryQAMain.ID)) {
		t.Errorf("standing = %v, missing the ledger's entries", got)
	}
	// The snapshot's section carries them all as well (assembleExtension).
	b := src.batch.standingOnly()
	if n := len(s.assembleExtension(ctx, s.assembleForConversation(ctx, "qa-main", memoryapp.RoleStanding), b).Entries); n != len(ext) {
		t.Errorf("standing section carries %d of %d", n, len(ext))
	}
}
