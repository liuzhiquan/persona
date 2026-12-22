package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extension/host"
)

type fakePackageWriter struct {
	generation atomic.Uint64
	drain      func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error)

	mu              sync.Mutex
	drainCalls      int
	resumeCalls     int
	stopCalls       int
	lastDrainParams extension.DrainParams
}

func (w *fakePackageWriter) Drain(ctx context.Context, params extension.DrainParams) (extension.DrainResult, bool, error) {
	w.mu.Lock()
	if params.Action == extension.DrainActionResume {
		w.resumeCalls++
		w.mu.Unlock()
		return extension.DrainResult{Resumed: true}, true, nil
	}
	w.drainCalls++
	w.lastDrainParams = params
	w.mu.Unlock()
	if w.drain != nil {
		return w.drain(ctx, params)
	}
	return extension.DrainResult{Drained: true, SafeToCutover: true}, true, nil
}

func (w *fakePackageWriter) Generation() uint64 { return w.generation.Load() }

func (w *fakePackageWriter) Status() (string, string) { return host.StateRunning, "" }

func (w *fakePackageWriter) Stop(generation uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if generation != 0 && w.generation.Load() != generation {
		return false
	}
	w.stopCalls++
	return true
}

func (w *fakePackageWriter) counts() (drain, resume, stop int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.drainCalls, w.resumeCalls, w.stopCalls
}

func packageWriterExtension(id string, manifest *extension.Manifest) *extension.Extension {
	if manifest == nil {
		manifest = &extension.Manifest{ID: id}
	}
	manifest.ID = id
	return &extension.Extension{
		Record:   extension.Record{ID: id, Version: "1.0.0", Source: extension.SourceInstalled},
		Manifest: manifest,
		Full:     manifest,
	}
}

func drainConnectorManifest(t *testing.T, capabilities ...string) *extension.Manifest {
	t.Helper()
	raw, err := json.Marshal([]extension.ConnectorItem{{ID: "source", Name: "Source", Capabilities: capabilities}})
	if err != nil {
		t.Fatal(err)
	}
	return &extension.Manifest{Contributes: map[string]json.RawMessage{"connectors": raw}}
}

func drainMCPManifest(t *testing.T, access string) *extension.Manifest {
	t.Helper()
	raw, err := json.Marshal([]extension.MCPToolItem{{ID: "tool", Access: access}})
	if err != nil {
		t.Fatal(err)
	}
	return &extension.Manifest{Contributes: map[string]json.RawMessage{"mcp_tools": raw}}
}

func explicitDrainManifest(t *testing.T, prepare bool) *extension.Manifest {
	t.Helper()
	raw := []byte(`{"upgrade":{"writer_drain":true}}`)
	if prepare {
		raw = []byte(`{"upgrade":{"prepare":true}}`)
	}
	var m extension.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return &m
}

func newPackageDrainHarness(t *testing.T, writers map[string]*fakePackageWriter, revisions map[string]*extension.Extension) *extensions {
	t.Helper()
	ps := &extensions{byID: map[string]*hubExtension{}}
	for id, writer := range writers {
		writer.generation.Store(7)
		ps.byID[id] = &hubExtension{id: id}
	}
	ps.packageWriterForDrain = func(hp *hubExtension) packageWriterProcess {
		return writers[hp.id]
	}
	if revisions != nil {
		var mu sync.RWMutex
		current := map[string]*extension.Extension{}
		for id, p := range revisions {
			current[id] = p
		}
		ps.packageRevisionForDrain = func(id string) *extension.Extension {
			mu.RLock()
			defer mu.RUnlock()
			return current[id]
		}
		t.Cleanup(func() {
			mu.Lock()
			defer mu.Unlock()
			for id, p := range revisions {
				current[id] = p
			}
		})
	}
	return ps
}

