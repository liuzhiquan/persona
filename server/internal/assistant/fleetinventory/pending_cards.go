package fleetinventory

import (
	"cmp"

	"github.com/nwverse/persona/server/internal/proto"
)

// FileCards files pending cards (snap, unclaimed, as the hub holds them) under the sessions in want (by machine, the
// session ids) whose task runs see them, for the task views alone (assistant todoRunCards): a card's own session, the
// row it folds under (on that row's machine), the side session it folds through, and each listed row of its machine
// it passes on the way up to the row it folds under (Fold.Via). A copy filed under such a row reads as folded under it,
// so a task Agent that is itself folded under another row sees what its sub-agents ask, a card its supervisor holds
// included. It files nowhere else: who is told about a card, who may answer it and the rows' counts do not read this.
//
// Machine IDs are canonical (canonical), the want's as well; place is where session sid of machine folds in that
// machine's last complete list (Fold.Placement, Fold.Via), read for a card that does not already say what it folds
// under. Each card is filed once per session, in no order.
func FileCards(snap []proto.Interaction, want map[string]map[string]bool, canonical func(string) string,
	place func(machine, sid string) (underMachine, under, as, side string, via []string)) map[[2]string][]proto.Interaction {
	out := map[[2]string][]proto.Interaction{}
	if len(want) == 0 || len(snap) == 0 {
		return out
	}
	canonWant := make(map[string]map[string]bool, len(want))
	for m, ids := range want {
		cm := canonical(m)
		if canonWant[cm] == nil {
			canonWant[cm] = map[string]bool{}
		}
		for sid, ok := range ids {
			if ok {
				canonWant[cm][sid] = true
			}
		}
	}
	seen := map[[2]string]map[string]bool{}
	file := func(m, sid string, ix proto.Interaction) {
		if !canonWant[m][sid] {
			return
		}
		k := [2]string{m, sid}
		if seen[k] == nil {
			seen[k] = map[string]bool{}
		}
		if ix.ID != "" && seen[k][ix.ID] {
			return
		}
		if ix.ID != "" {
			seen[k][ix.ID] = true
		}
		out[k] = append(out[k], ix)
	}
	for _, ix := range snap {
		mid := canonical(ix.MachineID)
		ix.MachineID = mid
		underMid, under, as, side, via := place(mid, ix.SessionID)
		if ix.FoldedUnder == "" && under != "" {
			ix.FoldedUnder, ix.FoldedAs, ix.FoldedSide = under, as, side
			if underMid != "" {
				ix.FoldedUnderMachineID = canonical(underMid)
			}
		} else if ix.FoldedUnderMachineID != "" {
			ix.FoldedUnderMachineID = canonical(ix.FoldedUnderMachineID)
		}
		file(mid, ix.SessionID, ix)
		if ix.FoldedUnder != "" {
			file(cmp.Or(ix.FoldedUnderMachineID, mid), ix.FoldedUnder, ix)
		}
		if ix.FoldedSide != "" {
			file(mid, ix.FoldedSide, ix)
		}
		if under == "" || ix.FoldedUnder != under {
			continue // the rows on the way up are the fold's, for the row it says the card folds under
		}
		for _, row := range via {
			c := ix
			c.FoldedUnder, c.FoldedUnderMachineID, c.FoldedAs = row, "", ""
			file(mid, row, c)
		}
	}
	return out
}
