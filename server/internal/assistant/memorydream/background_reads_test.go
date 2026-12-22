package memorydream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/knowledge"
	"github.com/nwverse/persona/server/internal/assistant/memorycontrols/provenance"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/wireids"
)

type exitReadHost struct {
	*fakeHost
}

func (h *exitReadHost) InboxConfigFresh(context.Context) (assistantwire.InboxConfig, error) {
	return assistantwire.InboxConfig{}, nil
}

func (h *exitReadHost) Knowledge() *knowledge.Component { return new(knowledge.Component) }

func serveDreamRead(t *testing.T, base *platformtest.FakeBase, pattern, role string) (int, string) {
	t.Helper()
	handler := base.Route(pattern)
	if handler == nil {
		t.Fatalf("no handler for %s", pattern)
	}
	target := pattern
	if _, path, ok := strings.Cut(pattern, " "); ok {
		target = path
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if role != "" {
		req.Header.Set(assistantwire.RoleHeader, role)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestDisabledBackgroundRestartKeepsReadsPermissionsAndProvenanceRollback(t *testing.T) {
	ctx := t.Context()
	prov := newDreamProvStore()
	base := platformtest.NewBase(t)
	store := &memPlatformProvStore{Store: base.MemStore(), pStore: prov}
	now := time.Now().UTC()

	journal := At(store)
	run, err := journal.BeginWithID(ctx, assistantwire.MemoryDreamKindPreferences, "run-history", now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	change := Change{
		Before: "old preference", After: "new preference", Summary: "existing run",
		Cwd: "/home/me", Progress: &Progress{Machine: "server", Session: "main"},
	}
	if err := journal.Prepare(ctx, run, change); err != nil {
		t.Fatal(err)
	}
	if err := journal.Finish(ctx, run, assistantwire.MemoryDreamStateChanged, "", now, nil); err != nil {
		t.Fatal(err)
	}

	proposal := assistantwire.MemoryDreamProposalRecord{MemoryDreamProposal: assistantwire.MemoryDreamProposal{
		ID: "proposal-existing", Scope: assistantwire.MemoryDreamProposalScopeGlobalBoundary,
		Status: assistantwire.MemoryDreamProposalStatusPending, After: "answer briefly",
		Pairs:     []assistantwire.MemoryDreamFewShotPair{{Before: "long", After: "brief"}},
		Summary:   "existing proposal",
		CreatedAt: now.Format(time.RFC3339),
	}}
	if err := store.PutSetting(ctx, ProposalsKey, assistantwire.MemoryDreamProposalBook{
		Proposals: []assistantwire.MemoryDreamProposalRecord{proposal},
	}); err != nil {
		t.Fatal(err)
	}

	scope := dreamArtifactScope("server", "/home/me")
	artifactID := dreamArtifactID("server", "/home/me")
	for i, content := range []string{"owner version one\n", "owner version two\n"} {
		req := provenance.NewWriteRequest(
			assistantwire.ArtifactKindMemoryFile, scope, "dreaming.md",
			assistantwire.ProvenanceSourceOwnerManual, content,
		).WithAuthor("owner").WithMachine(wireids.MachineID("server"))
		if _, err := provenance.RecordVersion(ctx, prov, req); err != nil {
			t.Fatalf("seed provenance v%d: %v", i+1, err)
		}
	}

	newComponent := func(b *platformtest.FakeBase) *Component {
		b.SetStore(store)
		h := &exitReadHost{fakeHost: &fakeHost{
			FakeBase: b,
			store:    store,
			binding:  NewBinding("server", "main", false, nil).WithManagerID("manager"),
		}}
		c := New(h)
		c.Routes()
		return c
	}

	firstBase := platformtest.NewBase(t)
	newComponent(firstBase)
	beforeStatus, beforeProposals := dreamReadBodies(t, firstBase)

	// A new component on the same durable settings and provenance store is the restart boundary.
	secondBase := platformtest.NewBase(t)
	newComponent(secondBase)
	afterStatus, afterProposals := dreamReadBodies(t, secondBase)
	if afterStatus != beforeStatus || afterProposals != beforeProposals {
		t.Fatalf("restart changed read responses:\nstatus before=%s after=%s\nproposals before=%s after=%s",
			beforeStatus, afterStatus, beforeProposals, afterProposals)
	}
	if !strings.Contains(afterStatus, "run-history") || !strings.Contains(afterStatus, string(assistantwire.MemoryDreamPhaseOff)) {
		t.Fatalf("status lost existing history or off state: %s", afterStatus)
	}
	if !strings.Contains(afterProposals, "proposal-existing") {
		t.Fatalf("proposal list lost existing proposal: %s", afterProposals)
	}
	pending, err := ProposalsAt(store).ListPending(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("ListPending after restart = %d, %v; want 1", len(pending), err)
	}
	got, ok, err := ProposalsAt(store).Get(ctx, "proposal-existing")
	if err != nil || !ok || got.ID != "proposal-existing" {
		t.Fatalf("Get proposal after restart = (%+v, %v, %v)", got, ok, err)
	}
	history, err := prov.ListArtifactProvenanceHistory(ctx, artifactID, 10)
	if err != nil || len(history) != 2 {
		t.Fatalf("provenance history after restart = %d versions, %v; want 2", len(history), err)
	}

	// The Core rollback path still restores the selected version and appends an owner rollback version.
	var live string
	memoryOp := func(_ context.Context, op map[string]any, out any) error {
		switch op["op"] {
		case "list":
			payload, err := json.Marshal(map[string]any{"files": []map[string]string{{
				"Name": "MEMORY.md", "Content": "- [Preferences](dreaming.md)\n",
			}}})
			if err != nil {
				return err
			}
			return json.Unmarshal(payload, out)
		case "write":
			if op["name"] == "dreaming.md" {
				live, _ = op["content"].(string)
			}
		}
		return nil
	}
	provenanceHost := provenance.NewHost(
		secondBase, secondBase, memoryOp,
		func(context.Context, string, string) (string, string, error) {
			return "server", "/home/me", nil
		}, nil, nil, nil,
	)
	svc := provenance.New(provenanceHost)
	rolledBack, err := svc.Rollback(ctx, artifactID, assistantwire.ProvenanceRollbackRequest{
		ExpectedVersion: 2, TargetVersion: 1,
	})
	if err != nil {
		t.Fatalf("provenance rollback with background off: %v", err)
	}
	if live != "owner version one\n" || rolledBack.Version.Version != 3 ||
		rolledBack.Version.Source != assistantwire.ProvenanceSourceOwnerRollback ||
		rolledBack.Version.RestoredFromVersion != 1 {
		t.Fatalf("rollback live=%q response=%+v", live, rolledBack)
	}
	latest, err := prov.LatestArtifactProvenanceVersion(ctx, artifactID)
	if err != nil || latest.Version != 3 || latest.ContentText != live {
		t.Fatalf("latest after rollback = %+v, %v; live=%q", latest, err, live)
	}
}

func dreamReadBodies(t *testing.T, base *platformtest.FakeBase) (status, proposals string) {
	t.Helper()
	for _, tc := range []struct {
		pattern string
		role    string
		want    int
	}{
		{assistantwire.RouteGetMemoryDreams, "", http.StatusOK},
		{assistantwire.RouteGetMemoryDreams, "read-only", http.StatusForbidden},
		{assistantwire.RouteGetMemoryDreamProposals, "", http.StatusOK},
		{assistantwire.RouteGetMemoryDreamProposals, "read-only", http.StatusForbidden},
	} {
		code, body := serveDreamRead(t, base, tc.pattern, tc.role)
		if code != tc.want {
			t.Fatalf("%s role=%q: code=%d want=%d body=%s", tc.pattern, tc.role, code, tc.want, body)
		}
		if tc.role == "" {
			if tc.pattern == assistantwire.RouteGetMemoryDreams {
				status = body
			} else {
				proposals = body
			}
		}
	}
	return status, proposals
}