func TestWriterDrainRequiredClassification(t *testing.T) {
	storage := &extension.Manifest{Permissions: extension.Permissions{Storage: &extension.StoragePermission{}}}
	node := &extension.Manifest{Node: &extension.NodeRuntime{}}
	channel := &extension.Manifest{Contributes: map[string]json.RawMessage{"channel": json.RawMessage(`[{"id":"chat"}]`)}}
	explicit := &extension.Manifest{}
	if err := json.Unmarshal([]byte(`{"upgrade":{"writer_drain":true}}`), explicit); err != nil {
		t.Fatal(err)
	}
	unrestrictedAPI := &extension.Manifest{Contributes: map[string]json.RawMessage{
		"api": json.RawMessage(`[{"id":"import","prefix":"import"}]`),
	}}
	readOnlyAPI := &extension.Manifest{Contributes: map[string]json.RawMessage{
		"api": json.RawMessage(`[{"id":"status","prefix":"status","routes":["GET /state","HEAD /state"]}]`),
	}}
	prepare := &extension.Manifest{}
	if err := json.Unmarshal([]byte(`{"upgrade":{"prepare":true}}`), prepare); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		p    *extension.Extension
		want bool
	}{
		{"static", packageWriterExtension("static", &extension.Manifest{}), false},
		{"read only tools", packageWriterExtension("tools", drainConnectorManifest(t, "status", "tools", "catalog", "options")), false},
		{"inbox cursor", packageWriterExtension("inbox", drainConnectorManifest(t, "status", "inbox")), true},
		{"archive writer", packageWriterExtension("archive", drainConnectorManifest(t, "status", "archive")), true},
		{"outbound actions", packageWriterExtension("actions", drainConnectorManifest(t, "status", "actions")), true},
		{"hub storage", packageWriterExtension("storage", storage), true},
		{"computer lease", packageWriterExtension("node", node), true},
		{"channel", packageWriterExtension("channel", channel), true},
		{"explicit declaration", packageWriterExtension("explicit", explicit), true},
		{"unrestricted api", packageWriterExtension("api", unrestrictedAPI), true},
		{"read only api", packageWriterExtension("api", readOnlyAPI), false},
		{"read only mcp tool", packageWriterExtension("mcp-read", drainMCPManifest(t, "read")), false},
		{"write mcp tool", packageWriterExtension("mcp-write", drainMCPManifest(t, "write")), true},
		{"mixed mcp tool", packageWriterExtension("mcp-mixed", drainMCPManifest(t, "mixed")), true},
		{"unspecified mcp access", packageWriterExtension("mcp-unknown", drainMCPManifest(t, "")), true},
		{"prepare declaration", packageWriterExtension("prepare", prepare), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := writerDrainRequired(tc.p); got != tc.want {
				t.Fatalf("writerDrainRequired = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestPackageSwapDrainSuccessStopsBoundWriter(t *testing.T) {
	p := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
	w := &fakePackageWriter{}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"writer": w}, nil)
	guard, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "writer", installed: p}})
	if err != nil {
		t.Fatal(err)
	}
	drain, resume, stop := w.counts()
	if drain != 1 || resume != 0 || stop != 1 {
		t.Fatalf("drain=%d resume=%d stop=%d, want 1/0/1", drain, resume, stop)
	}
	if guard == nil || !guard.stopped("writer") {
		t.Fatal("successful guard does not record the stopped writer")
	}
	guard.Complete()
}

func TestPackageSwapDrainRejectsUnsupportedExplicitWriterWithoutStopping(t *testing.T) {
	for _, prepare := range []bool{false, true} {
		t.Run(map[bool]string{false: "writer_drain", true: "prepare"}[prepare], func(t *testing.T) {
			p := packageWriterExtension("writer", explicitDrainManifest(t, prepare))
			w := &fakePackageWriter{drain: func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error) {
				return extension.DrainResult{}, false, nil
			}}
			ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"writer": w}, nil)
			if _, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "writer", installed: p}}); !errors.Is(err, errPackageDrainUnsupported) {
				t.Fatalf("unsupported explicit drain error = %v, want errPackageDrainUnsupported", err)
			}
			drain, resume, stop := w.counts()
			if drain != 1 || resume != 0 || stop != 0 {
				t.Fatalf("drain=%d resume=%d stop=%d, want 1/0/0", drain, resume, stop)
			}
		})
	}
}

