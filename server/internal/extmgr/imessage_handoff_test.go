package extmgr

// The official imessage package taking over the built-in Messages extension (#16271, slice T16271-8), mirroring the
// volc / voice hand-off suites (builtin_market_upgrade_test.go, voice_handoff_test.go, module_dormant_test.go) on
// top of T16271-4's package fixture (imessage_provider_fixture_test.go) and imessage_test.go's fake Mac node.
//
// It proves the cutover is opened exactly as for volc and voice:
//   (a) the built-in row with a picked Mac, enabled and Hand to Persona off is offered the official package; the
//       preview lists the added node and hub permissions; confirming carries the same id, Mac, switch, installed_at,
//       imessage.ai and the migration marker into one package connector, and reportModules carries imessage on;
//   (b) a package without the imessage shape (no node program, another machines field, a linux build, node http, an
//       extra configuration property or a non-RPC/deno runtime) is never offered;
//   (c) the upgrade is withheld while the built-in reads manager.json's imessage.machine with no Mac in its own
//       config, because the package could not carry that Mac;
//   (d) rollback restores the built-in row, its config and the built-in connector for the same Mac;
//   (e) a restart keeps the installed successor and the yielded built-in, so rollback still works;
//   (f) on a build without the module the dormant built-in row is adopted by the official package with its config,
//       and a local upload over the orphan is refused with the identity error;
//   (g) the modules row switching imessage off holds the installed row dormant (no listing, no flag, 404 on the
//       routes) and switching it back on restores the row and the module flag;
//   (h) the module.imessage flag follows the registry row: the provider disabled, or its connectors/imessage
//       contribution switched off, reports imessage off.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connector/proc"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/imessagewire"
	"github.com/nwverse/persona/server/internal/moduleswitch"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/subscriptions"
)

// imessageCutoverHub is an imessageMarketHub with the fake darwin Mac "mac" answering the connector protocol, and an
// optional manager.json imessage.machine set BEFORE the connectors start (so migrateIMessage and the manager.json
// fallback see it, as in production).
func imessageCutoverHub(t *testing.T, managerMachine string) (*Manager, string) {
	t.Helper()
	h := newTestManager(t)
	h.store = &marketTestStore{extensionStore: newExtensionStore()}
	if managerMachine != "" {
		h.cfg.IMessage = &imessagewire.Config{Machine: managerMachine}
	}
	_, _ = imessageNode(t, h, imessageConnectorAnswer)
	startTestExtensions(t, h)
	return h, deviceToken("dev_phone", roleFull)
}

// setUpBuiltinIMessageRow saves the built-in imessage row's machines config and switches it on, as the Settings page
// does once the Mac is known.
func setUpBuiltinIMessageRow(t *testing.T, h *Manager, machines []string, enabled bool) {
	t.Helper()
	ctx := context.Background()
	reg := h.extensions.reg
	p := reg.Snapshot(imessageExtensionID)
	if p == nil || p.Record.Source != extension.SourceBuiltin {
		t.Fatalf("the built-in imessage row is absent on this build: %+v", p)
	}
	raw, err := json.Marshal(map[string]any{"machines": machines})
	if err != nil {
		t.Fatal(err)
	}
	_, revision := reg.ConfigSnapshot(p)
	if _, err := reg.SaveConfig(ctx, imessageExtensionID, raw, "test", false, revision); err != nil {
		t.Fatalf("save built-in imessage config: %v", err)
	}
	if enabled {
		if err := reg.SetEnabled(ctx, imessageExtensionID, true, "test"); err != nil {
			t.Fatalf("enable built-in imessage row: %v", err)
		}
	}
}

// imessagePackageDirExiting writes the good imessage package manifest with a bin/imessage that exits at once. The
// catalog install operation's start step then reaches a terminal state (the dummy program is not a real plugin); the
// hand-off/adoption row assertions do not need a running reader. The long-lived sleep fixture (imessagePackageDir)
// is used where the connector registration itself is driven directly.
func imessagePackageDirExiting(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "imessage"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(imessageLike(version))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, extension.ManifestFile), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// stageOfficialIMessageMarket puts dir in the test's official market and answers the market's id, mirroring
// stageOfficialVoice but for the imessage package and its tarball name.
func stageOfficialIMessageMarket(t *testing.T, h *Manager, phone, dir string) string {
	t.Helper()
	pkg := tarDir(t, dir)
	key := newMarketKey(t)
	useOfficialMarket(t, "github:example/plugins", key.text)
	ix, err := json.Marshal(map[string]any{"market_version": 1, "name": "Official",
		"extensions": []any{marketEntry(t, dir, "release:v1/imessage.tar.gz", pkg)}})
	if err != nil {
		t.Fatal(err)
	}
	gh := &fakeGitHub{release: "v1", files: map[string][]byte{extension.IndexFile: key.sign(ix)},
		assets: map[string][]byte{"imessage.tar.gz": pkg}}
	srv := httptest.NewTLSServer(gh)
	t.Cleanup(srv.Close)
	gh.storage = srv.URL
	h.extensions.markets.client, h.extensions.markets.githubAPI = srv.Client(), srv.URL
	markets := marketList(t, h, phone)
	if len(markets) != 1 {
		t.Fatalf("markets: %+v", markets)
	}
	waitMarketsRead(t, h)
	return markets[0]["id"].(string)
}

// handoffIMessage confirms the catalog preview as the built-in imessage's upgrade and waits for the operation to settle.
func handoffIMessage(t *testing.T, h *Manager, phone, mid string) {
	t.Helper()
	mux := h.routes()
	code, preview := call(t, mux, "POST", "/api/v1/extensions/-/catalog/preview", phone,
		fmt.Sprintf(`{"market":%q,"extension":"imessage"}`, mid))
	if code != 200 || preview["upgrade"] != true {
		t.Fatalf("imessage handoff preview %d %+v", code, preview)
	}
	spec := fmt.Sprintf(`{"preview_id":%q,"permissions_digest":%q}`, preview["preview_id"], preview["permissions_digest"])
	code, out := call(t, mux, "POST", "/api/v1/extensions/imessage/-/upgrade", phone, spec)
	if code != 200 {
		t.Fatalf("imessage handoff upgrade %d %+v", code, out)
	}
	if opID, _ := out["operation_id"].(string); opID != "" {
		waitOp(t, h, opID, opSucceeded, opFailed)
	}
}

// imessageCatalogItem is the catalog's single imessage entry.
func imessageCatalogItem(t *testing.T, h *Manager, phone string) map[string]any {
	t.Helper()
	code, out := call(t, h.routes(), "GET", "/api/v1/extensions/-/catalog", phone, "")
	if code != 200 {
		t.Fatalf("catalog %d %+v", code, out)
	}
	entries, _ := out["extensions"].([]any)
	for _, e := range entries {
		item, _ := e.(map[string]any)
		if item["id"] == imessagewire.ID || item["extension"] == imessagewire.ID {
			return item
		}
	}
	t.Fatalf("no imessage catalog entry in %+v", entries)
	return nil
}

// storedIMessageRow is the store's imessage row, copied so later writes cannot alias it.
func storedIMessageRow(t *testing.T, h *Manager) extension.Record {
	t.Helper()
	s := h.store.(*marketTestStore)
	s.mu.Lock()
	row, ok := s.rows[imessageExtensionID]
	s.mu.Unlock()
	if !ok {
		t.Fatal("no imessage row in the store")
	}
	raw, _ := json.Marshal(row)
	var copied extension.Record
	_ = json.Unmarshal(raw, &copied)
	return copied
}

// Both sources run the same connector. Its host-assigned identity
// distinguishes the installation, even while a replacement is staged.
func imessageOneConnectorIs(h *Manager, installed bool) bool {
	cs := imessageConnectors(h)
	if len(cs) != 1 {
		return false
	}
	c, ok := cs[0].(*proc.Conn)
	if !ok {
		return false
	}
	identity, ok := c.ExtensionIdentity()
	want := extension.SourceBuiltin
	if installed {
		want = extension.SourceInstalled
	}
	return ok && identity.Extension == imessagewire.ID && identity.Source == want
}

// handoffIMessageToOfficial runs case (a)'s flow without the preview assertions and waits for the exactly-one package
// connector; it returns the built-in row's record as it was just before the upgrade.
func handoffIMessageToOfficial(t *testing.T, ai bool) (*Manager, string, extension.Record) {
	t.Helper()
	needsIMessageModule(t)
	h, phone := imessageCutoverHub(t, "")
	setUpBuiltinIMessageRow(t, h, []string{"mac"}, true)
	if code, out := imessagePutAI(t, h, ai); code != 200 {
		t.Fatalf("set Hand to Persona %v: %d %+v", ai, code, out)
	}
	before := h.extensions.reg.SnapshotExact(imessageExtensionID).Record
	mid := stageOfficialIMessageMarket(t, h, phone, imessagePackageDir(t, imessageTestVersion))
	handoffIMessage(t, h, phone, mid)
	waitLong(t, "the package's single imessage connector", func() bool {
		return imessageOneConnectorIs(h, true)
	})
	return h, phone, before
}

