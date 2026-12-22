package extmgr

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extension/host"
	"github.com/nwverse/persona/server/internal/i18n"
)

// Package replacement has to stop every writer before the old package directory or its data can be replaced. The
// ordinary manager-roll drain is advisory: a process that does not implement drain is simply absent from its safe
// result. This file is the stricter replacement gate. It asks only the installed extensions whose manifests declare
// or imply durable writes, cursors, outbound side effects or a computer lease, and accepts only a fresh safe receipt
// from the exact host process and registry revision it is about to stop. Read-only and static extensions keep the
// existing lightweight stop path.

const (
	packageDrainReason       = "package_replace"
	packageDrainWithin       = 30 * time.Second
	packageDrainResumeWithin = 10 * time.Second
	packageDrainPollEvery    = 250 * time.Millisecond
)

var (
	errPackageDrainUnsupported = errors.New("the running program does not support drain")
	errPackageDrainNotReady    = errors.New("the running program is not ready to drain")
	errPackageDrainGeneration  = errors.New("the running program instance changed while draining")
)

// packageWriterProcess is the process operations the replacement gate needs. *host.Proc satisfies it through
// hubPackageWriter; focused tests supply a channel-controlled fake.
type packageWriterProcess interface {
	Drain(context.Context, extension.DrainParams) (extension.DrainResult, bool, error)
	Generation() uint64
	Status() (string, string)
	Stop(generation uint64) bool
}

type hubPackageWriter struct {
	hp *hubExtension
}

func (w hubPackageWriter) Drain(ctx context.Context, params extension.DrainParams) (extension.DrainResult, bool, error) {
	return w.hp.proc.Drain(ctx, params)
}

func (w hubPackageWriter) Generation() uint64 { return w.hp.proc.Generation() }

func (w hubPackageWriter) Status() (string, string) { return w.hp.proc.Status() }

func (w hubPackageWriter) Stop(generation uint64) bool {
	return w.hp.stopGeneration(generation)
}

type packageSwapTarget struct {
	id        string
	installed *extension.Extension // expected old revision; nil accepts the current snapshot
}

type packageDrainAttempt struct {
	id              string
	hp              *hubExtension
	proc            packageWriterProcess
	generation      uint64
	drainGeneration uint64 // the run that accepted drain/status; may differ after a restart
	revision        *extension.Extension
	explicitDrain   bool // the installed manifest promised drain/prepare; unsupported is then fatal
	touched         bool // the program accepted a drain RPC and may have paused admission
	inactive        bool // an uninitialized/on-demand run was cancelled before any drain call
	stopped         bool
	result          extension.DrainResult
	err             error
}

// packageSwapDrain is the set of old writers one package replacement paused or stopped. Abort resumes the paused
// processes and restarts the stopped ones; Complete hands their lifecycle to the registry change that follows a
// successful package commit.
type packageSwapDrain struct {
	ps       *extensions
	ctx      context.Context
	barriers []string
	attempts []*packageDrainAttempt
	handled  map[string]bool // Abort resumed or restarted these; the caller need not apply again
	done     bool
}

// handledRecovery says Abort already restored service (or deliberately left a newer runtime alone) for id.
func (g *packageSwapDrain) handledRecovery(id string) bool {
	return g != nil && g.handled[id]
}

func (g *packageSwapDrain) markHandled(id string) {
	if g.handled == nil {
		g.handled = map[string]bool{}
	}
	g.handled[id] = true
}

func (g *packageSwapDrain) stopped(id string) bool {
	if g == nil {
		return false
	}
	return slices.ContainsFunc(g.attempts, func(a *packageDrainAttempt) bool { return a.id == id && a.stopped })
}

// Complete disarms Abort after the package plan committed. The registry's change callback stops the old runtime and
// starts the package that replaced it.
func (g *packageSwapDrain) Complete() {
	if g == nil {
		return
	}
	ids := slices.Clone(g.barriers)
	g.releaseBarriers()
	for _, id := range ids {
		if g.ps.takePackageSwapBlocked(id) && g.ps.reg != nil {
			// The registry change callback ran while the barrier was held. Package commit is complete now, so replay
			// that apply instead of leaving a stopped writer until an unrelated settings event. This also covers a
			// same-version built-in manifest/grant adoption, which changes no package-identity field.
			g.ps.apply(g.ps.storageRuntimeContext(), id)
		}
	}
	g.done = true
}