func TestPackageSwapDrainAllowsLegacyUnsupportedInferredWriter(t *testing.T) {
	p := packageWriterExtension("writer", drainConnectorManifest(t, "archive"))
	w := &fakePackageWriter{drain: func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error) {
		return extension.DrainResult{}, false, nil
	}}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"writer": w}, nil)
	guard, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "writer", installed: p}})
	if err != nil {
		t.Fatalf("legacy inferred writer could not upgrade: %v", err)
	}
	drain, resume, stop := w.counts()
	if drain != 1 || resume != 0 || stop != 1 {
		t.Fatalf("drain=%d resume=%d stop=%d, want 1/0/1", drain, resume, stop)
	}
	guard.Complete()
}

func TestPackageSwapDrainRunningHTTPOnlyWriterFailsClosed(t *testing.T) {
	p := packageWriterExtension("http", drainConnectorManifest(t, "actions"))
	w := &fakePackageWriter{}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"http": w}, nil)
	w.generation.Store(0) // a healthy HTTP-only process has no RPC session
	if _, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "http", installed: p}}); !errors.Is(err, errPackageDrainUnsupported) {
		t.Fatalf("HTTP-only writer error = %v, want errPackageDrainUnsupported", err)
	}
	drain, resume, stop := w.counts()
	if drain != 0 || resume != 0 || stop != 0 {
		t.Fatalf("drain=%d resume=%d stop=%d, want 0/0/0", drain, resume, stop)
	}
}

func TestPackageSwapDrainRejectsEmptyReceiptAndResumes(t *testing.T) {
	p := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &fakePackageWriter{drain: func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error) {
		cancel() // an empty result is not a receipt; end the poll without a real timeout
		return extension.DrainResult{}, true, nil
	}}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"writer": w}, nil)
	if _, err := ps.preparePackageSwap(ctx, []packageSwapTarget{{id: "writer", installed: p}}); err == nil {
		t.Fatal("empty drain receipt was accepted")
	}
	_, resume, stop := w.counts()
	if resume != 1 || stop != 0 {
		t.Fatalf("resume=%d stop=%d, want 1/0", resume, stop)
	}
}

func TestPackageSwapDrainRejectsGenerationChange(t *testing.T) {
	p := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
	w := &fakePackageWriter{}
	w.drain = func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error) {
		w.generation.Add(1) // a restarted process, or a replayed reply from the old run
		return extension.DrainResult{Drained: true, SafeToCutover: true}, true, nil
	}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"writer": w}, nil)
	_, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "writer", installed: p}})
	if !errors.Is(err, errPackageDrainGeneration) {
		t.Fatalf("generation mismatch error = %v", err)
	}
	_, resume, stop := w.counts()
	if resume != 0 || stop != 0 {
		t.Fatalf("touched a newer process: resume=%d stop=%d", resume, stop)
	}
}

func TestPackageSwapDrainRejectsRevisionChange(t *testing.T) {
	p := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
	w := &fakePackageWriter{}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"writer": w}, map[string]*extension.Extension{"writer": p})
	changed := *p
	changed.Record.Version = "1.0.1"
	var drained atomic.Bool
	w.drain = func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error) {
		drained.Store(true)
		return extension.DrainResult{Drained: true, SafeToCutover: true}, true, nil
	}
	ps.packageRevisionForDrain = func(string) *extension.Extension {
		if drained.Load() {
			return &changed
		}
		return p
	}
	if _, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "writer", installed: p}}); !errors.Is(err, extension.ErrSettingsMoved) {
		t.Fatalf("revision mismatch error = %v, want settings moved", err)
	}
	_, resume, stop := w.counts()
	if resume != 1 || stop != 0 {
		t.Fatalf("resume=%d stop=%d, want 1/0", resume, stop)
	}
}

