package knowledge

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/knowledgeuihost"
)

// toolUI is the knowledge-history module's layer answering its tools with the tool's name.
type toolUI struct{ knowledgeuihost.Layer }

func (toolUI) Call(_ context.Context, name string, _ json.RawMessage) (string, error) {
	return "ran " + name, nil
}

// Without the module's layer its tools are unknown; with it, they are the layer's.
func TestHistoryToolIsTheLayers(t *testing.T) {
	ctx := context.Background()
	c := newKBService(t, newFakeHub())
	if _, err := c.HistoryTool(ctx, "kb_history_status", json.RawMessage(`{}`)); err == nil || err.Error() != "unknown tool kb_history_status" {
		t.Fatalf("without the module: %v", err)
	}
	c.ui = toolUI{}
	if out, err := c.HistoryTool(ctx, "kb_history_status", json.RawMessage(`{}`)); err != nil || out != "ran kb_history_status" {
		t.Fatalf("with the module: %q, %v", out, err)
	}
}

// The module's host is the component: the knowledge base's settings and the history import's part of them, an
// import port bound to the current archive, the import's notice through Host.HistoryNotice, and
// the connectors' archives asked of the hub with the source's id.
func TestUIHostAnswersFromTheComponent(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub()
	c := newKBService(t, f)
	h := knowledgeUIHost{c}
	history := &assistantwire.KBHistory{Enabled: true}
	f.mu.Lock()
	f.hello.KB = &assistantwire.KBSettings{History: history}
	f.mu.Unlock()
	if h.HistorySettings(ctx) != history || h.History(ctx) != history {
		t.Fatalf("settings %+v, history %+v", h.HistorySettings(ctx), h.History(ctx))
	}
	a, err := h.HistoryAssets(ctx)
	if err != nil || a.ReadOnly() || a.DataDir() != c.Current().Store.Dir {
		t.Fatalf("writable archive: %v", err)
	}
	f.mu.Lock()
	f.hello.KB = &assistantwire.KBSettings{History: history, ReadOnly: true}
	f.mu.Unlock()
	if h.History(ctx) != nil || h.HistorySettings(ctx) != history {
		t.Fatal("a read-only knowledge base has no history import")
	}
	if a, err := h.HistoryAssets(ctx); err != nil || !a.ReadOnly() {
		t.Fatalf("read-only archive: %v", err)
	}

	h.Notify(ctx, "Import paused", "The source asked to wait.")
	if got := f.Pushes(); len(got) != 1 || got[0].Subtitle != "Persona" || got[0].Title != "Import paused" || got[0].Body != "The source asked to wait." {
		t.Fatalf("notice: %+v", got)
	}

	f.answerApp(assistantwire.AppConnectors, assistantwire.ConnectorsArchives, func(json.RawMessage) (any, error) {
		return assistantwire.Archives{Archives: []assistantwire.ArchiveSource{{ID: "chat", History: true}}}, nil
	})
	f.answerApp(assistantwire.AppConnectors, assistantwire.ConnectorsHistoryChats, func(json.RawMessage) (any, error) {
		return assistantwire.HistoryChatsResult{Chats: []connectorwire.HistoryChat{{ID: "d1", Name: "Direct One"}}}, nil
	})
	if list, err := h.Archives(ctx); err != nil || len(list) != 1 || list[0].ID != "chat" {
		t.Fatalf("archives: %+v, %v", list, err)
	}
	if chats, err := h.HistoryChats(ctx, "chat"); err != nil || len(chats) != 1 || chats[0].ID != "d1" {
		t.Fatalf("chats: %+v, %v", chats, err)
	}
	if asked := f.appParams(assistantwire.AppConnectors, assistantwire.ConnectorsHistoryChats); len(asked) != 1 || asked[0]["id"] != "chat" {
		t.Fatalf("the source's chats were asked with %+v", asked)
	}
}

func TestSupervisedJobsHistoryDisabled(t *testing.T) {
	c := newKBService(t, newFakeHub())
	if jobs := c.JobSnapshots(t.Context()); len(jobs) != 1 || jobs[0].State != "unavailable" {
		t.Fatal(jobs)
	}
	h := knowledgeUIHost{c}
	h.JobWake("archive")
	select {
	case source := <-c.JobWakes():
		if source != "archive" {
			t.Fatal(source)
		}
	default:
		t.Fatal("stop hint was lost")
	}
}

type pressureTestStore struct {
	platform.Store
	report db.PoolStatsReport
}

func (s *pressureTestStore) PoolStats() db.PoolStatsReport { return s.report }

func TestUIHostPressureReportsForegroundPoolAndActivity(t *testing.T) {
	st := &pressureTestStore{
		Store: newKBStore(),
		report: db.PoolStatsReport{
			SaturatedTotal:        3,
			LockNotAvailableTotal: 2,
			Pools: []db.PoolStat{
				{Role: db.PoolBackground.String(), MaxConns: 10, Acquired: 10, Waiting: 9},
				{Role: db.PoolForeground.String(), MaxConns: 10, Acquired: 8, Waiting: 4},
			},
		},
	}
	c := kbServiceOn(t, newFakeHub(), st, t.TempDir(), nil)
	done := c.trackForeground()

	fgWaiting, fgUtil, sat, locks, active := (knowledgeUIHost{c}).HostPressure(t.Context())
	if fgWaiting != 4 || fgUtil != 80 || sat != 3 || locks != 2 || active != 1 {
		done()
		t.Fatalf("HostPressure = (wait=%d util=%d sat=%d locks=%d active=%d), want (4, 80, 3, 2, 1)",
			fgWaiting, fgUtil, sat, locks, active)
	}
	done()
	_, _, _, _, active = (knowledgeUIHost{c}).HostPressure(t.Context())
	if active != 0 {
		t.Fatalf("after foreground release active = %d, want 0", active)
	}
}