func (g *packageSwapDrain) releaseBarriers() {
	if g == nil || g.ps == nil {
		return
	}
	for _, id := range g.barriers {
		g.ps.mu.Lock()
		delete(g.ps.packageSwaps, id)
		g.ps.mu.Unlock()
	}
	g.barriers = nil
}

// Abort restores service after the package plan failed. A process that was only paused gets resume; one already
// stopped, or whose generation became uncertain, is started again from the registry's current version. Runtime
// identity checks keep recovery from replacing a newer runtime that someone else already owns.
func (g *packageSwapDrain) Abort() {
	if g == nil || g.done {
		return
	}
	g.done = true
	barrierIDs := slices.Clone(g.barriers)
	g.releaseBarriers()
	if g.ctx == nil {
		g.ctx = context.Background()
	}
	base := context.WithoutCancel(g.ctx)
	rctx, cancel := context.WithTimeout(base, packageDrainResumeWithin)
	defer cancel()
	var restart []string
	queueRestart := func(id string) {
		if !slices.Contains(restart, id) {
			restart = append(restart, id)
		}
	}
	for _, a := range g.attempts {
		if g.ps.runtimeAt(a.id) != a.hp {
			g.markHandled(a.id) // a newer registry/runtime owner already replaced this one
			continue
		}
		if a.stopped || a.inactive {
			queueRestart(a.id)
			continue
		}
		if !a.touched {
			continue
		}
		if a.proc.Generation() != a.drainGeneration {
			queueRestart(a.id)
			continue
		}
		params := extension.DrainParams{Action: extension.DrainActionResume, Reason: packageDrainReason}
		if _, supported, err := a.proc.Drain(rctx, params); err != nil || !supported {
			if g.ps.logf != nil {
				g.ps.logf("plugin %s: resuming its old writer after the package replacement was refused: %v", a.id, err)
			}
			queueRestart(a.id)
			continue
		}
		g.markHandled(a.id)
	}
	for _, id := range restart {
		g.markHandled(id)
		if g.ps.reg == nil {
			continue // the isolated unit harness has no registry to reconcile
		}
		g.ps.apply(g.ps.storageRuntimeContext(), id)
	}
	for _, id := range barrierIDs {
		if g.ps.takePackageSwapBlocked(id) && !slices.Contains(restart, id) {
			g.markHandled(id)
			if g.ps.reg != nil {
				g.ps.apply(g.ps.storageRuntimeContext(), id)
			}
		}
	}
}