func TestPackageSwapDrainTimeoutResumesPartialDrain(t *testing.T) {
	first := packageWriterExtension("first", drainConnectorManifest(t, "inbox"))
	second := packageWriterExtension("second", drainConnectorManifest(t, "archive"))
	firstWriter, secondWriter := &fakePackageWriter{}, &fakePackageWriter{}
	firstDone := make(chan struct{})
	firstWriter.drain = func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error) {
		close(firstDone)
		return extension.DrainResult{Drained: true, SafeToCutover: true}, true, nil
	}
	secondStarted := make(chan struct{})
	secondWriter.drain = func(ctx context.Context, params extension.DrainParams) (extension.DrainResult, bool, error) {
		if params.Action == extension.DrainActionStatus {
			return extension.DrainResult{Drained: false, Committing: true}, true, nil
		}
		close(secondStarted)
		<-ctx.Done()
		return extension.DrainResult{}, true, ctx.Err()
	}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"first": firstWriter, "second": secondWriter}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ps.preparePackageSwap(ctx, []packageSwapTarget{{id: "first", installed: first}, {id: "second", installed: second}})
		done <- err
	}()
	<-firstDone
	<-secondStarted
	cancel()
	if err := <-done; err == nil {
		t.Fatal("timed-out writer allowed the package swap")
	}
	for id, w := range map[string]*fakePackageWriter{"first": firstWriter, "second": secondWriter} {
		_, resume, stop := w.counts()
		if resume != 1 || stop != 0 {
			t.Fatalf("%s: resume=%d stop=%d, want 1/0", id, resume, stop)
		}
	}
}

func TestPackageSwapDrainNonWriterKeepsLightweightPath(t *testing.T) {
	p := packageWriterExtension("reader", drainConnectorManifest(t, "status", "tools", "catalog"))
	w := &fakePackageWriter{}
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"reader": w}, nil)
	guard, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "reader", installed: p}})
	if err != nil {
		t.Fatalf("read-only extension was blocked: %v", err)
	}
	if guard == nil || len(guard.attempts) != 0 {
		t.Fatalf("read-only extension gained writer drain attempts: %+v", guard)
	}
	drain, resume, stop := w.counts()
	if drain != 0 || resume != 0 || stop != 0 {
		t.Fatalf("drain=%d resume=%d stop=%d, want 0/0/0", drain, resume, stop)
	}
}

func TestManualAndAutoMarketUpgradeRequireWriterDrain(t *testing.T) {
	h, mux, phone, mk, dir, mid := upgradeHubWith(t, func(m map[string]any) {
		m["upgrade"] = map[string]any{"writer_drain": true}
	})
	ctx := context.Background()
	before := h.extensions.runtimeAt("example-ui")
	if before == nil || before.proc == nil || !before.proc.Ready() {
		t.Fatal("the old example-ui process is not running")
	}
	unsupported := &fakePackageWriter{drain: func(context.Context, extension.DrainParams) (extension.DrainResult, bool, error) {
		return extension.DrainResult{}, false, nil
	}}
	unsupported.generation.Store(7)
	h.extensions.packageWriterForDrain = func(*hubExtension) packageWriterProcess { return unsupported }

	setUIVersion(t, dir, "1.1.0")
	mk.publish(dir)
	if _, err := h.marketRead(ctx, mid); err != nil {
		t.Fatal(err)
	}
	code, pv := call(t, mux, "POST", "/api/v1/plugins/-/catalog/preview", phone,
		fmt.Sprintf(`{"market":%q,"plugin":"example-ui"}`, mid))
	if code != 200 {
		t.Fatalf("upgrade preview: %d %v", code, pv)
	}
	code, out := call(t, mux, "POST", "/api/v1/plugins/example-ui/-/upgrade", phone,
		fmt.Sprintf(`{"preview_id":%q,"permissions_digest":%q}`, pv["preview_id"], pv["permissions_digest"]))
	if code == 200 {
		t.Fatalf("manual upgrade bypassed the writer drain gate: %v", out)
	}
	if got := installedVersion(h); got != "1.0.0" {
		t.Fatalf("manual refusal installed %s", got)
	}
	if after := h.extensions.runtimeAt("example-ui"); after != before || after.proc == nil || !after.proc.Ready() {
		t.Fatal("manual refusal stopped or replaced the old process")
	}

	upgradeWhenIdle(t, h)
	if got := installedVersion(h); got != "1.0.0" {
		t.Fatalf("automatic refusal installed %s", got)
	}
	if after := h.extensions.runtimeAt("example-ui"); after != before || after.proc == nil || !after.proc.Ready() {
		t.Fatal("automatic refusal stopped or replaced the old process")
	}
}

