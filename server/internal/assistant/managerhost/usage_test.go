package managerhost

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/conversationhistory"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/wireids"
)

func TestUsageOwners(t *testing.T) {
	const a, b = "conv_lead_a", "conv_lead_b"
	now := time.Now().Truncate(time.Minute)
	before, after := now.Add(-time.Minute), now.Add(time.Minute)
	switchAt := now.Add(30 * time.Second)
	m := NewUsageMembership("main-conversation", map[[2]string]bool{
		{"server", a}: true, {"server", b}: true, {"server", "main-conversation"}: true, {"server", "supervisor"}: true,
	}, map[string]bool{a: true, b: true})
	m.File([2]string{"box", "filed"}, b, true)
	m.File([2]string{"box", "both"}, b, true)
	m.File([2]string{"box", "removed"}, b, false)
	m.Link("box", "both", "task", a, true, now, &after)
	m.Link("old-box", "scratch", "task", a, true, before)
	m.Link("box", "scratch", "task", a, true, before) // duplicate task link through a machine alias
	m.Link("box", "shared", "task", a, true, before)
	m.Link("box", "other", "task", b, true, before)
	m.Link("box", "moved", "task", a, true, before, &switchAt)
	m.Link("box", "moved", "task", b, true, switchAt)
	m.Link("server", b, "task", a, true, now)
	m.Link("box", "stale", "task", "not-registered", true, before)
	m.Link("box", "dismissed", "task", b, true, before, &after, &now)
	m.Link("box", "legacy", "old-task", "", false, before)
	m.Link("box", "cleared", "old-task", "", true, before)
	legacyCalls := 0
	aliases := func(machine string) []string {
		if machine == "box" {
			return []string{"box", "old-box"}
		}
		return []string{machine}
	}
	root := &db.LogicalConversation{MachineID: "server", SessionID: a}
	index := map[[2]string]*db.LogicalConversation{
		{"old-box", "segment-a"}: root,
		{"second", "segment-b"}:  root,
		{"box", "ambiguous"}:     root,
		{"old-box", "ambiguous"}: {MachineID: "server", SessionID: b},
		{"box", "deleted"}:       {MachineID: "server", SessionID: a, Deleted: true},
	}
	lookup := m.Lookup(func(machine string) string {
		if machine == "old-box" {
			return "box"
		}
		return machine
	}, conversationhistory.IndexLookup(index, aliases), func(directions map[string]string) map[string]string {
		legacyCalls++
		return map[string]string{"old-task": a}
	})
	for _, tc := range []struct {
		machine, session string
		at               time.Time
		id               wireids.ConversationID
		role             devicewire.UsageRole
	}{
		{"server", a, now, a, devicewire.UsageLeader},
		{"server", b, now, b, devicewire.UsageLeader},
		{"server", "main-conversation", now, devicewire.UsageMain, devicewire.UsageLeader},
		{"box", a, now, "", ""},
		{"box", "ambiguous", now, "", ""},
		{"box", "deleted", now, "", ""},
		{"server", "supervisor", now, "", ""},
		{"box", "segment-a", now, a, devicewire.UsageLeader},
		{"second", "segment-b", now, a, devicewire.UsageLeader},
		{"box", "dismissed", now, "", ""},
		{"box", "dismissed", before, b, devicewire.UsageWorker},
		{"server", "chat-a", now, "", ""},
		{"box", "filed", now, b, devicewire.UsageWorker},
		{"box", "removed", now, "", ""},
		{"box", "cleared", now, "", ""},
		{"box", "both", now, a, devicewire.UsageWorker},
		{"box", "both", after, b, devicewire.UsageWorker},
		{"box", "scratch", now, a, devicewire.UsageWorker},
		{"box", "shared", now, a, devicewire.UsageWorker},
		{"box", "other", now, b, devicewire.UsageWorker},
		{"box", "moved", before, a, devicewire.UsageWorker},
		{"box", "moved", now, "", ""},
		{"box", "moved", after, b, devicewire.UsageWorker},
		{"box", "stale", now, "", ""},
	} {
		if got := lookup(tc.machine, tc.session, tc.at.Unix()); got.DirectionID != tc.id || got.Role != tc.role {
			t.Errorf("%+v: got %+v", tc, got)
		}
	}

	if legacyCalls != 0 {
		t.Fatal("loaded legacy task tree for unrelated sessions")
	}
	for _, at := range []time.Time{before, now} {
		if got := lookup("box", "legacy", at.Unix()); got.DirectionID != a || got.Role != devicewire.UsageWorker {
			t.Errorf("legacy task: %+v", got)
		}
	}
	if legacyCalls != 1 {
		t.Errorf("legacy projection built %d times", legacyCalls)
	}
}