// preparePackageSwap is the shared manual and automatic upgrade/handoff gate. The caller must hold packageMu. It
// drains all stateful targets under one deadline, verifies their process generations and registry revisions while
// holding their runtime locks, and only then stops them. On any failure it resumes every process it touched and
// returns without stopping a writer.
func (ps *extensions) preparePackageSwap(ctx context.Context, targets []packageSwapTarget) (*packageSwapDrain, error) {
	g := &packageSwapDrain{ps: ps, ctx: ctx}
	byID := make(map[string]*extension.Extension, len(targets))
	for _, target := range targets {
		if target.id == "" {
			continue
		}
		expected := target.installed
		if ps.packageRevisionBound() {
			current := ps.packageRevisionSnapshot(target.id)
			if current == nil || expected != nil && !sameExtensionRevision(current, expected) {
				return nil, extension.ErrSettingsMoved
			}
			expected = current
		}
		if expected == nil || !writerDrainRequired(expected) && !ps.dataDirHasState(target.id) {
			continue
		}
		byID[target.id] = expected
	}
	for id, revision := range byID {
		ps.holdPackageSwap(id, revision)
		g.barriers = append(g.barriers, id)
	}
	slices.Sort(g.barriers)
	ids := slices.Clone(g.barriers)

	dctx, cancel := context.WithTimeout(ctx, packageDrainWithin)
	defer cancel()
	for _, id := range ids {
		unlock := ps.lockRuntime(id)
		hp := ps.runtimeAt(id)
		if hp == nil || hp.proc == nil && ps.packageWriterForDrain == nil {
			unlock()
			continue
		}
		var proc packageWriterProcess
		if ps.packageWriterForDrain != nil {
			proc = ps.packageWriterForDrain(hp)
		} else {
			proc = hubPackageWriter{hp: hp}
		}
		if proc == nil {
			unlock()
			continue
		}
		state, _ := proc.Status()
		generation := proc.Generation()
		if generation == 0 && state == host.StateRunning {
			// A running HTTP-only program has no RPC session and therefore no drain receipt or generation-bound stop.
			// Refuse the replacement instead of killing it in the middle of a request; the owner can stop it first.
			unlock()
			g.Abort()
			return nil, ps.packageDrainError(ctx, id, errPackageDrainUnsupported)
		}
		if generation == 0 || state != "" && state != host.StateRunning {
			// An on-demand or crashed run has no initialized writer. Cancelling its Proc prevents a later call from
			// lazily starting it while the package is being replaced; Abort starts the registry runtime again.
			if !proc.Stop(0) {
				unlock()
				g.Abort()
				return nil, ps.packageDrainError(ctx, id, errPackageDrainNotReady)
			}
			g.attempts = append(g.attempts, &packageDrainAttempt{
				id: id, hp: hp, proc: proc, revision: byID[id], inactive: true, stopped: true,
			})
			unlock()
			continue
		}
		g.attempts = append(g.attempts, &packageDrainAttempt{
			id: id, hp: hp, proc: proc, generation: generation, revision: byID[id], explicitDrain: packageDrainExplicit(byID[id]),
		})
		unlock()
	}

	var wg sync.WaitGroup
	for _, a := range g.attempts {
		if a.inactive {
			continue
		}
		wg.Go(func() {
			a.result, a.touched, a.drainGeneration, a.err = drainPackageWriter(dctx, a.proc, packageDrainPollEvery)
		})
	}
	wg.Wait()
	for _, a := range g.attempts { // sorted ids make the reported first failure deterministic
		if errors.Is(a.err, errPackageDrainUnsupported) && !a.explicitDrain {
			// Older installed packages predate the drain method. Their manifests did not promise it, so refusing here
			// would strand GitHub, Mail and other inferred writers on the old version forever. Keep the pre-gate stop
			// path for this one upgrade; a program that does answer drain is still held to a complete receipt below.
			if ps.logf != nil {
				ps.logf("plugin %s: installed manifest does not declare writer drain; using the legacy package-replacement stop", a.id)
			}
			a.err = nil
			continue
		}
		if a.err != nil {
			g.Abort()
			return nil, ps.packageDrainError(ctx, a.id, a.err)
		}
	}

	unlock := make([]func(), 0, len(g.attempts))
	for _, a := range g.attempts {
		unlock = append(unlock, ps.lockRuntime(a.id))
	}
	release := func() {
		for _, fn := range unlock {
			fn()
		}
	}
	for _, a := range g.attempts {
		if ps.runtimeAt(a.id) != a.hp || !ps.packageRevisionCurrent(a) {
			release()
			g.Abort()
			return nil, extension.ErrSettingsMoved
		}
		if a.inactive {
			continue
		}
		if a.proc.Generation() != a.generation {
			release()
			g.Abort()
			return nil, extension.ErrSettingsMoved
		}
		if state, _ := a.proc.Status(); state != "" && state != host.StateRunning {
			release()
			g.Abort()
			return nil, ps.packageDrainError(ctx, a.id, errPackageDrainNotReady)
		}
	}
	for _, a := range g.attempts {
		if !a.inactive && !a.proc.Stop(a.generation) {
			release()
			g.Abort()
			return nil, ps.packageDrainError(ctx, a.id, errPackageDrainGeneration)
		}
		a.stopped = true
	}
	release()
	return g, nil
}

func (ps *extensions) packageRevisionBound() bool {
	return ps.reg != nil || ps.packageRevisionForDrain != nil
}

func (ps *extensions) packageRevisionSnapshot(id string) *extension.Extension {
	if ps.packageRevisionForDrain != nil {
		return ps.packageRevisionForDrain(id)
	}
	if ps.reg == nil {
		return nil
	}
	return ps.reg.SnapshotExact(id)
}

func (ps *extensions) packageRevisionCurrent(a *packageDrainAttempt) bool {
	return ps.packageRevisionMatches(a.id, a.revision)
}

func (ps *extensions) packageRevisionMatches(id string, revision *extension.Extension) bool {
	return !ps.packageRevisionBound() || sameExtensionRevision(ps.packageRevisionSnapshot(id), revision)
}

func (ps *extensions) holdPackageSwap(id string, revision *extension.Extension) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.packageSwaps == nil {
		ps.packageSwaps = map[string]*extension.Extension{}
	}
	ps.packageSwaps[id] = revision
}