func TestPackageSwapBarrierBlocksOnlyTheOldRevision(t *testing.T) {
	p := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
	var current atomic.Pointer[extension.Extension]
	current.Store(p)
	ps := &extensions{}
	ps.packageRevisionForDrain = func(string) *extension.Extension { return current.Load() }
	ps.holdPackageSwap("writer", p)
	if !ps.packageSwapBlocksOldRuntime("writer") || !ps.takePackageSwapBlocked("writer") {
		t.Fatal("the old revision's apply was not blocked and recorded")
	}
	next := *p
	next.Record.Version = "1.1.0"
	current.Store(&next)
	if ps.packageSwapBlocksOldRuntime("writer") {
		t.Fatal("the committed new revision was blocked from starting")
	}
	ps.mu.Lock()
	delete(ps.packageSwaps, "writer")
	ps.mu.Unlock()
}

func TestPackageSwapBarrierComparesOnlyPackageIdentity(t *testing.T) {
	newOld := func() *extension.Extension {
		p := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
		p.Record.Source = extension.SourceInstalled
		p.Record.Origin = "market:example/writer"
		p.Record.PackageDigest = "digest-a"
		p.Record.InstalledAt = time.Unix(100, 0).UTC()
		p.Dir = "/packages/writer/1.0.0"
		return p
	}
	tests := []struct {
		name      string
		mutate    func(*extension.Extension)
		wantBlock bool
	}{
		{"settings write", func(p *extension.Extension) {
			p.Record.UpdatedAt = p.Record.UpdatedAt.Add(time.Second)
			p.Record.Config = json.RawMessage(`{"token":"changed"}`)
			p.Record.Enabled = false
		}, true},
		{"version", func(p *extension.Extension) { p.Record.Version = "1.1.0" }, false},
		{"source", func(p *extension.Extension) { p.Record.Source = extension.SourceBuiltin }, false},
		{"origin", func(p *extension.Extension) { p.Record.Origin = "market:other/writer" }, false},
		{"package digest", func(p *extension.Extension) { p.Record.PackageDigest = "digest-b" }, false},
		{"installed generation", func(p *extension.Extension) { p.Record.InstalledAt = p.Record.InstalledAt.Add(time.Second) }, false},
		{"package directory", func(p *extension.Extension) { p.Dir = "/packages/writer/1.1.0" }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			old := newOld()
			next := *old
			next.Record = old.Record
			tc.mutate(&next)
			ps := &extensions{}
			ps.packageRevisionForDrain = func(string) *extension.Extension { return &next }
			ps.holdPackageSwap("writer", old)
			if got := ps.packageSwapBlocksOldRuntime("writer"); got != tc.wantBlock {
				t.Fatalf("packageSwapBlocksOldRuntime = %t, want %t", got, tc.wantBlock)
			}
		})
	}
}

func TestPackageSwapBarrierBlocksApplyDuringConcurrentSettingsWrites(t *testing.T) {
	old := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
	old.Record.UpdatedAt = time.Unix(100, 0).UTC()
	old.Record.Config = json.RawMessage(`{}`)
	var current atomic.Pointer[extension.Extension]
	current.Store(old)
	ps := &extensions{reg: extension.NewRegistry(t.TempDir(), nil, nil, 1)}
	ps.packageRevisionForDrain = func(string) *extension.Extension { return current.Load() }
	ps.holdPackageSwap("writer", old)

	stop := make(chan struct{})
	var writers sync.WaitGroup
	writers.Add(1)
	go func() {
		defer writers.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			next := *old
			next.Record = old.Record
			next.Record.UpdatedAt = old.Record.UpdatedAt.Add(time.Duration(i+1) * time.Microsecond)
			next.Record.Enabled = i%2 == 0
			next.Record.Config = json.RawMessage(fmt.Sprintf(`{"revision":%d}`, i))
			current.Store(&next)
		}
	}()
	for i := 0; i < 200; i++ {
		if p, hp := ps.applyRuntime(t.Context(), "writer", nil); p != nil || hp != nil {
			close(stop)
			writers.Wait()
			t.Fatalf("blocked applyRuntime returned runtime: p=%v hp=%v", p, hp)
		}
		if !ps.takePackageSwapBlocked("writer") {
			close(stop)
			writers.Wait()
			t.Fatalf("settings revision %v lifted the package barrier", current.Load().Record.UpdatedAt)
		}
	}
	close(stop)
	writers.Wait()
}