// (a) The built-in Messages extension hands off to the official package through the real catalog preview/upgrade.
func TestIMessageBuiltinMarketHandoff(t *testing.T) {
	needsIMessageModule(t)
	ctx := context.Background()
	h, phone := imessageCutoverHub(t, "")
	reg := h.extensions.reg
	if !reg.CanHandoffBuiltin(imessageExtensionID) {
		t.Fatal("the built-in imessage extension was not registered for hand-off")
	}
	setUpBuiltinIMessageRow(t, h, []string{"mac"}, true)
	if !imessageOneConnectorIs(h, false) {
		t.Fatal("the configured built-in row must register the built-in connector as the one imessage connector")
	}
	// Hand to Persona is off before the hand-off; the stored truth must survive the row swap.
	if code, out := imessagePutAI(t, h, false); code != 200 {
		t.Fatalf("PUT imessage settings ai=false: %d %+v", code, out)
	}
	var aiBefore bool
	if ok, err := h.store.Setting(ctx, imessageAIKey, &aiBefore); err != nil || !ok || aiBefore {
		t.Fatalf("imessage.ai before the hand-off: ok=%v err=%v value=%v", ok, err, aiBefore)
	}
	var migratedBefore bool
	migratedOKBefore, _ := h.store.Setting(ctx, imessageMigratedKey, &migratedBefore)
	before := reg.SnapshotExact(imessageExtensionID).Record

	mid := stageOfficialIMessageMarket(t, h, phone, imessagePackageDir(t, imessageTestVersion))
	item := imessageCatalogItem(t, h, phone)
	if item["upgradable"] != true || item["installed_source"] != extension.SourceBuiltin {
		t.Fatalf("the official package is not the built-in's upgrade: %+v", item)
	}

	code, preview := call(t, h.routes(), "POST", "/api/v1/extensions/-/catalog/preview", phone,
		fmt.Sprintf(`{"market":%q,"extension":"imessage"}`, mid))
	if code != 200 || preview["upgrade"] != true {
		t.Fatalf("handoff preview %d %+v", code, preview)
	}
	// The consent is one added set: the darwin program on picked computers, file and macOS privacy rows, and the
	// machines.read hub scope (the scope itself is recorded in the granted digest, not in the localized line text).
	permJSON, _ := json.Marshal(preview["added_permissions"])
	permText := string(permJSON)
	for _, key := range []string{"node_runs_code", "node_files", "node_macos_privacy", `"key":"hub"`} {
		if !strings.Contains(permText, key) {
			t.Fatalf("the preview's added permissions %s do not include %s", permText, key)
		}
	}

	spec := fmt.Sprintf(`{"preview_id":%q,"permissions_digest":%q}`, preview["preview_id"], preview["permissions_digest"])
	code, out := call(t, h.routes(), "POST", "/api/v1/extensions/imessage/-/upgrade", phone, spec)
	if code != 200 {
		t.Fatalf("handoff upgrade %d %+v", code, out)
	}
	if opID, _ := out["operation_id"].(string); opID != "" {
		waitOp(t, h, opID, opSucceeded, opFailed)
	}
	waitLong(t, "the package's single imessage connector", func() bool {
		return imessageOneConnectorIs(h, true)
	})

	cur := reg.SnapshotExact(imessageExtensionID)
	if cur == nil || cur.Record.Source != extension.SourceInstalled || !cur.Record.VerifiedBuiltinPredecessor() ||
		!cur.Record.Enabled {
		t.Fatalf("after the hand-off the row is %+v", cur)
	}
	if !cur.Record.InstalledAt.Equal(before.InstalledAt) {
		t.Fatalf("installed_at moved: after %v, before %v", cur.Record.InstalledAt, before.InstalledAt)
	}
	if !sameValue(reg.SavedConfig(cur), before.Config) {
		t.Fatalf("the Mac config did not carry: after %s, before %s", reg.SavedConfig(cur), before.Config)
	}
	var cfg struct {
		Machines []string `json:"machines"`
	}
	if err := json.Unmarshal(cur.Record.Config, &cfg); err != nil || len(cfg.Machines) != 1 || cfg.Machines[0] != "mac" {
		t.Fatalf("carried machines config %s", cur.Record.Config)
	}
	if !slices.Contains(cur.Record.Granted.Hub, extwire.ScopeMachinesRead) {
		t.Fatalf("the machines.read grant did not carry into the row: %+v", cur.Record.Granted)
	}
	var aiAfter bool
	if ok, err := h.store.Setting(ctx, imessageAIKey, &aiAfter); err != nil || !ok || aiAfter {
		t.Fatalf("imessage.ai changed by the hand-off: ok=%v err=%v value=%v", ok, err, aiAfter)
	}
	var migratedAfter bool
	migratedOKAfter, _ := h.store.Setting(ctx, imessageMigratedKey, &migratedAfter)
	if migratedOKAfter != migratedOKBefore || migratedAfter != migratedBefore {
		t.Fatalf("the migration marker changed by the hand-off: before ok=%v value=%v; after ok=%v value=%v",
			migratedOKBefore, migratedBefore, migratedOKAfter, migratedAfter)
	}
	c := requireOneIMessage(t, h)
	if _, isProc := c.(*proc.Conn); !isProc {
		t.Fatalf("the one imessage connector is %T, want the package's *proc.Conn", c)
	}
	if !imessageOneConnectorIs(h, true) {
		t.Fatal("package did not own the only connector")
	}
	if fromExtension(imessagewire.ID) {
		t.Fatal("the approved provider's connector must be admitted like the built-in (no extension triage)")
	}
	if got := h.reportModules(); !slices.Contains(got, extwire.ModuleProvider{ID: "imessage", On: true}) {
		t.Fatalf("reportModules after the hand-off %+v, want imessage on", got)
	}
}

// (b) The shape predicate is a pure per-id gate: the good fixture passes and every listed malformed shape fails;
// every other id keeps the historical HTTP-runtime rule.
func TestIMessageHandoffShape(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*extension.Manifest)
		want   bool
	}{
		{"the official imessage shape", nil, true},
		{"no node program", func(m *extension.Manifest) { m.Node = nil }, false},
		{"node machines field named computers", func(m *extension.Manifest) { m.Node.Machines = "computers" }, false},
		{"a linux node build", func(m *extension.Manifest) { m.Node.Command.ByPlatform["linux-amd64"] = "bin/imessage" }, false},
		{"node http", func(m *extension.Manifest) { m.Node.HTTP = true }, false},
		{"node agent runtimes", func(m *extension.Manifest) { m.Node.Permissions.AgentRuntimes = true }, false},
		{"an extra configuration property", func(m *extension.Manifest) {
			m.Configuration = json.RawMessage(`{"type":"object","properties":{` +
				`"machines":{"type":"array","items":{"type":"string"}},"extra":{"type":"string"}}}`)
		}, false},
		{"a non-RPC hub runtime", func(m *extension.Manifest) { m.Runtime.RPC = "none" }, false},
		{"a deno hub runtime", func(m *extension.Manifest) { m.Runtime.Mode = extension.RuntimeDeno }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := imessageLike(imessageTestVersion)
			if tc.mutate != nil {
				tc.mutate(m)
			}
			if got := builtinHandoffShape(imessagewire.ID, m); got != tc.want {
				t.Fatalf("builtinHandoffShape(imessage) = %v, want %v", got, tc.want)
			}
		})
	}
	voiceHTTP := &extension.Manifest{Runtime: &extension.Runtime{Command: extension.Command{Path: "bin/voice"}, HTTP: true}}
	if !builtinHandoffShape(voiceExtensionID, voiceHTTP) {
		t.Fatal("the default rule must still accept an HTTP runtime for voice/volc")
	}
	voiceRPC := &extension.Manifest{Runtime: &extension.Runtime{Command: extension.Command{Path: "bin/voice"}}}
	if builtinHandoffShape(voiceExtensionID, voiceRPC) {
		t.Fatal("the default rule must still reject a non-HTTP runtime for voice/volc")
	}
}

// (b) Through the real offer decision, the good staged package is upgradable and each malformed parsed manifest is
// rejected even though it comes from the official market.
func TestIMessageHandoffShapeGateDecision(t *testing.T) {
	needsIMessageModule(t)
	h, phone := imessageCutoverHub(t, "")
	setUpBuiltinIMessageRow(t, h, []string{"mac"}, true)
	mid := stageOfficialIMessageMarket(t, h, phone, imessagePackageDir(t, imessageTestVersion))
	rec, entry, err := h.marketEntry(mid, imessagewire.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !h.builtinMarketUpgrade(rec, entry) {
		t.Fatal("the good-shaped official package must be offered as the built-in's upgrade")
	}
	bad := []struct {
		name   string
		mutate func(*extension.Manifest)
	}{
		{"no node program", func(m *extension.Manifest) { m.Node = nil }},
		{"node machines field named computers", func(m *extension.Manifest) { m.Node.Machines = "computers" }},
		{"a linux node build", func(m *extension.Manifest) { m.Node.Command.ByPlatform["linux-amd64"] = "bin/imessage" }},
		{"node http", func(m *extension.Manifest) { m.Node.HTTP = true }},
		{"an extra configuration property", func(m *extension.Manifest) {
			m.Configuration = json.RawMessage(`{"type":"object","properties":{` +
				`"machines":{"type":"array","items":{"type":"string"}},"extra":{"type":"string"}}}`)
		}},
		{"a non-RPC runtime", func(m *extension.Manifest) { m.Runtime.RPC = "none" }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			partial := *entry
			partial.Parsed = imessageLike(imessageTestVersion)
			tc.mutate(partial.Parsed)
			if h.builtinMarketUpgrade(rec, &partial) {
				t.Fatalf("a package with %s is offered as the imessage upgrade", tc.name)
			}
		})
	}
}