func TestUsageOwnersManualVsUnknownAndLaunchWindow(t *testing.T) {
	const dirA = "conv_lead_a"
	minute0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	minute1 := minute0.Add(time.Minute)
	launchAt := minute0.Add(55 * time.Second)
	linkedAt := minute1.Add(2 * time.Second)

	// Pre-launch timestamp helper clamps to now and preserves launch time before now.
	ctx := WithAgentStartTime(context.Background(), launchAt)
	if got := EffectiveLinkTime(ctx, linkedAt); !got.Equal(launchAt) {
		t.Fatalf("EffectiveLinkTime(before now) = %v, want %v", got, launchAt)
	}
	if got := EffectiveLinkTime(ctx, launchAt.Add(-time.Second)); !got.Equal(launchAt.Add(-time.Second)) {
		t.Fatalf("EffectiveLinkTime(after now) = %v, want now", got)
	}

	if got := EffectiveLinkTime(ctx, launchAt.Add(2*time.Minute+time.Nanosecond)); !got.Equal(launchAt.Add(2*time.Minute + time.Nanosecond)) {
		t.Fatal("stale launch time escaped the two-minute bound")
	}
	m := NewUsageMembership("main-chat", map[[2]string]bool{
		{"server", dirA}: true,
	}, map[string]bool{dirA: true})
	m.Link("box", "cross-min-worker", "todo_1", dirA, true, linkedAt)
	m.Link("box", "late-manual-link", "todo_2", dirA, true, minute0.Add(10*time.Minute))
	m.SetPersonaSessions(map[[2]string]time.Time{
		{"box", "cross-min-worker"}:  launchAt,
		{"old-box", "persona-alias"}: minute0,
		{"server", "logical-root"}:   minute0,
		{"box", "late-manual-link"}:  minute0,
	})
	aliases := func(machine string) []string {
		if machine == "box" {
			return []string{"box", "old-box"}
		}
		return []string{machine}
	}
	index := map[[2]string]*db.LogicalConversation{
		{"box", "seg-of-root"}: {MachineID: "server", SessionID: "logical-root"},
		{"box", "deleted-seg"}: {MachineID: "server", SessionID: dirA, Deleted: true},
	}
	lookup := m.Lookup(func(machine string) string {
		if machine == "old-box" {
			return "box"
		}
		return machine
	}, conversationhistory.IndexLookup(index, aliases), func(map[string]string) map[string]string {
		return map[string]string{}
	})

	cases := []struct {
		name    string
		machine string
		session string
		at      time.Time
		want    devicewire.UsageOwner
	}{
		{
			name:    "cross-minute launch attributes first minute via started_at alignment",
			machine: "box", session: "cross-min-worker", at: minute0,
			want: devicewire.UsageOwner{DirectionID: dirA, Role: devicewire.UsageWorker},
		},
		{
			name:    "cross-minute launch attributes second minute",
			machine: "box", session: "cross-min-worker", at: minute1,
			want: devicewire.UsageOwner{DirectionID: dirA, Role: devicewire.UsageWorker},
		},
		{
			name:    "link far after start is not pulled back past slack",
			machine: "box", session: "late-manual-link", at: minute0,
			want: devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown},
		},
		{
			name:    "unlinked Persona session via machine alias classifies as unknown",
			machine: "box", session: "persona-alias", at: minute0,
			want: devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown},
		},
		{
			name:    "unlinked Persona session via logical root classifies as unknown",
			machine: "box", session: "seg-of-root", at: minute0,
			want: devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown},
		},
		{
			name:    "deleted logical conversation stays unknown not manual",
			machine: "box", session: "deleted-seg", at: minute0,
			want: devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown},
		},
		{
			name:    "standalone terminal session not in node_sessions classifies as manual",
			machine: "box", session: "standalone-cli", at: minute0,
			want: devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageManual},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lookup(tc.machine, tc.session, tc.at.Unix()); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