func TestPackageSwapCompleteRestartsBlockedManifestOnlyBuiltin(t *testing.T) {
	p := packageWriterExtension("writer", drainConnectorManifest(t, "inbox"))
	p.Manifest.Name = "Writer"
	reg := extension.NewRegistry(t.TempDir(), nil, nil, 1)
	if err := reg.AddBuiltin(p.Full, t.TempDir(), true); err != nil {
		t.Fatal(err)
	}
	var current atomic.Pointer[extension.Extension]
	current.Store(p)
	ps := newPackageDrainHarness(t, map[string]*fakePackageWriter{"writer": {}}, nil)
	ps.reg = reg
	ps.packageRevisionForDrain = func(string) *extension.Extension { return current.Load() }
	guard, err := ps.preparePackageSwap(t.Context(), []packageSwapTarget{{id: "writer", installed: p}})
	if err != nil {
		t.Fatal(err)
	}
	oldRuntime := ps.runtimeAt("writer")

	settingsOnly := *p
	settingsOnly.Record.Config = json.RawMessage(`{"secret":"changed"}`)
	settingsOnly.Record.UpdatedAt = time.Unix(200, 0).UTC()
	current.Store(&settingsOnly)
	if !ps.packageSwapBlocksOldRuntime("writer") {
		t.Fatal("a pure settings write lifted the package barrier")
	}

	approved := *p
	manifest := *p.Manifest
	manifest.Name = "Writer approved"
	approved.Full, approved.Manifest = &manifest, &manifest
	approved.Record.GrantedDigest = "granted-v2"
	approved.Record.UpdatedAt = time.Unix(201, 0).UTC()
	current.Store(&approved)
	if !ps.packageSwapBlocksOldRuntime("writer") {
		t.Fatal("a same-version manifest/grant adoption was treated as a package-identity change")
	}

	guard.Complete()
	if ps.takePackageSwapBlocked("writer") {
		t.Fatal("Complete left the blocked apply unreconciled")
	}
	if got := ps.runtimeAt("writer"); got == nil || got == oldRuntime {
		t.Fatalf("Complete did not restart the approved runtime: old=%p got=%p", oldRuntime, got)
	}
}

func TestDataDirWriterDetectionIgnoresOnlyRebuildableCache(t *testing.T) {
	dir := t.TempDir()
	if extensionDataDirHasState(filepath.Join(dir, "missing")) {
		t.Fatal("a missing data directory counts as state")
	}
	if err := os.Mkdir(filepath.Join(dir, "cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	if extensionDataDirHasState(dir) {
		t.Fatal("cache-only data directory counts as durable state")
	}
	if err := os.WriteFile(filepath.Join(dir, "checkpoint"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !extensionDataDirHasState(dir) {
		t.Fatal("a data-directory checkpoint was missed")
	}
}

func TestValidPackageDrainReceiptMutationTarget(t *testing.T) {
	for _, tc := range []struct {
		result extension.DrainResult
		want   bool
	}{
		{extension.DrainResult{Drained: true, SafeToCutover: true}, true},
		{extension.DrainResult{}, false},
		{extension.DrainResult{Drained: true}, false},
		{extension.DrainResult{SafeToCutover: true}, false},
		{extension.DrainResult{Drained: true, SafeToCutover: true, Committing: true}, false},
	} {
		if got := validPackageDrainReceipt(tc.result); got != tc.want {
			t.Fatalf("receipt %+v = %t, want %t", tc.result, got, tc.want)
		}
	}
}