// packageSwapBlocksOldRuntime reports whether applyRuntime must leave the stopped old generation alone. A registry
// snapshot at a different revision is the committed replacement and is allowed to start.
func (ps *extensions) packageSwapBlocksOldRuntime(id string) bool {
	ps.mu.Lock()
	revision, held := ps.packageSwaps[id]
	ps.mu.Unlock()
	if !held {
		return false
	}
	if ps.packageRevisionBound() {
		current := ps.packageRevisionSnapshot(id)
		if current == nil || !sameExtensionPackage(current, revision) {
			return false
		}
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	// Recheck under the same lock Abort uses to release the barrier. If Abort won, this apply proceeds instead of
	// recording a late blocked marker and returning with the old runtime unrestored.
	if currentRevision, stillHeld := ps.packageSwaps[id]; !stillHeld || currentRevision != revision {
		return false
	}
	if ps.packageSwapBlocked == nil {
		ps.packageSwapBlocked = map[string]bool{}
	}
	ps.packageSwapBlocked[id] = true
	return true
}

// sameExtensionPackage compares the installed package itself. Settings, secrets and contribution switches advance
// UpdatedAt or change Config/Enabled without replacing the directory, so they must not lift the old-runtime barrier.
// An upgrade, provenance rebind, built-in handoff or package fingerprint change does.
func sameExtensionPackage(a, b *extension.Extension) bool {
	if a == nil || b == nil {
		return false
	}
	ar, br := a.Record, b.Record
	return ar.ID == br.ID && ar.StorageID == br.StorageID && ar.Version == br.Version &&
		ar.PreviousVersion == br.PreviousVersion && ar.Source == br.Source && ar.Origin == br.Origin &&
		ar.PackageDigest == br.PackageDigest && ar.InstalledAt.Equal(br.InstalledAt) && a.Dir == b.Dir
}

// packageDrainExplicit reports whether the installed manifest promised lifecycle draining. Only that promise makes an
// unsupported method a defect; inferred requirements also cover old packages from before the method existed.
func packageDrainExplicit(p *extension.Extension) bool {
	return p != nil && p.Manifest != nil && (p.Manifest.WriterDrainRequired() || p.Manifest.UpgradePrepare())
}

func (ps *extensions) takePackageSwapBlocked(id string) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	blocked := ps.packageSwapBlocked[id]
	delete(ps.packageSwapBlocked, id)
	return blocked
}

// dataDirHasState is the generic persistence signal for programs that write their own data directory without a
// storage permission, connector or node declaration. Top-level cache/ is rebuildable and does not count. An
// unreadable directory is treated as possible state rather than silently allowing the replacement.
func (ps *extensions) dataDirHasState(id string) bool {
	if ps.reg == nil {
		return false
	}
	return extensionDataDirHasState(ps.reg.DataDir(id))
}

func extensionDataDirHasState(dir string) bool {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if entry.Name() != "cache" {
			return true
		}
	}
	return false
}

func (ps *extensions) packageDrainError(ctx context.Context, id string, err error) error {
	if errors.Is(err, extension.ErrSettingsMoved) {
		return extension.ErrSettingsMoved
	}
	why := err.Error()
	if id != "" {
		why = id + ": " + why
	}
	return packageDrainFailure{
		message: i18n.Err("hub-extension_autoupgrade.drain_failed", i18n.Args{"why": why}),
		cause:   err,
	}
}

// packageDrainFailure keeps the localized owner-facing message and the sentinel cause for tests and callers that
// distinguish a timeout, an unsupported program or a changed process generation.
type packageDrainFailure struct {
	message error
	cause   error
}

func (e packageDrainFailure) Error() string { return e.message.Error() }
func (e packageDrainFailure) Unwrap() error { return e.cause }

// drainPackageWriter sends drain once and then status until the program admits that no write, commit or stream is
// active. The returned touched flag stays true once any drain/status call was accepted, and generation is the run
// that answered, so Abort resumes exactly the process this gate paused even if the context later expired.
func drainPackageWriter(ctx context.Context, proc packageWriterProcess, poll time.Duration) (result extension.DrainResult, touched bool, generation uint64, err error) {
	generation = proc.Generation()
	params := extension.DrainParams{Action: extension.DrainActionDrain, Reason: packageDrainReason}
	for {
		if err = ctx.Err(); err != nil {
			return result, touched, generation, err
		}
		if deadline, ok := ctx.Deadline(); ok {
			params.TimeoutMS = max(1, int(time.Until(deadline).Milliseconds()))
		}
		var supported bool
		result, supported, err = proc.Drain(ctx, params)
		if supported {
			touched = true
		}
		if err != nil {
			return result, touched, generation, err
		}
		if !supported {
			return result, false, generation, errPackageDrainUnsupported
		}
		if proc.Generation() != generation {
			return result, touched, generation, errPackageDrainGeneration
		}
		if validPackageDrainReceipt(result) {
			return result, touched, generation, nil
		}
		params.Action = extension.DrainActionStatus
		if err = waitForPackageDrainPoll(ctx, poll); err != nil {
			return result, touched, generation, err
		}
	}
}

