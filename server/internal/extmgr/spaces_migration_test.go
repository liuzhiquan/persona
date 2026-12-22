package extmgr

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extension"
)

type spacesMigrationTestStore struct {
	*extensionStore
	tracks        []db.Track
	backfillCalls int
}

func (s *spacesMigrationTestStore) Tracks(context.Context) ([]db.Track, error) {
	return s.tracks, nil
}

func (s *spacesMigrationTestStore) BackfillUnboundTracksForKind(_ context.Context, kind, extensionID, installation string) (int64, error) {
	s.backfillCalls++
	var n int64
	for i := range s.tracks {
		t := &s.tracks[i]
		if (t.Kind == kind || t.Kind == "") && !t.Builtin && t.Slug != "health" && t.BoundExtension == "" && t.BoundInstallation == "" {
			t.BoundExtension, t.BoundInstallation = extensionID, installation
			n++
		}
	}
	return n, nil
}

func spacesMigrationManager(t *testing.T, tracks []db.Track) (*Manager, *spacesMigrationTestStore) {
	t.Helper()
	h := newTestManager(t)
	st := &spacesMigrationTestStore{extensionStore: newExtensionStore(), tracks: tracks}
	h.store = st
	startTestExtensions(t, h)
	return h, st
}

func TestSpacesMigrationFreshHubDoesNotInstall(t *testing.T) {
	h, st := spacesMigrationManager(t, nil)
	done, err := h.migrateSpaces(t.Context())
	if err != nil || !done {
		t.Fatalf("fresh migration: %v %v", done, err)
	}
	if h.extensions.reg.Get(spacesMigrationID) != nil {
		t.Fatal("a fresh hub received the extension")
	}
	var state spacesMigrationState
	if found, _ := st.Setting(t.Context(), spacesMigrationKey, &state); !found || state.Status != "not_needed" {
		t.Fatalf("state: %+v", state)
	}
}

