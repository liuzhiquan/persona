package channelpace

import (
	"cmp"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
)

// BuildChannelsReport projects recent channel conversations, current runs and answered marks into the hub's small
// whole-snapshot report. Recent lists are newest first per channel; the report sorts each conversation's channels by
// recency and every conversation by machine and session.
func BuildChannelsReport(recent map[string][]channel.Conversation, runs []*channel.Run,
	answered map[[2]string]time.Time,
) *assistantwire.ChannelsReport {
	out := &assistantwire.ChannelsReport{Marks: []assistantwire.ChannelMark{}, Turns: []assistantwire.ChannelTurn{}}
	type mark struct {
		id string
		at time.Time
	}
	marks := map[[2]string][]mark{}
	for id, conversations := range recent {
		for _, r := range conversations {
			k := [2]string{r.MachineID, r.SessionID}
			marks[k] = append(marks[k], mark{id, r.At})
		}
	}
	for k, ms := range marks {
		slices.SortFunc(ms, func(a, b mark) int {
			if n := b.at.Compare(a.at); n != 0 {
				return n
			}
			return cmp.Compare(a.id, b.id)
		})
		m := assistantwire.ChannelMark{MachineID: k[0], SessionID: k[1]}
		for _, x := range ms {
			m.Channels = append(m.Channels, x.id)
		}
		out.Marks = append(out.Marks, m)
	}
	busy := map[[2]string]bool{}
	for _, r := range runs {
		k := [2]string{r.MachineID, r.SessionID}
		if !r.ReceiptPending && !busy[k] {
			busy[k] = true
			out.Turns = append(out.Turns, assistantwire.ChannelTurn{MachineID: k[0], SessionID: k[1]})
		}
	}
	for k, at := range answered {
		if !busy[k] {
			out.Turns = append(out.Turns, assistantwire.ChannelTurn{MachineID: k[0], SessionID: k[1], Answered: at.UTC()})
		}
	}
	slices.SortFunc(out.Marks, func(a, b assistantwire.ChannelMark) int {
		return cmp.Compare(a.MachineID+"/"+a.SessionID, b.MachineID+"/"+b.SessionID)
	})
	slices.SortFunc(out.Turns, func(a, b assistantwire.ChannelTurn) int {
		return cmp.Compare(a.MachineID+"/"+a.SessionID, b.MachineID+"/"+b.SessionID)
	})
	return out
}
