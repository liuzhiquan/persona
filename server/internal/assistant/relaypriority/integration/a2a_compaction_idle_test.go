package integration_test

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestA2ACompactionCompletionNotifiesRecipientIdle(t *testing.T) {
	svc, hub, st := newA2AConfirmService(t)
	var mu sync.Mutex
	readyCount := map[string]int{}
	readyCh := make(chan string, 16)
	st.onReady = func(machine, session string) {
		key := machine + "/" + session
		mu.Lock()
		readyCount[key]++
		mu.Unlock()
		readyCh <- key
	}

	const sid = "main-0001"
	const target = "mac/" + sid
	sendRows := func(rows ...proto.Session) {
		hub.mu.Lock()
		hub.sessions["mac"] = rows
		hub.mu.Unlock()
		raw, err := json.Marshal(map[string]any{"sessions": rows})
		if err != nil {
			t.Fatal(err)
		}
		svc.NodeEvent("mac", "sessions.changed", raw)
	}
	waitReady := func(key string, want int, label string) {
		t.Helper()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			mu.Lock()
			got := readyCount[key]
			mu.Unlock()
			if got >= want {
				return
			}
			select {
			case <-readyCh:
			case <-timer.C:
				mu.Lock()
				got := readyCount[key]
				mu.Unlock()
				t.Fatalf("%s: A2AReady(%s) count = %d, want %d", label, key, got, want)
			}
		}
	}

	base := proto.Session{
		MachineID: "mac", SessionID: sid, Cwd: "/home/me/.persona/assistant",
		Assistant: true, Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(),
	}
	// Initial idle poll records A2AIdle=true and fires A2AReady once.
	sendRows(base)
	waitReady(target, 1, "initial idle poll")

	// Standalone compaction on an idle row must preserve prior turn status while clearing A2AIdle
	// so compaction completion onto an idle row triggers a2aRecipientIdle (#33727).
	compacting := base
	compacting.Compaction = &proto.Compaction{State: proto.CompactionRunning}
	sendRows(compacting)

	settled := base
	settled.Compaction = &proto.Compaction{State: proto.CompactionDone}
	sendRows(settled)
	waitReady(target, 2, "post-compaction idle poll")

	// Steady settled poll must not spuriously re-fire A2AReady; fence with a new idle peer session
	// on the same inOrder queue so no fixed sleep is needed.
	fence := proto.Session{
		MachineID: "mac", SessionID: "fence-0001", Cwd: "/home/me/.persona/assistant",
		Assistant: true, Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(),
	}
	sendRows(settled, fence)
	waitReady("mac/fence-0001", 1, "steady post-compaction fence")
	mu.Lock()
	got := readyCount[target]
	mu.Unlock()
	if got != 2 {
		t.Fatalf("steady post-compaction poll A2AReady(%s) count = %d, want 2", target, got)
	}
}