// validPackageDrainReceipt is the strict predicate: an omitted/zero result, an unsupported program, an unfinished
// commit or any still-active stream is not permission to replace the package.
func validPackageDrainReceipt(result extension.DrainResult) bool {
	return result.Drained && result.SafeToCutover && !result.Committing
}

func waitForPackageDrainPoll(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// writerDrainRequired distinguishes durable writers from static pages, read-only tools and HTTP-only contributions.
// The list uses generic manifest capabilities only; no extension ID or vendor belongs here.
func writerDrainRequired(p *extension.Extension) bool {
	if p == nil || p.Manifest == nil {
		return false
	}
	m := p.Manifest
	if m.WriterDrainRequired() || m.UpgradePrepare() || m.Permissions.Storage != nil || m.NodeProgram() != nil ||
		len(m.Channels()) > 0 || len(m.Items("memory_sources")) > 0 {
		return true
	}
	for _, c := range m.Connectors() {
		if connectorNeedsWriterDrain(c) {
			return true
		}
	}
	for _, tool := range m.MCPTools() {
		// The schema closes access to read/write/mixed. Treat any missing or unknown value as a possible writer too;
		// only an explicit read tool is safe on the lightweight stop path.
		if tool.Access != wire.MCPToolAccessRead {
			return true
		}
	}
	return apiNeedsWriterDrain(m)
}

// apiNeedsWriterDrain treats an unrestricted API prefix or any mutating route as a possible persistent writer. A
// manifest that limits its API to GET/HEAD routes is the explicit read-only case.
func apiNeedsWriterDrain(m *extension.Manifest) bool {
	for _, api := range m.APIs() {
		if len(api.Routes) == 0 {
			return true
		}
		for _, route := range api.Routes {
			method, _, ok := strings.Cut(route, " ")
			if !ok || method != "GET" && method != "HEAD" {
				return true
			}
		}
	}
	return false
}

func connectorNeedsWriterDrain(c extension.ConnectorItem) bool {
	if c.SendsAsUser || len(c.WritePolicies) > 0 {
		return true
	}
	for _, raw := range c.Capabilities {
		switch connectorwire.Capability(raw) {
		case connectorwire.CapActions,
			connectorwire.CapArchive,
			connectorwire.CapEvents,
			connectorwire.CapGroup,
			connectorwire.CapInbox,
			connectorwire.CapInboxVisibility,
			connectorwire.CapMeta,
			connectorwire.CapOutboundSend,
			connectorwire.CapRecall,
			connectorwire.CapSettle:
			return true
		}
	}
	return false
}

// packageSwapTargets gathers the installed IDs a manual plan replaces: the requested upgrade plus bundle members
// whose staged previews are upgrades or renames. New installs have no current record and are not drained.
func (ps *extensions) packageSwapTargets(mainID string, main *extension.Preview, refs []bundleRef) []packageSwapTarget {
	if ps.reg == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []packageSwapTarget
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		p := ps.reg.SnapshotExact(id)
		if p == nil {
			return
		}
		seen[id] = true
		out = append(out, packageSwapTarget{id: id, installed: p})
	}
	add(mainID)
	var addPreview func(pv *extension.Preview)
	addPreview = func(pv *extension.Preview) {
		if pv == nil {
			return
		}
		id := pv.RenameFrom
		if id == "" && (pv.Upgrade || main == pv) && pv.Manifest != nil {
			id = pv.Manifest.ID
		}
		if id != "" && (pv.Upgrade || pv.RenameFrom != "" || main == pv) {
			add(id)
		}
		for _, bundled := range pv.Bundle {
			addPreview(bundled)
		}
	}
	addPreview(main)
	for _, ref := range refs {
		addPreview(ps.reg.PreviewOf(ref.PreviewID))
	}
	slices.SortFunc(out, func(a, b packageSwapTarget) int { return cmp.Compare(a.id, b.id) })
	return out
}