// (c) While the built-in reads manager.json's imessage.machine and its own row has no picked Mac (the migration could
// not move that name), the official package is not offered: it has no manager.json fallback to carry the Mac from.
func TestIMessageHandoffNotOfferedWithManagerJSONMachine(t *testing.T) {
	needsIMessageModule(t)
	h, phone := imessageCutoverHub(t, "legacy-living-room-mac")
	old := h.extensions.reg.SnapshotExact(imessageExtensionID)
	if old == nil || old.Record.Source != extension.SourceBuiltin {
		t.Fatalf("the built-in imessage row is absent: %+v", old)
	}
	if !h.imessageStaysBuiltin(old) {
		t.Fatal("the manager.json-only Mac must keep the built-in from handing off")
	}
	mid := stageOfficialIMessageMarket(t, h, phone, imessagePackageDir(t, imessageTestVersion))
	rec, entry, err := h.marketEntry(mid, imessagewire.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.builtinMarketUpgrade(rec, entry) {
		t.Fatal("the upgrade decision is true with a manager.json-only Mac")
	}
	if item := imessageCatalogItem(t, h, phone); item["upgradable"] == true {
		t.Fatalf("the catalog offers the package over the manager.json Mac: %+v", item)
	}
	code, preview := call(t, h.routes(), "POST", "/api/v1/extensions/-/catalog/preview", phone,
		fmt.Sprintf(`{"market":%q,"extension":"imessage"}`, mid))
	if code == 200 && preview["upgrade"] == true {
		t.Fatalf("the preview treats the package as an upgrade: %+v", preview)
	}
}

// TestIMessageStaysBuiltinFollowsEffectiveMachine pins the hand-off decision to the same effective-Mac resolution as
// imessageMachine. The row's own Mac is the reader's Mac only while enabled; manager.json is a temporary fallback for
// the untouched shell, never for a saved owner-off row. The official package has no manager.json fallback to carry.
func TestIMessageStaysBuiltinFollowsEffectiveMachine(t *testing.T) {
	row := func(enabled bool, machines ...string) *extension.Extension {
		raw, err := json.Marshal(map[string]any{"machines": machines})
		if err != nil {
			t.Fatal(err)
		}
		return &extension.Extension{Record: extension.Record{
			ID: imessagewire.ID, Source: extension.SourceBuiltin, Enabled: enabled, Config: raw,
		}}
	}
	explicitOff := func(machines ...string) *extension.Extension {
		p := row(false, machines...)
		p.Record.UpdatedAt = time.Now()
		return p
	}
	cases := []struct {
		name string
		cfg  *Config
		old  *extension.Extension
		want bool
	}{
		{"enabled row with a picked Mac owns its reader", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}}, row(true, "mac"), false},
		{"enabled row without a Mac falls back to manager.json", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}}, row(true), true},
		{"untouched disabled shell with a saved Mac still uses manager.json until migration", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}}, row(false, "mac"), true},
		{"untouched disabled shell without a Mac uses manager.json until migration", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}}, row(false), true},
		{"explicit off with a saved Mac never falls back", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}}, explicitOff("mac"), false},
		{"explicit off without a Mac never falls back", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}}, explicitOff(), false},
		{"no manager.json: the package carries the saved row Mac", &Config{}, row(false, "mac"), false},
		{"no manager.json and no row Mac: nothing manager.json to lose", &Config{}, row(true), false},
		{"a verified installed successor is past this choice", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}},
			&extension.Extension{Record: extension.Record{ID: imessagewire.ID, Source: extension.SourceInstalled, Enabled: true, Config: mustIMessageMachinesJSON(t, "mac")}}, false},
		{"another extension id is not the imessage built-in", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}},
			&extension.Extension{Record: extension.Record{ID: voiceExtensionID, Source: extension.SourceBuiltin, Enabled: false, Config: mustIMessageMachinesJSON(t, "mac")}}, false},
		{"a nil row never stays", &Config{IMessage: &imessagewire.Config{Machine: "legacy"}}, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &Manager{cfg: tc.cfg}
			if got := h.imessageStaysBuiltin(tc.old); got != tc.want {
				t.Fatalf("imessageStaysBuiltin = %v, want %v", got, tc.want)
			}
		})
	}
}