func TestSpacesMigrationDisabledChoiceWins(t *testing.T) {
	h, st := spacesMigrationManager(t, []db.Track{{Slug: "existing", Kind: "space"}})
	manifest, err := extension.Parse([]byte(`{"manifest_version":1,"id":"space-conversations","name":"Spaces","version":"0.1.0","engines":{"plugin_protocol":1},"runtime":{"command":{"linux-amd64":"bin/spaces"}},"contributes":{"ui":[{"id":"home","title":"Spaces","placement":"nav_page"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.extensions.reg.AddHubJSON(manifest, nil, false); err != nil {
		t.Fatal(err)
	}
	done, err := h.migrateSpaces(t.Context())
	if err != nil || done || h.extensions.reg.Get(spacesMigrationID).Record.Enabled {
		t.Fatalf("disabled choice was overwritten or backfill stopped retrying: %v %v", done, err)
	}
	if st.backfillCalls != 0 {
		t.Fatal("a non-official local package claimed legacy spaces")
	}
	var marker spacesMigrationState
	if found, _ := st.Setting(t.Context(), spacesBackfillKey, &marker); found && marker.Status == "done" {
		t.Fatal("the backfill marker settled for an untrusted installation")
	}
}

func TestSpacesMigrationInstallsVerifiedOfficialPackage(t *testing.T) {
	h, st := spacesMigrationManager(t, []db.Track{{Slug: "existing", Kind: ""}})
	key := newMarketKey(t)
	useOfficialMarket(t, "github:example/plugins", key.text)
	dir := uiPackage(t)
	manifestPath := filepath.Join(dir, extension.ManifestFile)
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	m["id"] = spacesMigrationID
	m["permissions"] = map[string]any{"hub": []string{extension.ScopeSpaces}}
	if err := os.WriteFile(filepath.Join(dir, "bin", "ui"), []byte("#!/bin/sh\nEXAMPLE_UI_ID=space-conversations PERSONA_TEST_PLUGIN=ui exec "+os.Args[0]+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m["contributes"] = map[string]any{"track_kinds": []any{map[string]any{"id": "space", "title": "Space", "config": map[string]any{
		"schema": 1, "template": "space", "context": "track", "default_categories": []string{}, "tag_focus": []string{}, "rhythms": []any{},
		"attention": map[string]any{"push_cap": "P0", "deep_default": "quick", "enter_mode": "none"}, "supervision": "none",
		"usage": []any{}, "assembly": "track", "channels": []string{}, "sidebar": map[string]any{"group": "spaces"},
	}}}}
	manifest, _ = json.Marshal(m)
	if err := os.WriteFile(manifestPath, manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := tarDir(t, dir)
	gh := &fakeGitHub{release: "v1", files: map[string][]byte{}, assets: map[string][]byte{"space.tar.gz": pkg}}
	srv := httptest.NewTLSServer(gh)
	defer srv.Close()
	gh.files[extension.IndexFile] = key.sign(marketIndex(t, "Official", marketEntry(t, dir, "release:v1/space.tar.gz", pkg)))
	h.extensions.markets.client = srv.Client()
	h.extensions.markets.githubAPI = srv.URL
	done, err := h.migrateSpaces(t.Context())
	if err != nil || !done {
		t.Fatalf("migration: %v %v", done, err)
	}
	installed := h.extensions.reg.Get(spacesMigrationID)
	if installed == nil || !installed.Record.Enabled || len(installed.Manifest.TrackKinds()) != 1 {
		t.Fatalf("installed: %+v", installed)
	}
	wantInstallation := db.ExtensionInstallationScope(installed.Record.StorageKey(), installed.Record.InstalledAt)
	if st.backfillCalls != 1 || len(st.tracks) != 1 || st.tracks[0].BoundExtension != spacesMigrationID ||
		st.tracks[0].BoundInstallation != wantInstallation {
		t.Fatalf("legacy track was not backfilled once: calls=%d tracks=%+v", st.backfillCalls, st.tracks)
	}
	var backfill spacesMigrationState
	if found, _ := st.Setting(t.Context(), spacesBackfillKey, &backfill); !found || backfill.Status != "done" {
		t.Fatalf("backfill marker: %+v", backfill)
	}
	items, err := h.DomainTrackKinds(t.Context())
	if err != nil || len(items) != 1 || items[0].ID != "space" {
		t.Fatalf("contributed kinds: %+v, %v", items, err)
	}
	// The assistant is told which extension contributes the kind (assistant/track_space_md.go spaceStateRefusal).
	raw, err := h.DomainTrackKindsJSON(t.Context())
	var withOwner []struct {
		ID        string `json:"id"`
		Extension string `json:"extension"`
	}
	if err != nil || json.Unmarshal(raw, &withOwner) != nil || len(withOwner) != 1 || withOwner[0].ID != "space" ||
		withOwner[0].Extension != spacesMigrationID {
		t.Fatalf("contributed kinds for the assistant: %s, %v", raw, err)
	}
	// With an unbound row still pending, a temporarily disabled official installation keeps the migration in its
	// retry loop. Re-enabling it lets the next pass finish without reinstalling or changing the user's choice.
	st.tracks = append(st.tracks, db.Track{Slug: "existing-late", Kind: "space"})
	st.backfillCalls = 0
	if err := st.PutSetting(t.Context(), spacesBackfillKey, spacesMigrationState{Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	if err := h.extensions.reg.SetEnabled(t.Context(), spacesMigrationID, false, "test"); err != nil {
		t.Fatal(err)
	}
	if done, err := h.migrateSpaces(t.Context()); err != nil || done || st.backfillCalls != 0 {
		t.Fatalf("disabled official installation must retry: done=%v err=%v calls=%d", done, err, st.backfillCalls)
	}
	if err := h.extensions.reg.SetEnabled(t.Context(), spacesMigrationID, true, "test"); err != nil {
		t.Fatal(err)
	}
	if done, err := h.migrateSpaces(t.Context()); err != nil || !done || st.backfillCalls != 1 {
		t.Fatalf("recovered official installation backfill: done=%v err=%v calls=%d", done, err, st.backfillCalls)
	}
	if got := st.tracks[1]; got.BoundExtension != spacesMigrationID || got.BoundInstallation != wantInstallation {
		t.Fatalf("the existing-install path did not bind the legacy track: %+v", got)
	}

	// Once settled, disabling the extension neither reruns the backfill nor gets it re-enabled.
	if err := h.extensions.reg.SetEnabled(t.Context(), spacesMigrationID, false, "test"); err != nil {
		t.Fatal(err)
	}
	if done, err := h.migrateSpaces(t.Context()); err != nil || !done || h.extensions.reg.Get(spacesMigrationID).Record.Enabled {
		t.Fatalf("disabled extension was reinstalled: %v %v", done, err)
	}
	if st.backfillCalls != 1 {
		t.Fatalf("the settled backfill ran again after disable/reinstall: %d calls", st.backfillCalls)
	}
}

func TestSpaceBindingBackfillTrustGate(t *testing.T) {
	manifest := &extension.Manifest{Contributes: map[string]json.RawMessage{
		"track_kinds": json.RawMessage(`[{"id":"space","title":"Space","config":{"schema":1}}]`),
	}}
	at := time.Unix(1_700_000_000, 0)
	good := &extension.Extension{
		Record: extension.Record{
			ID: spacesMigrationID, Enabled: true, InstalledAt: at,
			Granted: extension.Permissions{Hub: []string{extension.ScopeSpaces}},
		},
		Manifest: manifest,
	}
	if !spaceBindingBackfillAllowed(good, extension.OfficialSigned()) {
		t.Fatal("a verified official installation was refused")
	}
	for _, tc := range []struct {
		name       string
		provenance extension.VerifiedProvenance
		mutate     func(*extension.Extension)
	}{
		{"unsigned local package", extension.Unsigned(), nil},
		{"third-party market", extension.ThirdPartySigned(), nil},
		{"disabled", extension.OfficialSigned(), func(p *extension.Extension) { p.Record.Enabled = false }},
		{"runtime problem", extension.OfficialSigned(), func(p *extension.Extension) { p.Problem = "stopped" }},
		{"missing installation generation", extension.OfficialSigned(), func(p *extension.Extension) { p.Record.InstalledAt = time.Time{} }},
		{"spaces grant revoked", extension.OfficialSigned(), func(p *extension.Extension) { p.Record.Granted.Hub = nil }},
		{"space kind removed", extension.OfficialSigned(), func(p *extension.Extension) {
			p.Manifest = &extension.Manifest{Contributes: map[string]json.RawMessage{}}
		}},
		{"same-name other identity", extension.OfficialSigned(), func(p *extension.Extension) { p.Record.ID = "space-conversations-lookalike" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := *good
			p.Record = good.Record
			if tc.mutate != nil {
				tc.mutate(&p)
			}
			if spaceBindingBackfillAllowed(&p, tc.provenance) {
				t.Fatal("untrusted installation was allowed to claim legacy spaces")
			}
		})
	}
}