// mustIMessageMachinesJSON marshals a {"machines":[...]} config for the predicate table.
func mustIMessageMachinesJSON(t *testing.T, machines ...string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"machines": machines})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestIMessageExplicitOffDoesNotKeepLegacyReaderForHandoff is the fail-closed successor to the old manager.json
// data-safety case. Saving the Mac and switching the built-in row off is an owner decision; manager.json must not
// revive that reader even before the migration marker is written. With no legacy reader left to preserve, the
// hand-off decision no longer withholds the package.
func TestIMessageExplicitOffDoesNotKeepLegacyReaderForHandoff(t *testing.T) {
	needsIMessageModule(t)
	const managerMachine = "legacy-manager-mac"
	h, phone := imessageCutoverHub(t, managerMachine)
	ctx := context.Background()
	reg := h.extensions.reg
	old := reg.SnapshotExact(imessageExtensionID)
	if old == nil || old.Record.Source != extension.SourceBuiltin {
		t.Fatalf("the built-in imessage row is absent on this build: %+v", old)
	}
	raw, err := json.Marshal(map[string]any{"machines": []string{"mac"}})
	if err != nil {
		t.Fatal(err)
	}
	_, revision := reg.ConfigSnapshot(old)
	if _, err := reg.SaveConfig(ctx, imessageExtensionID, raw, "test", false, revision); err != nil {
		t.Fatalf("save built-in imessage config: %v", err)
	}
	if err := reg.SetEnabled(ctx, imessageExtensionID, false, "test"); err != nil {
		t.Fatalf("disable built-in imessage row: %v", err)
	}
	now := reg.SnapshotExact(imessageExtensionID)
	if now.Record.Enabled || now.Record.UpdatedAt.IsZero() {
		t.Fatalf("precondition: an explicitly disabled saved row: %+v", now.Record)
	}
	if machine := imessageRowPickedMac(now); machine != "mac" {
		t.Fatalf("precondition: saved machine must be mac, got %q", machine)
	}
	if got := h.imessageMachine(now); got != "" {
		t.Fatalf("imessageMachine() = %q, want no reader for the explicit off row", got)
	}
	if h.imessageStaysBuiltin(now) {
		t.Fatal("an explicit off row must not claim a manager.json reader to preserve")
	}
	if reader := h.imessageSurface(); reader != nil {
		t.Fatalf("the explicit off row still serves Messages: %+v", reader)
	}

	mid := stageOfficialIMessageMarket(t, h, phone, imessagePackageDir(t, imessageTestVersion))
	rec, entry, err := h.marketEntry(mid, imessagewire.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !h.builtinMarketUpgrade(rec, entry) {
		t.Fatal("the upgrade decision still preserves a manager.json reader that the owner switched off")
	}
}

// (d) Rollback from the official package returns the built-in row with the same config and switch and restores the
// built-in connector for the picked Mac as the one connector.
func TestIMessageHandoffRollback(t *testing.T) {
	h, phone, before := handoffIMessageToOfficial(t, false)
	reg := h.extensions.reg
	if cur := reg.SnapshotExact(imessageExtensionID); cur == nil || cur.Record.Source != extension.SourceInstalled {
		t.Fatalf("precondition: the package owns the row: %+v", cur)
	}
	if row := capabilityExtensionAt(t, h, imessageExtensionID); row.Origin != "installed_extension" ||
		row.Provider.Module != "imessage" || !row.Provider.Official || row.ReadOnly {
		t.Fatalf("the catalog lost the official Messages owner: %+v", row)
	}
	code, out := call(t, h.routes(), "POST", "/api/v1/extensions/imessage/-/rollback", phone, `{}`)
	if code != 200 {
		t.Fatalf("rollback %d %+v", code, out)
	}
	waitLong(t, "the restored built-in connector", func() bool {
		return imessageOneConnectorIs(h, false)
	})
	back := reg.SnapshotExact(imessageExtensionID)
	if back == nil || back.Record.Source != extension.SourceBuiltin {
		t.Fatalf("the rolled-back row is %+v", back)
	}
	if !sameValue(reg.SavedConfig(back), before.Config) {
		t.Fatalf("rollback config %s does not match the pre-handoff %s", reg.SavedConfig(back), before.Config)
	}
	if !back.Record.Enabled {
		t.Fatal("rollback must keep the owner's enabled switch")
	}
	if !reg.CanHandoffBuiltin(imessageExtensionID) {
		t.Fatal("the restored built-in must be hand-off eligible again")
	}
	if row := capabilityExtensionAt(t, h, imessageExtensionID); row.Origin != "builtin_extension" ||
		row.Provider.Module != "imessage" || row.Provider.Official {
		t.Fatalf("the catalog lost the restored Messages owner: %+v", row)
	}
	if r := h.imessageSurface(); r == nil || r.Machine() != "mac" {
		t.Fatalf("the restored built-in connector machine = %v, want mac", r)
	}
}

// (e) A restart keeps the installed successor as the current row and re-registers the yielded built-in, so the
// rollback path still returns to the built-in with the same Mac config.
func TestIMessageSuccessorKeepsYieldedBuiltinAfterRestart(t *testing.T) {
	h, phone, before := handoffIMessageToOfficial(t, false)
	// A real manager restart rebuilds the in-memory connector registry; the shared restartExtensions helper keeps
	// it for the volc/voice hand-offs (whose contributions are not a generic connectors point). Reset it so the
	// rebuilt attach registers the package connector once instead of finding the previous generation's conn.
	h.connectors = connector.NewRegistry(nil)
	reg := restartExtensions(h)
	reloadMarkets(h)
	reloaded := reg.SnapshotExact(imessageExtensionID)
	if reloaded == nil || reloaded.Record.Source != extension.SourceInstalled || !reloaded.Record.VerifiedBuiltinPredecessor() {
		t.Fatalf("the successor did not survive the restart: %+v", reloaded)
	}
	if !sameValue(reg.SavedConfig(reloaded), before.Config) {
		t.Fatalf("the successor config changed across restart: %s vs %s", reg.SavedConfig(reloaded), before.Config)
	}
	code, out := call(t, h.routes(), "POST", "/api/v1/extensions/imessage/-/rollback", phone, `{}`)
	if code != 200 {
		t.Fatalf("rollback after restart %d %+v", code, out)
	}
	waitLong(t, "the built-in connector after the post-restart rollback", func() bool {
		return imessageOneConnectorIs(h, false)
	})
	back := reg.SnapshotExact(imessageExtensionID)
	if back == nil || back.Record.Source != extension.SourceBuiltin || !sameValue(reg.SavedConfig(back), before.Config) {
		t.Fatalf("post-restart rollback did not restore the built-in with its config: %+v", back)
	}
}

func savedIMessageBuiltin() extension.Record {
	orphanManifest := `{"manifest_version":1,"id":"imessage","name":"信息（iMessage）","version":"1.2.3",` +
		`"contributes":{"connectors":[{"id":"imessage","name":"信息","capabilities":["status","tools","events","inbox","archive","machines"],"kinds":["dm","group"]}]},` +
		`"configuration":` + string(imessageConfigSchema()) + `,"node":{"command":"builtin","machines":"machines"}}`
	at := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	orphanConfig := json.RawMessage(`{"machines":["mac"]}`)
	return extension.Record{
		ID: imessageExtensionID, Source: extension.SourceBuiltin, Version: "1.2.3", Manifest: json.RawMessage(orphanManifest),
		Config: orphanConfig, Enabled: true, InstalledAt: at, UpdatedAt: at,
	}
}

// Run the production Manager over stdio under the real manifest. The synthetic
// Darwin node records the launch and answers reader calls over the RPC pipe.
func standardIMessagePackage(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../extensions/imessage/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := extension.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, command := range []extension.Command{m.Runtime.Command, m.Node.Command} {
		for _, path := range command.ByPlatform {
			file := filepath.Join(dir, path)
			if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
				t.Fatal(err)
			}
			launcher := fmt.Sprintf("#!/bin/sh\nPERSONA_TEST_PLUGIN=imessage exec %q \"$@\"\n", self)
			if err := os.WriteFile(file, []byte(launcher), 0755); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(dir, extension.ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestIMessageSameSourcePostgres(t *testing.T) {
	for _, keep := range []bool{true, false} {
		t.Run(fmt.Sprintf("keep=%t", keep), func(t *testing.T) {
			ctx := t.Context()
			store := isolatedExtensionStore(t)
			before := savedIMessageBuiltin()
			if err := store.PutExtension(ctx, before); err != nil {
				t.Fatal(err)
			}
			subs := subscriptions.NewDBStore(store)
			sub := subscriptions.Subscription{ID: "messages", Connector: before.ID, Source: "read", ToKB: true, Revision: 1,
				CreatedAt: before.InstalledAt, UpdatedAt: before.UpdatedAt}
			if err := subs.CreateSubscription(ctx, sub); err != nil {
				t.Fatal(err)
			}
			sub.Continuation = &subscriptions.Continuation{Cursor: "17", Pages: 1}
			item := subscriptions.Item{UID: "17", Thread: "imessage-0123456789ab", Body: "saved message"}
			if _, err := subs.CommitRun(ctx, subscriptions.RunCommit{Sub: sub, Revision: sub.Revision, Items: []subscriptions.Item{item}, Now: before.UpdatedAt}); err != nil {
				t.Fatal(err)
			}
			manager := newTestManager(t)
			manager.store, manager.opts.Store = store, store
			hub := hubOf(manager)
			hub.mu.Lock()
			hub.app = func(method string, _ json.RawMessage) (any, error) {
				if method == extwire.HubMachinesStatus {
					return map[string]any{"machine_id": "mac", "exists": true, "name": "Saved Mac"}, nil
				}
				return struct{}{}, nil
			}
			hub.mu.Unlock()
			mac, calls := extensionNodeMachineServing(t, manager, "mac", "darwin", "arm64", imessageHistoryAnswer, false)
			setBuiltinHandoffs(mac, before.ID)
			mac.mu.Lock()
			mac.info.BuiltinPrograms = []string{before.ID}
			mac.mu.Unlock()
			assistant := withAssistant(manager)
			var cursors []string
			timestamp := time.Now().UTC().Format(time.RFC3339)
			entered, release := make(chan struct{}), make(chan struct{})
			other, _ := extensionNodeMachineServing(t, manager, "other", "darwin", "arm64", func(method string, raw json.RawMessage) (any, error) {
				switch method {
				case imessagewire.MethodSearch:
					close(entered)
					select {
					case <-release:
						return json.RawMessage(`{"messages":[]}`), nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				case imessagewire.MethodChats:
					return json.RawMessage(fmt.Sprintf(`{"chats":[{"id":"imessage-abcdef012345","last":%q,"name":"Fixture"}]}`, timestamp)), nil
				case imessagewire.MethodChanges:
				default:
					return imessageConnectorAnswer(method, raw)
				}
				var request struct{ Cursor string }
				if err := json.Unmarshal(raw, &request); err != nil {
					return nil, err
				}
				cursors = append(cursors, request.Cursor)
				return json.RawMessage(`{"next":"3","batches":[]}`), nil
			}, false)
			setBuiltinHandoffs(other, before.ID)
			startTestExtensions(t, manager)
			t.Cleanup(manager.stopIMessageProviderForShutdown)
			reg := manager.extensions.reg
			phone := deviceToken("dev_phone", roleFull)
			mid := stageOfficialIMessageMarket(t, manager, phone, standardIMessagePackage(t))
			record, entry, err := manager.marketEntry(mid, before.ID)
			if err != nil {
				t.Fatal(err)
			}
			market, err := manager.market(record)
			if err != nil {
				t.Fatal(err)
			}
			install := func() {
				t.Helper()
				upgrade := ""
				if reg.CanHandoffBuiltin(before.ID) {
					upgrade = before.ID
				}
				preview, err := reg.PreviewMarket(ctx, market, mid, entry, upgrade)
				if err != nil {
					t.Fatal(err)
				}
				if upgrade == "" {
					_, err = reg.InstallPlan(ctx, preview.ID, preview.Digest, nil, "test")
				} else {
					_, err = reg.UpgradePlan(ctx, upgrade, preview.ID, preview.Digest, nil, "test")
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := reg.Preview(ctx, "dir:"+standardIMessagePackage(t), ""); err == nil || !strings.Contains(err.Error(), extension.TriageRulesField) {
				t.Fatalf("unsigned local copy passed the official admission gate: %v", err)
			}
			readPage := func(machine, cursor string) assistantwire.ChangesResult {
				t.Helper()
				waitConnectorOK(t, manager, before.ID)
				c := manager.connectors.Get(before.ID)
				if st := connector.StatusOf(ctx, c); c.ID() != sub.Connector || machine == "mac" && !reg.CanHandoffBuiltin(before.ID) && st.Account != "Saved Mac" {
					t.Fatalf("lost account: %s %+v", c.ID(), st)
				}
				params := json.RawMessage(fmt.Sprintf(`{"id":"imessage","cursor":%q,"fence_version":1}`, cursor))
				raw, handled, err := manager.AppCall(ctx, assistantwire.AppCall{AppID: assistantwire.AppConnectors, Method: assistantwire.ConnectorsChanges, Params: params})
				var page assistantwire.ChangesResult
				if err != nil || !handled || json.Unmarshal(raw, &page) != nil || page.Next == "" || page.Generation == "" {
					t.Fatalf("reader did not resume at the saved cursor: %s %v", raw, err)
				}
				return page
			}
			if reg.CanHandoffBuiltin(before.ID) {
				// Exercise the historical row through the real embedded RPC
				// program both before takeover and after a persisted rollback.
				checkBuiltin := func() {
					t.Helper()
					if !imessageOneConnectorIs(manager, false) || readPage("mac", "17").Next != sub.Continuation.Cursor {
						t.Fatal("expected one embedded program on the saved cursor")
					}
				}
				checkBuiltin()
				install()
				if !imessageOneConnectorIs(manager, true) {
					t.Fatal("the signed package did not take the connector slot")
				}
				if _, err := reg.Rollback(ctx, before.ID, "test"); err != nil {
					t.Fatal(err)
				}
				checkBuiltin()
			}
			install()
			row := manager.imessageRow()
			if row == nil || !row.Record.VerifiedBuiltinPredecessor() || !row.Record.InstalledAt.Equal(before.InstalledAt) ||
				!sameValue(row.Record.Config, before.Config) || !manager.imessageContentHanded() || !imessageOneConnectorIs(manager, true) {
				t.Fatalf("reader did not inherit its slot: %+v", row)
			}
			if err := manager.syncExtensionNodes(ctx, mac); err != nil {
				t.Fatal(err)
			}
			var started bool
			for _, call := range calls() {
				if call.Method != "plugin.node.start" || call.Params["id"] != before.ID {
					continue
				}
				var start proto.PluginNodeStart
				var init extension.InitializeParams
				if json.Unmarshal(must(json.Marshal(call.Params)), &start) != nil || json.Unmarshal(start.Init, &init) != nil ||
					start.Version != row.Record.Version || init.Extension.ID != row.Record.ID || init.Extension.Version != row.Record.Version ||
					!sameValue(init.Config, before.Config) || len(init.Secrets) != 0 || !localReaderPermissions(row.Full) {
					t.Fatal("Node received a different reader, selection or authorization")
				}
				started = true
			}
			if !started {
				t.Fatal("no reader started on the selected Mac")
			}
			first := readPage("mac", "17")
			if first.Next != sub.Continuation.Cursor {
				t.Fatalf("lost historical cursor: %q", first.Next)
			}
			generation := first.Generation
			if err := reg.SetConfig(ctx, before.ID, json.RawMessage(`{"machines":[]}`), "test"); err != nil {
				t.Fatal(err)
			}
			if err := reg.SetConfig(ctx, before.ID, before.Config, "test"); err != nil {
				t.Fatal(err)
			}
			if err := archiveReservation(t, manager, assistantwire.ConnectorsArchiveBegin, generation, randomHex(16)); !errors.Is(err, errIMessageArchiveRetired) {
				t.Fatalf("previous reader admitted: %v", err)
			}
			second := readPage("mac", "17")
			if generation == second.Generation {
				t.Fatal("reselected reader reused the previous generation")
			}
			change := func(generation string, mutate func() error) {
				t.Helper()
				token := randomHex(16)
				if err := archiveReservation(t, manager, assistantwire.ConnectorsArchiveBegin, generation, token); err != nil {
					t.Fatal(err)
				}
				switchWithIMessageCommit(t, manager, generation, token, mutate)
				if err := archiveReservation(t, manager, assistantwire.ConnectorsArchiveBegin, generation, randomHex(16)); err == nil {
					t.Fatal("retired generation still admits commits")
				}
			}
			manager.inbox.heldIMessage = manager.imessageArchive.generation.Load()
			manager.inbox.held.Store(&assistantwire.InboxRound{Sources: []assistantwire.InboxSource{
				{ID: before.ID, Things: []connector.InboxThing{{Thread: "retired"}}},
			}})
			previousCalls := len(calls())
			change(second.Generation, func() error {
				return reg.SetConfig(ctx, before.ID, json.RawMessage(`{"machines":["other"]}`), "test")
			})
			if !slices.ContainsFunc(calls()[previousCalls:], func(call browserCallSeen) bool {
				return call.Method == "plugin.node.stop" && call.Params["id"] == before.ID
			}) {
				t.Fatal("old Mac reader was not stopped")
			}
			if err := manager.syncExtensionNodes(ctx, other); err != nil {
				t.Fatal(err)
			}
			switched := readPage("other", second.Next)
			other.mu.Lock()
			other.online = false
			other.mu.Unlock()
			params := json.RawMessage(fmt.Sprintf(`{"id":"imessage","cursor":%q,"fence_version":1}`, switched.Next))
			if raw, _, err := manager.AppCall(ctx, assistantwire.AppCall{AppID: assistantwire.AppConnectors, Method: assistantwire.ConnectorsChanges, Params: params}); err == nil || len(raw) != 0 {
				t.Fatalf("offline reader returned a checkpoint: %s %v", raw, err)
			}
			other.mu.Lock()
			other.online = true
			other.mu.Unlock()
			manager.imessageProviderMachineOnline("other")
			// MachineOnline runs asynchronously. An OK cached before disconnect
			// cannot confirm recovery. Let the new status reach the registry
			// before expiring the next lease.
			reconnecting := time.Now()
			manager.connectors.MachineOnline("other")
			waitLong(t, "the reconnected Mac's status", func() bool {
				st := connector.StatusOf(ctx, manager.connectors.Get(before.ID))
				return st.State == connector.StateOK && st.LastSync.After(reconnecting)
			})
			reconnected := readPage("other", switched.Next)
			if reconnected.Generation == switched.Generation || reconnected.Next != switched.Next || !slices.Equal(cursors, []string{"", "3"}) {
				t.Fatalf("lost database boundary on reconnect: %q %q", cursors, reconnected.Next)
			}
			late := make(chan error, 1)
			go func() {
				_, err := manager.nodesCall(ctx, before.ID, json.RawMessage(`{"machine":"other","method":"connector.search","params":{"keep":"contacts"}}`))
				late <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the selected reader never received the request")
			}
			state := proto.PluginNodeState{ID: proto.PluginNodeExtensionID(before.ID), Version: row.Record.Version, State: "lease_expired"}
			manager.extensionNodeEvent(other, "plugin.node.state", must(json.Marshal(state)))
			close(release)
			if err := <-late; !errors.Is(err, errIMessageArchiveRetired) {
				t.Fatalf("accepted a late reply after lease expiry: %v", err)
			}
			if err := manager.syncExtensionNodes(ctx, other); err != nil {
				t.Fatal(err)
			}
			resumed := readPage("other", reconnected.Next)
			if resumed.Generation == reconnected.Generation || resumed.Next != reconnected.Next {
				t.Fatal("lease recovery reused the previous generation or lost the cursor")
			}
			waitLong(t, "current Inbox snapshot", func() bool {
				for _, source := range manager.readConnectors(ctx, before.ID) {
					if source.ID == before.ID && len(source.Things) != 0 {
						return true
					}
				}
				return false
			})
			if err := manager.collectInbox(ctx, roundPoll, before.ID); err != nil {
				t.Fatal(err)
			}
			var delivered assistantwire.InboxRound
			rounds := assistant.got(assistantwire.MethodInboxCollected)
			if len(rounds) != 1 || json.Unmarshal(rounds[0], &delivered) != nil || len(delivered.Sources) != 1 || len(delivered.Sources[0].Things) != 1 || delivered.Sources[0].Things[0].Thread != "imessage-abcdef012345" {
				t.Fatalf("expected one current conversation and no retired rows: %s", rounds)
			}
			change(resumed.Generation, func() error { return reg.SetEnabled(ctx, before.ID, false, "test") })
			checkpoint, err := subs.GetSubscription(ctx, sub.ID)
			if err != nil || checkpoint == nil || checkpoint.Continuation == nil || checkpoint.Continuation.Cursor != "17" {
				t.Fatalf("lost checkpoint: %+v %v", checkpoint, err)
			}
			held, err := subs.HeldItem(ctx, sub.ID, item.UID)
			if err != nil || held == nil || held.Thread != item.Thread || held.Body != item.Body {
				t.Fatalf("lost saved history: %+v %v", held, err)
			}
			file := filepath.Join(reg.DataDir(before.ID), "checkpoint")
			mustWrite(t, file, "17")
			if err := reg.SetConfig(ctx, before.ID, before.Config, "test"); err != nil {
				t.Fatal(err)
			}
			if err := reg.SetEnabled(ctx, before.ID, true, "test"); err != nil {
				t.Fatal(err)
			}
			back := readPage("mac", reconnected.Next)
			change(back.Generation, func() error { return reg.Uninstall(ctx, before.ID, keep, "test") })
			if manager.imessageSurface() != nil || manager.imessageContentHanded() || manager.connectorByID(before.ID) != nil || len(manager.extensions.nodes.views(before.ID)) != 0 {
				t.Error("uninstalled provider still active")
			}
			data, err := os.ReadFile(file)
			if keep && (err != nil || string(data) != "17") || !keep && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("retained files: %q %v", data, err)
			}
			if keep {
				install()
				if manager.imessageSurface() != nil || manager.imessageContentHanded() {
					t.Fatal("reinstall revived the old machine grant")
				}
				if err := reg.SetConfig(ctx, before.ID, before.Config, "test"); err != nil {
					t.Fatal(err)
				}
				if err := reg.SetEnabled(ctx, before.ID, true, "test"); err != nil {
					t.Fatal(err)
				}
				restored := readPage("mac", back.Next)
				if restored.Generation == back.Generation || restored.Next != back.Next {
					t.Fatal("explicit selection did not resume the retained checkpoint in a fresh generation")
				}
				retirement := extension.StorageScope{Owner: true, PublicID: before.ID, InstalledAt: manager.imessageRow().Record.InstalledAt}
				if err := reg.Uninstall(ctx, before.ID, true, "test"); err != nil {
					t.Fatal(err)
				}
				if purged, err := reg.PurgeRetainedSpace(ctx, retirement, "settings", "test"); err != nil || !purged {
					t.Fatalf("purging retained selection: %v, %v", purged, err)
				}
				if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("retained data not purged: %v", err)
				}
			}
		})
	}
}

// (g) The modules row switching imessage off holds the approved installed row dormant on any build: not listed, no
// running extension, no module flag and the /api/v1/imessage routes answer 404 not_configured; the stored row is
// untouched. Switching the module back on and restarting restores the row and the imessage flag unchanged.
func TestIMessageModulesOffHoldsInstalledProvider(t *testing.T) {
	h, phone, _ := marketHub(t)
	ctx := context.Background()
	dir := imessagePackageDir(t, imessageTestVersion)
	mid := stageOfficialIMessageMarket(t, h, phone, dir)
	placeIMessagePackage(t, h, dir, imessageTestVersion)
	row := officialIMessageRow(mid, true, `{"machines":["mac"]}`)
	if err := h.store.(extension.Store).PutExtension(ctx, row); err != nil {
		t.Fatal(err)
	}
	before := storedIMessageRow(t, h)

	savedModules := h.modules()
	h.SyncModules(moduleswitch.Off("imessage"))
	reg := restartExtensions(h)
	h.applyIMessage() // the startup reconciliation startConnectors runs after attachExtensions
	if reg.Get(imessageExtensionID) != nil || reg.SnapshotExact(imessageExtensionID) != nil || h.extensions.get(imessageExtensionID) != nil {
		t.Fatal("a modules-switched-off imessage provider is listed or running")
	}
	if row := capabilityExtensionAt(t, h, imessageExtensionID); row.Origin != "installed_extension" ||
		!row.Dormant || !row.Provider.Official || row.Provider.Loaded || row.Availability.State != "module_off" {
		t.Fatalf("the catalog lost the dormant Messages package: %+v", row)
	}
	for _, m := range h.reportModules() {
		if m.ID == "imessage" {
			t.Fatalf("the held provider still reports module.imessage: %+v", m)
		}
	}
	if code, out := call(t, h.routes(), "GET", "/api/v1/imessage", h.cfg.Token, ""); code != 404 || out["code"] != "not_configured" {
		t.Fatalf("with module.imessage off GET /api/v1/imessage = %d %+v, want 404 not_configured", code, out)
	}
	after := storedIMessageRow(t, h)
	if after.Source != before.Source || !after.BuiltinPredecessor || after.Enabled != before.Enabled ||
		!sameValue(after.Config, before.Config) {
		t.Fatalf("the held row changed:\nbefore %+v\nafter  %+v", before, after)
	}

	h.SyncModules(savedModules)
	reg = restartExtensions(h)
	h.applyIMessage()
	p := reg.SnapshotExact(imessageExtensionID)
	if p == nil || p.Record.Source != extension.SourceInstalled || !p.Record.Enabled ||
		!sameValue(p.Record.Config, before.Config) {
		t.Fatalf("switching the module back on did not restore the row: %+v", p)
	}
	if got := h.reportModules(); !slices.Contains(got, extwire.ModuleProvider{ID: "imessage", On: true}) {
		t.Fatalf("module.imessage did not come back on: %+v", got)
	}
}

// (h) module.imessage follows the approved registry row: the provider's own enabled switch and the
// connectors/imessage contribution switch both turn the reported flag off; re-enabling restores it. The connector
// toggle is redirected to the connector switch, so each flip must also push a fresh EventReport to the hub carrying
// module.imessage with the new On value (the hub's nodes read the flag from hub_features).
func TestIMessageProviderModuleFlagFollowsRegistry(t *testing.T) {
	h, phone, _ := marketHub(t)
	ctx := context.Background()
	// Record the EventReports the manager pushes to its hub. Reading h.reportModules() in process only proves the
	// derived flag; the connector-switch path must also push the changed module.imessage to the hub (the provider
	// enable/disable path does via the registry OnChange -> sendReport, but the contribution toggle is redirected to
	// changeConnectorSettings, which used to report only for wechat).
	var reportMu sync.Mutex
	var hubReports []extwire.Report
	h.opts.Hub = &recordingHubNotify{onNotify: func(method string, params any) {
		if method != extwire.EventReport {
			return
		}
		raw, err := json.Marshal(params)
		if err != nil {
			return
		}
		var r extwire.Report
		if json.Unmarshal(raw, &r) != nil {
			return
		}
		reportMu.Lock()
		hubReports = append(hubReports, r)
		reportMu.Unlock()
	}}
	reportCount := func() int {
		reportMu.Lock()
		defer reportMu.Unlock()
		return len(hubReports)
	}
	// waitForIMessageReport waits for a report at or after index since carrying module.imessage with On=wantOn.
	waitForIMessageReport := func(since int, wantOn bool) {
		t.Helper()
		waitLong(t, fmt.Sprintf("EventReport carrying module.imessage on=%v after the connector switch", wantOn), func() bool {
			reportMu.Lock()
			defer reportMu.Unlock()
			for _, r := range hubReports[since:] {
				for _, m := range r.Modules {
					if m.ID == "imessage" && m.On == wantOn {
						return true
					}
				}
			}
			return false
		})
	}
	key := newMarketKey(t)
	useOfficialMarket(t, "github:example/plugins", key.text)
	dir := imessagePackageDir(t, imessageTestVersion)
	placeIMessagePackage(t, h, dir, imessageTestVersion)
	row := officialIMessageRow(imessageTestMarket, true, `{"machines":["mac"]}`)
	if err := h.store.(extension.Store).PutExtension(ctx, row); err != nil {
		t.Fatal(err)
	}
	reg := restartWithIMessageMarket(t, h)
	h.applyIMessage()

	flag := func() *extwire.ModuleProvider {
		for _, m := range h.reportModules() {
			if m.ID == "imessage" {
				return &m
			}
		}
		return nil
	}
	if got := flag(); got == nil || !got.On {
		t.Fatalf("the approved enabled provider should report imessage on: %+v", h.reportModules())
	}
	if err := reg.SetEnabled(ctx, imessageExtensionID, false, "test"); err != nil {
		t.Fatal(err)
	}
	if got := flag(); got == nil || got.On {
		t.Fatalf("the disabled provider must report imessage off: %+v", h.reportModules())
	}
	if err := reg.SetEnabled(ctx, imessageExtensionID, true, "test"); err != nil {
		t.Fatal(err)
	}
	if got := flag(); got == nil || !got.On {
		t.Fatalf("re-enabling the provider must report imessage on: %+v", h.reportModules())
	}
	// The connectors/imessage contribution's switch is the Messages connector's own toggle: the contribution route
	// redirects there (extension/contributions.go). Switching it off through that real path must turn the module
	// flag off too, and back on restores it.
	waitLong(t, "the package imessage connector for the contribution toggle", func() bool {
		return h.connectors.Get(imessagewire.ID) != nil
	})
	// Snapshot the report stream so the new assertions name the reports caused by these connector toggles rather
	// than the provider enable/disable reports earlier in the test.
	reportsBeforeOff := reportCount()
	code, out := call(t, h.routes(), "PUT", "/api/v1/extensions/imessage/-/contributions/connectors/imessage", phone, `{"enabled":false}`)
	if code != 200 {
		t.Fatalf("switch connectors/imessage off: %d %+v", code, out)
	}
	if got := flag(); got == nil || got.On {
		t.Fatalf("switching connectors/imessage off must report imessage off: %+v", h.reportModules())
	}
	waitForIMessageReport(reportsBeforeOff, false)
	reportsBeforeOn := reportCount()
	code, out = call(t, h.routes(), "PUT", "/api/v1/extensions/imessage/-/contributions/connectors/imessage", phone, `{"enabled":true}`)
	if code != 200 {
		t.Fatalf("switch connectors/imessage on: %d %+v", code, out)
	}
	if got := flag(); got == nil || !got.On {
		t.Fatalf("switching connectors/imessage back on must report imessage on: %+v", h.reportModules())
	}
	waitForIMessageReport(reportsBeforeOn, true)
}

func imessageHistoryAnswer(method string, raw json.RawMessage) (any, error) {
	var p struct{ ID, Chat, Keep, Before, Cursor string }
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	switch method {
	case imessagewire.MethodOlder:
		if p.ID != imessagewire.ID || p.Chat != "imessage-0123456789ab" || p.Before != "5.7" || p.Keep != "" {
			return nil, fmt.Errorf("owner history request: %s", raw)
		}
		return json.RawMessage(imessageProviderMessagesPage), nil
	case imessagewire.MethodChats:
		return nil, imessagePageRPCError("no_permission")
	case imessagewire.MethodChanges:
		if p.ID != imessagewire.ID || p.Cursor != "17" || p.Keep != imessagewire.KeepContacts {
			return nil, fmt.Errorf("archive request: %s", raw)
		}
		return json.RawMessage(`{"next":"17","batches":[]}`), nil
	}
	return imessageConnectorAnswer(method, raw)
}

// Exercise the same saved positions before migration, on the built-in extension
// and with the official successor. The built-in still uses the built-in connector.
// Only nodes that announce the built-in program get the wrapped reader RPC.
func TestIMessageReaderMatrix(t *testing.T) {
	for _, mode := range []string{"legacy", "builtin", "official"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			const id = imessagewire.ID
			var h *Manager
			var mac *Machine
			if mode == "official" {
				h, mac, _ = imessageAIHoldHub(t, imessageHistoryAnswer)
				waitConnectorOK(t, h, id)
			} else {
				needsIMessageModule(t)
				h, _ = imessageMarketHub(t)
				mac, _ = imessageNodeWithProgram(t, h, mode == "builtin", imessageHistoryAnswer)
				if mode == "legacy" {
					// A Mac still served from manager.json before the one-time migration.
					h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
					h.extensions.apply(ctx, id)
				} else {
					setUpBuiltinIMessageRow(t, h, []string{"mac"}, true)
				}
			}
			waitConnectorOK(t, h, id)
			row := h.imessageRow()
			machine, legacy := h.imessageSelection(row)
			if machine != "mac" || legacy != (mode == "legacy") || !imessageOneConnectorIs(h, mode == "official") {
				t.Fatalf("wrong reader: machine=%q legacy=%t row=%+v", machine, legacy, row)
			}
			reader := h.imessageSurface()
			if reader == nil || reader.Machine() != machine {
				t.Fatal("owner and archive readers disagree")
			}
			page, err := reader.MessagesPage(ctx, "imessage-0123456789ab", 1, "5.7")
			if err != nil || !reflect.DeepEqual(page, imessageCannedMessages(t, imessageProviderMessagesPage)) {
				t.Fatalf("owner history: %+v %v", page, err)
			}
			if _, err := reader.ChatsPage(ctx, 1, ""); !errors.Is(err, imessagewire.ErrNoPermission) {
				t.Fatalf("privacy denial: %v", err)
			}
			mac.mu.Lock()
			mac.info.OS = "linux"
			mac.mu.Unlock()
			if _, err := reader.MessagesPage(ctx, "imessage-0123456789ab", 1, "5.7"); !errors.Is(err, errNotAMachine) {
				t.Fatalf("non-Darwin history: %v", err)
			}
			mac.mu.Lock()
			mac.info.OS = "darwin"
			mac.mu.Unlock()

			read := func() (json.RawMessage, error) {
				raw, _, err := h.AppCall(ctx, assistantwire.AppCall{AppID: assistantwire.AppConnectors, Method: assistantwire.ConnectorsChanges,
					Params: json.RawMessage(`{"id":"imessage","cursor":"17","fence_version":1}`)})
				return raw, err
			}
			raw, err := read()
			var saved assistantwire.ChangesResult
			if err != nil || json.Unmarshal(raw, &saved) != nil || saved.Next != "17" || saved.More || len(saved.Batches) != 0 || saved.Generation == "" {
				t.Fatalf("replayed or lost checkpoint: %s %v", raw, err)
			}
			// Reject a second Mac without replacing the reader or retiring its page.
			other, calls := extensionNodeMachine(t, h, "other", "darwin", "arm64", false)
			setBuiltinHandoffs(other, id)
			code, out := putTestExtensionConfig(t, h.routes(), "/api/v1/extensions/imessage/-/config", h.cfg.Token, `{"config":{"machines":["mac","other"]}}`)
			if code != 400 || out["code"] != "invalid_config" || out["field"] != "machines" || h.imessageMachine(h.imessageRow()) != "mac" {
				t.Fatalf("second Mac: %d %+v", code, out)
			}
			begin := func(token string) error {
				return archiveReservation(t, h, assistantwire.ConnectorsArchiveBegin, saved.Generation, token)
			}
			token := randomHex(16)
			if err := begin(token); err != nil {
				t.Fatal(err)
			}
			if err := begin(token); err == nil {
				t.Fatal("duplicate reservation admitted")
			}
			if err := archiveReservation(t, h, assistantwire.ConnectorsArchiveEnd, saved.Generation, token); err != nil {
				t.Fatal(err)
			}
			if code, out := imessagePutAI(t, h, false); code != 200 {
				t.Fatalf("disable: %d %v", code, out)
			}
			if raw, err := read(); !errors.Is(err, errIMessageArchiveRetired) || len(raw) != 0 {
				t.Fatalf("disabled reader returned history: %s %v", raw, err)
			}
			if code, out := imessagePutAI(t, h, true); code != 200 {
				t.Fatalf("resume: %d %v", code, out)
			}
			if err := begin(randomHex(16)); !errors.Is(err, errIMessageArchiveRetired) {
				t.Fatalf("re-authorized reader accepted the old page: %v", err)
			}
			resumed, err := h.imessageArchive.snapshot(ctx)
			if err != nil || resumed == saved.Generation {
				t.Fatalf("no fresh generation after resume: %v", err)
			}
			if err := h.extensions.reg.SetConfig(ctx, id, mustIMessageMachinesJSON(t, "other"), "test"); err != nil {
				t.Fatal(err)
			}
			if mode == "legacy" {
				if err := h.extensions.reg.SetEnabled(ctx, id, true, "test"); err != nil {
					t.Fatal(err)
				}
			}
			if next := h.imessageSurface(); next == nil || next.Machine() != "other" {
				t.Fatal("the replacement Mac did not take over")
			}
			if err := archiveReservation(t, h, assistantwire.ConnectorsArchiveBegin, resumed, randomHex(16)); !errors.Is(err, errIMessageArchiveRetired) {
				t.Fatalf("new Mac accepted the previous Mac's page: %v", err)
			}
			if mode == "official" {
				checkIMessageLease(t, h, calls)
			} else {
				h.renewExtensionLeases(ctx)
				if _, ok := h.leaseGrant("other", id); ok {
					t.Fatal("built-in reader was leased as a package")
				}
			}
		})
	}
}

// A selected package must recover a stopped reader, then stop renewing it
// when the owner disables the extension. Observe the RPCs on the fake Mac.
func checkIMessageLease(t *testing.T, h *Manager, calls func() []browserCallSeen) {
	t.Helper()
	const id = imessagewire.ID
	ctx := t.Context()
	running := func() bool {
		views := h.extensions.nodes.views(id)
		return len(views) == 1 && views[0].MachineID == "other" && views[0].State == "running"
	}
	waitLong(t, "replacement Messages reader", running)
	if _, ok := h.leaseGrant("other", id); !ok {
		t.Fatal("reader started without a lease")
	}
	before := len(calls())
	h.NodeEvent("other", "plugin.node.state", json.RawMessage(`{"id":"imessage","version":"1.0.0","state":"lease_expired"}`))
	if running() {
		t.Fatal("expiry report did not retire the running state")
	}
	h.renewExtensionLeases(ctx)
	waitLong(t, "Messages reader after lease expiry", running)
	var renewed, started int
	for _, call := range calls()[before:] {
		switch call.Method {
		case "plugin.node.renew":
			if !reflect.DeepEqual(call.Params["ids"], []any{id}) || call.Params["lease_seconds"] != float64(1800) {
				t.Fatalf("unexpected renewal: %+v", call)
			}
			renewed++
		case "plugin.node.start":
			if call.Params["id"] == id {
				if call.Params["keep"] != extension.KeepLease || call.Params["lease_seconds"] != float64(1800) {
					t.Fatalf("restart lost its lease: %+v", call)
				}
				started++
			}
		}
	}
	if renewed != 1 || started != 1 {
		t.Fatalf("lease recovery: %d renewals, %d starts", renewed, started)
	}
	before = len(calls())
	if err := h.extensions.reg.SetEnabled(ctx, id, false, "test"); err != nil {
		t.Fatal(err)
	}
	waitLong(t, "withdrawal of the disabled reader", func() bool {
		return slices.ContainsFunc(calls()[before:], func(call browserCallSeen) bool {
			programs, ok := call.Params["programs"].([]any)
			return call.Method == "plugin.node.sync" && ok && len(programs) == 0
		})
	})
	h.renewExtensionLeases(ctx)
	if _, ok := h.leaseGrant("other", id); ok {
		t.Fatal("disabled reader kept its lease")
	}
	for _, call := range calls()[before:] {
		if call.Method == "plugin.node.renew" || call.Method == "plugin.node.start" && call.Params["id"] == id {
			t.Fatalf("disabled reader: %+v", call)
		}
	}
}

// imessageMigrationFaultStore adds a read failure for the migration marker to the in-memory hub store.
type imessageMigrationFaultStore struct {
	*marketTestStore
	failMigrationRead atomic.Bool
}

func (s *imessageMigrationFaultStore) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key == imessageMigratedKey && s.failMigrationRead.Load() {
		return false, errors.New("settings cannot be read")
	}
	return s.marketTestStore.Setting(ctx, key, out)
}

func imessageMigrationHub(t *testing.T) (*Manager, *imessageMigrationFaultStore) {
	t.Helper()
	h := newTestManager(t)
	store := &imessageMigrationFaultStore{marketTestStore: &marketTestStore{extensionStore: newExtensionStore()}}
	h.store = store
	_, _ = imessageNode(t, h, imessageConnectorAnswer)
	startTestExtensions(t, h)
	return h, store
}

func imessageMigrationMarker(t *testing.T, h *Manager) bool {
	t.Helper()
	var done bool
	ok, err := h.store.Setting(context.Background(), imessageMigratedKey, &done)
	if err != nil {
		t.Fatal(err)
	}
	return ok && done
}

func addIMessageMigrationMachine(h *Manager, id, name, sshHost, hostname, system string) {
	m := newMachine(h, MachineConfig{ID: id, Name: name, Kind: "ssh", SSHHost: sshHost})
	m.info = proto.NodeInfo{OS: system, Hostname: hostname}
	h.fleetMu.Lock()
	if h.byID == nil {
		h.byID = map[string]*Machine{}
	}
	h.byID[id] = m
	h.machines = append(h.machines, m)
	h.fleetMu.Unlock()
}

func TestIMessageMigrationCommitsChoiceAndEnableTogether(t *testing.T) {
	h, store := imessageMigrationHub(t)
	ctx := context.Background()
	if err := store.PutSetting(ctx, imessageAIKey, false); err != nil {
		t.Fatal(err)
	}
	h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
	before := h.imessageRow()
	if before == nil || before.Record.Enabled || !before.Record.UpdatedAt.IsZero() {
		t.Fatalf("precondition: an untouched disabled built-in row, got %+v", before)
	}

	h.migrateIMessage(ctx)
	row := h.imessageRow()
	if !row.Record.Enabled || imessageRowPickedMac(row) != "mac" {
		t.Fatalf("migrated row: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
	}
	if !imessageMigrationMarker(t, h) {
		t.Fatal("the migration marker was not written")
	}
	if on, err := h.savedIMessageAI(ctx); err != nil || on {
		t.Fatalf("imessage.ai was changed by the machine migration: on=%v err=%v", on, err)
	}
	revision := row.Record.UpdatedAt
	h.migrateIMessage(ctx) // already migrated: no second write or enable transition
	if after := h.imessageRow(); !after.Record.UpdatedAt.Equal(revision) || !after.Record.Enabled {
		t.Fatalf("a repeated migration rewrote the row: %s -> %s", revision, after.Record.UpdatedAt)
	}
}

func TestIMessageMigrationWriteFailuresStayReentrant(t *testing.T) {
	h, store := imessageMigrationHub(t)
	ctx := context.Background()
	h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}

	setPutFailure := func(fail bool) {
		store.mu.Lock()
		store.failPutID = ""
		if fail {
			store.failPutID = imessagewire.ID
		}
		store.mu.Unlock()
	}
	setPutFailure(true)
	h.migrateIMessage(ctx)
	row := h.imessageRow()
	if row.Record.Enabled || imessageRowPickedMac(row) != "" || imessageMigrationMarker(t, h) {
		t.Fatalf("a failed atomic write left a half migration: enabled=%v mac=%q marker=%v",
			row.Record.Enabled, imessageRowPickedMac(row), imessageMigrationMarker(t, h))
	}

	// The extension record commits, but the marker write fails. A restart/retry must recognize the committed row,
	// only repair the marker, and never run a second enable or overwrite the choice.
	setPutFailure(false)
	store.mu.Lock()
	store.failSetting = imessageMigratedKey
	store.mu.Unlock()
	h.migrateIMessage(ctx)
	row = h.imessageRow()
	if !row.Record.Enabled || imessageRowPickedMac(row) != "mac" {
		t.Fatalf("the committed migration is incomplete: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
	}
	if imessageMigrationMarker(t, h) {
		t.Fatal("the failing marker write reported success")
	}
	revision := row.Record.UpdatedAt
	store.mu.Lock()
	store.failSetting = ""
	store.mu.Unlock()
	h.migrateIMessage(ctx)
	if !imessageMigrationMarker(t, h) {
		t.Fatal("the retry did not repair the marker")
	}
	if after := h.imessageRow(); !after.Record.UpdatedAt.Equal(revision) || !after.Record.Enabled {
		t.Fatalf("marker repair rewrote the extension row: %s -> %s", revision, after.Record.UpdatedAt)
	}
}

func TestIMessageExplicitOffStaysOffWhenMarkerWriteFails(t *testing.T) {
	for _, picked := range []string{"", "mac"} {
		name := "without a picked Mac"
		if picked != "" {
			name = "with a saved Mac"
		}
		t.Run(name, func(t *testing.T) {
			h, store := imessageMigrationHub(t)
			ctx := context.Background()
			h.cfg.IMessage = &imessagewire.Config{Machine: "legacy-mac"}
			var machines []string
			if picked != "" {
				machines = []string{picked}
			}
			setUpBuiltinIMessageRow(t, h, machines, false) // a saved owner write on the disabled row
			before := h.imessageRow()
			if before.Record.Enabled || before.Record.UpdatedAt.IsZero() {
				t.Fatalf("precondition: an explicitly disabled saved row, got %+v", before.Record)
			}
			savedConfig := string(before.Record.Config)

			store.mu.Lock()
			store.failSetting = imessageMigratedKey
			store.mu.Unlock()
			h.migrateIMessage(ctx)
			if imessageMigrationMarker(t, h) {
				t.Fatal("precondition: the failing marker write reported success")
			}

			row := h.imessageRow()
			if machine, legacy := h.imessageSelection(row); machine != "" || legacy {
				t.Fatalf("an explicit off row fell back to manager.json: machine=%q legacy=%t", machine, legacy)
			}
			if row.Record.Enabled || imessageRowPickedMac(row) != picked || string(row.Record.Config) != savedConfig {
				t.Fatalf("the owner's row changed: enabled=%v mac=%q config=%s, want off with %s",
					row.Record.Enabled, imessageRowPickedMac(row), row.Record.Config, savedConfig)
			}

			h.extensions.apply(ctx, imessageExtensionID)
			h.extensions.mu.Lock()
			hp := h.extensions.byID[imessageExtensionID]
			h.extensions.mu.Unlock()
			if hp == nil || hp.status != extensionDisabled {
				t.Fatalf("applyRuntime revived the disabled Messages view: %+v", hp)
			}
			if after := h.imessageRow(); after.Record.Enabled || string(after.Record.Config) != savedConfig {
				t.Fatalf("applyRuntime changed the owner's saved row: enabled=%v config=%s", after.Record.Enabled, after.Record.Config)
			}
			if reader := h.imessageSurface(); reader != nil || h.imessageProvider.Load() != nil {
				t.Fatalf("the disabled row still has a reader: %+v", reader)
			}
			params := json.RawMessage(fmt.Sprintf(`{"id":%q,"cursor":"","fence_version":%d}`,
				imessagewire.ID, assistantwire.ArchiveFenceV1))
			raw, _, err := h.AppCall(ctx, assistantwire.AppCall{AppID: assistantwire.AppConnectors,
				Method: assistantwire.ConnectorsChanges, Params: params})
			if !errors.Is(err, errArchiveOff) && !errors.Is(err, errIMessageArchiveRetired) {
				t.Fatalf("a read from the disabled row: raw=%s err=%v", raw, err)
			}
			if len(raw) != 0 && string(raw) != "null" {
				t.Fatalf("the rejected read returned data: %s", raw)
			}
		})
	}
}

func TestIMessageMigrationMarkerReadFailureChangesNothing(t *testing.T) {
	h, store := imessageMigrationHub(t)
	h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
	store.failMigrationRead.Store(true)
	h.migrateIMessage(context.Background())
	store.failMigrationRead.Store(false)
	row := h.imessageRow()
	if row.Record.Enabled || imessageRowPickedMac(row) != "" {
		t.Fatalf("an unreadable marker allowed a write: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
	}
	if _, legacy := h.imessageSelection(row); !legacy {
		t.Fatal("an unreadable marker must keep the legacy choice explicitly available")
	}
}

func TestIMessageMigrationManualChoiceAndOffAreNeverReopened(t *testing.T) {
	t.Run("manual reselection", func(t *testing.T) {
		h, _ := imessageMigrationHub(t)
		addIMessageMigrationMachine(h, "other", "Other Mac", "", "", "darwin")
		setUpBuiltinIMessageRow(t, h, []string{"other"}, true)
		before := h.imessageRow()
		revision := before.Record.UpdatedAt
		h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
		h.migrateIMessage(context.Background())
		after := h.imessageRow()
		if !after.Record.Enabled || imessageRowPickedMac(after) != "other" || !after.Record.UpdatedAt.Equal(revision) {
			t.Fatalf("the owner's Mac was overwritten: enabled=%v mac=%q revision=%s (before %s)",
				after.Record.Enabled, imessageRowPickedMac(after), after.Record.UpdatedAt, revision)
		}
		if !imessageMigrationMarker(t, h) {
			t.Fatal("an existing owner choice was not marked settled")
		}
	})

	t.Run("owner switched off", func(t *testing.T) {
		h, _ := imessageMigrationHub(t)
		setUpBuiltinIMessageRow(t, h, []string{}, false) // an explicit switch/write on the disabled row
		h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
		h.migrateIMessage(context.Background())
		row := h.imessageRow()
		if row.Record.Enabled || imessageRowPickedMac(row) != "" {
			t.Fatalf("migration reopened an owner-off row: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
		}
		if !imessageMigrationMarker(t, h) {
			t.Fatal("the owner's off switch was not marked settled")
		}
		if machine, _ := h.imessageSelection(row); machine != "" {
			t.Fatalf("the settled off row fell back to manager.json's %q", machine)
		}
	})

	t.Run("already migrated stays off", func(t *testing.T) {
		h, store := imessageMigrationHub(t)
		if err := store.PutSetting(context.Background(), imessageMigratedKey, true); err != nil {
			t.Fatal(err)
		}
		h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
		h.migrateIMessage(context.Background())
		row := h.imessageRow()
		if row.Record.Enabled || imessageRowPickedMac(row) != "" {
			t.Fatalf("an already-migrated marker reopened the row: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
		}
	})
}

func TestIMessageMigrationUnresolvedChoiceKeepsLegacy(t *testing.T) {
	h, _ := imessageMigrationHub(t)
	h.cfg.IMessage = &imessagewire.Config{Machine: "missing-mac"}
	h.migrateIMessage(context.Background())
	row := h.imessageRow()
	if row.Record.Enabled || imessageRowPickedMac(row) != "" || imessageMigrationMarker(t, h) {
		t.Fatal("an unknown legacy name was migrated")
	}
	if got := h.imessageMachine(row); got != "missing-mac" {
		t.Fatalf("imessageMachine = %q, want the preserved legacy choice", got)
	}

	// A unique non-Darwin match is not a Mac either: never rewrite it into the machines array.
	h.fleetMu.Lock()
	h.machines = nil
	h.fleetMu.Unlock()
	addIMessageMigrationMachine(h, "linux-box", "Linux Box", "", "", "linux")
	h.cfg.IMessage.Machine = "linux-box"
	h.migrateIMessage(context.Background())
	row = h.imessageRow()
	if row.Record.Enabled || imessageRowPickedMac(row) != "" || imessageMigrationMarker(t, h) {
		t.Fatal("a non-Darwin legacy match was migrated")
	}
	if got := h.imessageMachine(row); got != "linux-box" {
		t.Fatalf("imessageMachine = %q, want the preserved legacy choice", got)
	}
}

func TestIMessageMigrationMachineIDExactAndAmbiguousAliases(t *testing.T) {
	cases := []struct {
		name     string
		typed    string
		machines []MachineConfig
		hosts    map[string]string
		systems  map[string]string
		want     string
	}{
		{
			name:  "exact id wins over an alias shared with another Mac",
			typed: "dup",
			machines: []MachineConfig{
				{ID: "alias", Name: "dup"},
				{ID: "dup", Name: "third"},
			},
			systems: map[string]string{"alias": "darwin", "dup": "darwin"},
			want:    "dup",
		},
		{
			name:  "exact non-Mac id blocks a Darwin alias match",
			typed: "dup",
			machines: []MachineConfig{
				{ID: "alias", Name: "dup"},
				{ID: "dup", Name: "third"},
			},
			systems: map[string]string{"alias": "darwin", "dup": "linux"},
		},
		{
			name:     "one normalized name",
			typed:    "living-room-mac",
			machines: []MachineConfig{{ID: "studio", Name: "Living Room Mac"}},
			systems:  map[string]string{"studio": "darwin"},
			want:     "studio",
		},
		{
			name:  "ambiguous name",
			typed: "studio",
			machines: []MachineConfig{
				{ID: "one", Name: "Studio"},
				{ID: "two", Name: "Studio"},
			},
			systems: map[string]string{"one": "darwin", "two": "darwin"},
		},
		{
			name:     "unique ssh host",
			typed:    "mini.example.com",
			machines: []MachineConfig{{ID: "mini", SSHHost: "mini.example.com"}},
			systems:  map[string]string{"mini": "darwin"},
			want:     "mini",
		},
		{
			name:     "unique reported hostname",
			typed:    "hostname",
			machines: []MachineConfig{{ID: "mini"}},
			hosts:    map[string]string{"mini": "hostname"},
			systems:  map[string]string{"mini": "darwin"},
			want:     "mini",
		},
		{
			name:     "unique non-Mac",
			typed:    "linux",
			machines: []MachineConfig{{ID: "linux", Name: "Linux"}},
			systems:  map[string]string{"linux": "linux"},
		},
		{
			name:     "no match",
			typed:    "absent",
			machines: []MachineConfig{{ID: "mini", Name: "Mini"}},
			systems:  map[string]string{"mini": "darwin"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &Manager{}
			for _, cfg := range tc.machines {
				m := newMachine(h, cfg)
				m.info = proto.NodeInfo{OS: tc.systems[cfg.ID], Hostname: tc.hosts[cfg.ID]}
				h.machines = append(h.machines, m)
			}
			if got := h.imessageMigrationMachineID(tc.typed); got != tc.want {
				t.Fatalf("imessageMigrationMachineID(%q) = %q, want %q", tc.typed, got, tc.want)
			}
		})
	}
}

func TestIMessageMigrationConcurrentCallsCommitOnce(t *testing.T) {
	h, _ := imessageMigrationHub(t)
	h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			h.migrateIMessage(context.Background())
		}()
	}
	close(start)
	wg.Wait()
	row := h.imessageRow()
	if !row.Record.Enabled || imessageRowPickedMac(row) != "mac" || !imessageMigrationMarker(t, h) {
		t.Fatalf("concurrent migration: enabled=%v mac=%q marker=%v",
			row.Record.Enabled, imessageRowPickedMac(row), imessageMigrationMarker(t, h))
	}
}

func TestIMessageMigrationStaleRevisionCannotOverwriteOwnerEdit(t *testing.T) {
	h, _ := imessageMigrationHub(t)
	ctx := context.Background()
	reg := h.extensions.reg
	_, staleRevision := reg.ConfigSnapshot(h.imessageRow())

	addIMessageMigrationMachine(h, "other", "Other Mac", "", "", "darwin")
	setUpBuiltinIMessageRow(t, h, []string{"other"}, true)
	macRaw := mustIMessageMachinesJSON(t, "mac")
	if _, err := reg.SaveConfigAndEnable(ctx, imessagewire.ID, macRaw, "hub", staleRevision); !errors.Is(err, extension.ErrSettingsMoved) {
		t.Fatalf("stale migration commit error = %v, want ErrSettingsMoved", err)
	}
	row := h.imessageRow()
	if imessageRowPickedMac(row) != "other" || !row.Record.Enabled {
		t.Fatalf("the stale commit overwrote the owner: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
	}

	h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
	h.migrateIMessage(ctx)
	if row = h.imessageRow(); imessageRowPickedMac(row) != "other" || !row.Record.Enabled {
		t.Fatalf("the later migration overwrote the owner: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
	}
}

func TestIMessageMigrationCommittedRowSurvivesRestart(t *testing.T) {
	h, store := imessageMigrationHub(t)
	ctx := context.Background()
	store.mu.Lock()
	store.failSetting = imessageMigratedKey
	store.mu.Unlock()
	h.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
	h.migrateIMessage(ctx)
	if imessageMigrationMarker(t, h) {
		t.Fatal("precondition: the marker write must have failed")
	}
	store.mu.Lock()
	store.failSetting = ""
	store.mu.Unlock()

	h2 := newTestManager(t)
	h2.store = store
	h2.cfg.IMessage = &imessagewire.Config{Machine: "mac"}
	_, _ = imessageNode(t, h2, imessageConnectorAnswer)
	startTestExtensions(t, h2)

	row := h2.imessageRow()
	if !row.Record.Enabled || imessageRowPickedMac(row) != "mac" {
		t.Fatalf("restart lost the committed migration: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
	}
	if !imessageMigrationMarker(t, h2) {
		t.Fatal("restart did not idempotently repair the marker")
	}
	h2.migrateIMessage(ctx) // a third start-like pass must not switch or rewrite anything
	if row = h2.imessageRow(); !row.Record.Enabled || imessageRowPickedMac(row) != "mac" {
		t.Fatalf("the repaired migration reopened or changed the row: enabled=%v mac=%q", row.Record.Enabled, imessageRowPickedMac(row))
	}
}

func TestIMessageReaderRejectsAgentRuntimesAndAttachedProcess(t *testing.T) {
	h := &Manager{}
	base := imessageLike("1.0.0")
	if !h.trustedIMessageReader(&extension.Extension{
		Record:   extension.Record{ID: imessagewire.ID, Source: extension.SourceBuiltin, Enabled: true},
		Manifest: base,
		Full:     base,
	}) {
		t.Fatal("precondition: the compiled local reader shape is trusted")
	}

	agent := imessageLike("1.0.0")
	agent.Node.Permissions.AgentRuntimes = true
	if h.trustedIMessageReader(&extension.Extension{
		Record:   extension.Record{ID: imessagewire.ID, Source: extension.SourceBuiltin, Enabled: true},
		Manifest: agent,
		Full:     agent,
	}) {
		t.Fatal("an agent_runtimes program may read Messages")
	}

	attached := &extension.Extension{
		Record: extension.Record{
			ID: imessagewire.ID, Source: extension.SourceBuiltin, Enabled: true,
			Remote: &extension.Remote{RPCSocket: "/tmp/messages.sock", Package: true},
		},
		Manifest: base,
		Full:     base,
	}
	if h.trustedIMessageReader(attached) {
		t.Fatal("an attached process may read Messages")
	}
	if h.approvedIMessageReader(attached.Record, base) {
		t.Fatal("approved reader admission accepted an attached process")
	}
	if h.approvedIMessageReader(extension.Record{ID: imessagewire.ID}, agent) {
		t.Fatal("approved reader admission accepted agent_runtimes")
	}
}
