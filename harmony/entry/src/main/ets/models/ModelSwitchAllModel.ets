/**
 * `@ObservedV2` state machine for Settings › Models › Switch all models & direction lead pins
 * (`#33671`, `#33740`, `#33872`, `#34578`, `#34598`).
 * Mirrors `apple/Persona/Views/Settings/ModelSwitchAllModel.swift` with explicit fences:
 * - `sourcesGeneration`: invalidated on new source load, `close()`, or owner change.
 * - `previewGeneration`: invalidated on choice change, pin mutation, catalog revision change, `close()`, or owner change.
 * - `catalogMetaGeneration`: invalidated on new catalog metadata fetch or owner change.
 * - `pinGeneration`: invalidated on new pin/pick count fetch or owner change.
 * - `ownerGeneration`: invalidated ONLY on Manager/scope/connection change.
 * - `activeMutationToken` / `activePinMutationToken`: own in-flight Apply, Undo, and pin locks;
 *   Apply and Undo locks and committed receipts survive `close()` (#34578) and never close a reopened page (#34598).
 */
import type { ClientModel } from './ClientModel';
import { Wire } from './Wire';
import { supportedInterfaceLocale } from '../core/ClientLocale';
import { INTEGRATIONS_MANAGER_HEADER } from '../core/IntegrationsV2';
import { HttpFailure } from '../platform/HubTransport';
import type {
  ModelConversationPicks,
  ModelInheritanceCatalogMeta,
  ModelOverrideScopeView,
  ModelOverrideResetResultView,
  ModelOverrideRestoreResultView,
  ModelPurposeInheritanceView,
  PinnedTargetCounts,
  ModelDirectionLead,
  ModelDirectionPin,
  ModelDirectionPins,
  ModelSwitchAllSummary,
  ModelSwitchSkippedEntry,
  ModelSwitchSource,
  ModelSwitchSourceModel,
  ModelSwitchSourceTarget,
  ModelSwitchSourcesSnapshot
} from '../core/ModelSwitchAll';
import {
  buildFollowAcrossAgentsRequest,
  buildModelDirectionPinRequest,
  buildModelOverrideResetRequest,
  parseFollowAcrossAgents,
  parseModelOverrideResetResult,
  parseModelOverrideRestoreResult,
  buildModelOverrideRestoreRequest,
  buildModelSwitchAllRequest,
  canApplyModelSwitchResult,
  countPinnedTargets,
  isBalancedSelectionValid,
  isSwitchAllUndoAvailable,
  parseModelConversationPicks,
  parseModelDirectionPins,
  parseModelInheritanceCatalog,
  parseModelSwitchAllResult,
  parseModelSwitchSources,
  partitionModelSwitchSkipsDetailed,
  requiresLegacyBackgroundSwitchConfirm
} from '../core/ModelSwitchAll';

export type ModelSwitchAllMode = 'single' | 'balanced';
export type ModelSwitchAllBusy = '' | 'preview' | 'apply' | 'undo' | 'resetPreview' | 'reset' | 'restore' | 'across';

export interface ModelSwitchBalancedPick {
  readonly provider: string;
  readonly model: string;
}

export interface ModelSwitchDirectionLeadRow {
  readonly directionId: string;
  readonly title: string;
  readonly pin: ModelDirectionPin | null;
  readonly ownerGeneration: number;
}

@ObservedV2
export class ModelSwitchAllModel {
  @Trace sources: ModelSwitchSource[] = [];
  @Trace sourcesLoaded: boolean = false;
  @Trace balancedSupported: boolean = false;
  @Trace backgroundOptInSupported: boolean = false;
  @Trace inheritanceRevision: string = '';
  @Trace catalog: ModelInheritanceCatalogMeta | null = null;
  @Trace resetPreview: ModelOverrideResetResultView | null = null;
  @Trace resetResult: ModelOverrideResetResultView | null = null;
  @Trace restoreResult: ModelOverrideRestoreResultView | null = null;
  @Trace resetError: string = '';
  @Trace followAcross: boolean | null = null;
  @Trace segmentsOff: boolean = false;
  @Trace conversationsExpanded: boolean = false;
  private acrossGeneration: number = 0;
  private resetGeneration: number = 0;
  private resetScope: ModelOverrideScopeView | null = null;
  @Trace switchAllSupported: boolean = false;
  @Trace unavailable: boolean = false;
  @Trace loadingSources: boolean = false;

  @Trace mode: ModelSwitchAllMode = 'single';
  @Trace provider: string = '';
  @Trace sourceExplicitlySelected: boolean = false;
  @Trace model: string = '';
  @Trace effort: string = '';
  @Trace balancedPicks: ModelSwitchBalancedPick[] = [];

  @Trace includeBackground: boolean = false;
  @Trace legacyBackgroundConfirmed: boolean = false;
  @Trace includeOverrides: boolean = false;
  @Trace includeTiers: boolean = false;
  @Trace replaceBalancedTiers: boolean = false;
  @Trace tiersOnly: boolean = false;
  @Trace clearRoutines: boolean = false;
  @Trace followDefaults: boolean = false;

  @Trace pins: ModelDirectionPins | null = null;
  @Trace picks: ModelConversationPicks | null = null;
  @Trace pinnedDirectionsCount: number = 0;
  @Trace pinnedConversationsCount: number = 0;
  @Trace directionLeadRows: ModelSwitchDirectionLeadRow[] = [];
  @Trace pinBusyId: string = '';
  @Trace pinError: string = '';
  @Trace pinLoadError: string = '';
  @Trace pinNotice: string = '';

  @Trace preview: ModelSwitchAllSummary | null = null;
  @Trace previewRevision: string = '';
  @Trace previewBackgroundSkips: ModelSwitchSkippedEntry[] = [];
  @Trace previewPinnedSkips: ModelSwitchSkippedEntry[] = [];
  @Trace previewOtherSkips: ModelSwitchSkippedEntry[] = [];

  @Trace applied: ModelSwitchAllSummary | null = null;
  @Trace undone: boolean = false;
  @Trace busy: ModelSwitchAllBusy = '';
  @Trace error: string = '';
  @Trace applyError: string = '';
  @Trace undoError: string = '';

  private ownerKey: string = '';
  private clientGeneration: number = -1;
  private sourcesGeneration: number = 0;
  private previewGeneration: number = 0;
  private previewInFlight: boolean = false;
  private inFlightPreviewRevision: string = '';
  private nextMutationToken: number = 0;
  private activeMutationToken: number = 0;
  @Trace private activeMutationKind: ModelSwitchAllBusy = '';
  private nextPinMutationToken: number = 0;
  private activePinMutationToken: number = 0;
  private ownerGeneration: number = 0;
  private pinGeneration: number = 0;
  private catalogMetaGeneration: number = 0;

  private computeOwnerKey(client: ClientModel): string {
    const manager = (client.profile.manager || client.rosterDefaultId || '').trim();
    return client.scope() + '|' + manager;
  }

  private extraHeaders(client: ClientModel): Record<string, string> | undefined {
    const manager = (client.profile.manager || client.rosterDefaultId || '').trim();
    const language = (client.language || '').trim();
    let headers: Record<string, string> | undefined = undefined;
    if (manager) {
      headers = {};
      headers[INTEGRATIONS_MANAGER_HEADER] = manager;
    }
    if (language && language !== 'default') {
      if (!headers) headers = {};
      headers['Accept-Language'] = supportedInterfaceLocale(language);
    }
    return headers;
  }

  syncOwner(client: ClientModel): void {
    const nextKey = this.computeOwnerKey(client);
    const nextGen = client.connectionGeneration();
    if (this.ownerKey === nextKey && this.clientGeneration === nextGen) return;
    this.ownerKey = nextKey;
    this.clientGeneration = nextGen;
    this.resetForOwnerChange();
  }

  private syncBusy(): void {
    if (this.activeMutationKind !== '') {
      this.busy = this.activeMutationKind;
    } else if (this.previewInFlight) {
      this.busy = 'preview';
    } else {
      this.busy = '';
    }
  }

  private clearUndoReceipt(): void {
    if (this.applied === null) return;
    this.applied = {
      dryRun: this.applied.dryRun,
      applied: this.applied.applied,
      revision: this.applied.revision,
      changesCount: this.applied.changesCount,
      skipped: this.applied.skipped,
      undoReceipt: '',
      changes: this.applied.changes,
      conversations: this.applied.conversations,
      willCreateProfile: this.applied.willCreateProfile,
      createdProfile: this.applied.createdProfile,
      activeProfileName: this.applied.activeProfileName
    };
  }

  resetForOwnerChange(): void {
    this.previewGeneration += 1;
    this.previewInFlight = false;
    this.inFlightPreviewRevision = '';
    this.activeMutationToken = 0;
    this.activeMutationKind = '';
    this.activePinMutationToken = 0;
    this.sourcesGeneration += 1;
    this.ownerGeneration += 1;
    this.pinGeneration += 1;
    this.catalogMetaGeneration += 1;
    this.sources = [];
    this.sourcesLoaded = false;
    this.balancedSupported = false;
    this.backgroundOptInSupported = false;
    this.inheritanceRevision = '';
    this.catalog = null;
    this.clearResetPreview();
    this.resetResult = null;
    this.restoreResult = null;
    this.resetError = '';
    this.acrossGeneration += 1;
    this.followAcross = null;
    this.segmentsOff = false;
    this.switchAllSupported = false;
    this.unavailable = false;
    this.loadingSources = false;
    this.mode = 'single';
    this.provider = '';
    this.sourceExplicitlySelected = false;
    this.model = '';
    this.effort = '';
    this.balancedPicks = [];
    this.includeBackground = false;
    this.legacyBackgroundConfirmed = false;
    this.includeOverrides = false;
    this.includeTiers = false;
    this.replaceBalancedTiers = false;
    this.tiersOnly = false;
    this.clearRoutines = false;
    this.followDefaults = false;
    this.pins = null;
    this.picks = null;
    this.pinnedDirectionsCount = 0;
    this.pinnedConversationsCount = 0;
    this.directionLeadRows = [];
    this.pinBusyId = '';
    this.pinError = '';
    this.pinLoadError = '';
    this.pinNotice = '';
    this.applied = null;
    this.undone = false;
    this.applyError = '';
    this.undoError = '';
    this.invalidatePreview();
  }

  /**
   * Dismissing/collapsing the panel invalidates outstanding previews and source loads,
   * clears legacy background confirmation, and resets `loadingSources` so reopening
   * reloads cleanly (#33872). In-flight Apply and Undo locks and committed receipts survive (#34578).
   */
  close(): void {
    this.clearResetPreview();
    this.legacyBackgroundConfirmed = false;
    this.sourcesGeneration += 1;
    this.loadingSources = false;
    this.invalidatePreview();
  }

  private invalidatePreview(): void {
    this.conversationsExpanded = false;
    this.previewGeneration += 1;
    this.previewInFlight = false;
    this.inFlightPreviewRevision = '';
    this.preview = null;
    this.previewRevision = '';
    this.previewBackgroundSkips = [];
    this.previewPinnedSkips = [];
    this.previewOtherSkips = [];
    this.error = '';
    this.syncBusy();
  }

  choicesLocked(): boolean {
    const busyApplyOrUndo = this.busy === 'apply' || this.busy === 'undo';
    const mutatingKind = this.activeMutationKind !== '';
    const pinBusy = this.pinBusyId !== '';
    return busyApplyOrUndo || mutatingKind || pinBusy;
  }

  canMutatePins(): boolean {
    return !this.choicesLocked();
  }

  eligibleSelectedPinTarget(): ModelSwitchSource | null {
    if (!this.sourcesLoaded || !this.sourceExplicitlySelected || this.isBalanced()) return null;
    const src = this.selectedSource();
    if (!src || !src.provider.startsWith('launcher.') || src.health === 'down') return null;
    return src;
  }

  canCreateDirectionPin(): boolean {
    const mutating = this.choicesLocked();
    const target = this.eligibleSelectedPinTarget();
    return !mutating && target !== null;
  }

  isBalanced(): boolean {
    return this.balancedSupported && this.mode === 'balanced';
  }

  selectedSource(): ModelSwitchSource | null {
    for (let i = 0; i < this.sources.length; i += 1) {
      if (this.sources[i].provider === this.provider) return this.sources[i];
    }
    return null;
  }

  availableModels(): ModelSwitchSourceModel[] {
    const src = this.selectedSource();
    return src ? src.models.slice() : [];
  }

  availableEfforts(): string[] {
    const models = this.availableModels();
    for (let i = 0; i < models.length; i += 1) {
      if (models[i].id === this.model) return models[i].efforts.slice();
    }
    return [];
  }

  pinSources(): ModelSwitchSource[] {
    return this.sources.filter((s: ModelSwitchSource) => s.provider.startsWith('launcher.') && s.health !== 'down');
  }

  needsLegacyBackgroundConfirmation(): boolean {
    if (!this.sourcesLoaded) return false;
    const snap: ModelSwitchSourcesSnapshot = {
      sources: this.sources,
      balanced: this.balancedSupported,
      backgroundOptIn: this.backgroundOptInSupported
    };
    return requiresLegacyBackgroundSwitchConfirm(snap, this.tiersOnly);
  }

  canPreview(): boolean {
    const locked = this.choicesLocked();
    const balanced = this.isBalanced();
    const provider = this.provider.trim();
    if (locked) return false;
    if (balanced) {
      const targets: ModelSwitchSourceTarget[] = this.balancedPicks.map((p: ModelSwitchBalancedPick): ModelSwitchSourceTarget => ({
        provider: p.provider,
        model: p.model || undefined
      }));
      return isBalancedSelectionValid(this.sources, targets);
    }
    return provider.length > 0;
  }

  canApply(): boolean {
    const locked = this.choicesLocked();
    const previewRev = this.previewRevision;
    const inhRev = this.inheritanceRevision;
    const busyState = this.busy;
    const canPrev = this.canPreview();
    if (locked || !previewRev) return false;
    if (inhRev && inhRev !== previewRev) return false;
    return canApplyModelSwitchResult(
      this.preview,
      canPrev,
      this.needsLegacyBackgroundConfirmation(),
      this.legacyBackgroundConfirmed,
      busyState
    );
  }

  canUndo(): boolean {
    const locked = this.choicesLocked();
    const busyState = this.busy;
    const applied = this.applied;
    return !locked &&
      busyState === '' &&
      applied !== null &&
      isSwitchAllUndoAvailable(applied.undoReceipt, applied.applied);
  }

  private sourcesSnapshot(): ModelSwitchSourcesSnapshot {
    return {
      sources: this.sources,
      balanced: this.balancedSupported,
      backgroundOptIn: this.backgroundOptInSupported
    };
  }

  private pinnedTargetSignature(
    pins: ModelDirectionPins | null,
    picks: ModelConversationPicks | null
  ): string {
    const activeLeads: Map<string, boolean> | null = pins && pins.hasLeadsField ? new Map<string, boolean>() : null;
    if (activeLeads !== null && pins) {
      for (let i = 0; i < pins.leads.length; i += 1) {
        activeLeads.set(pins.leads[i].directionId, true);
      }
    }
    const dirSet: Map<string, boolean> = new Map<string, boolean>();
    const dirIds: string[] = [];
    if (pins) {
      for (let i = 0; i < pins.pins.length; i += 1) {
        const id = pins.pins[i].directionId;
        if ((activeLeads === null || activeLeads.has(id)) && !dirSet.has(id)) {
          dirSet.set(id, true);
          dirIds.push(id);
        }
      }
    }
    dirIds.sort((a: string, b: string): number => (a < b ? -1 : (a > b ? 1 : 0)));
    const convSet: Map<string, boolean> = new Map<string, boolean>();
    const convKeys: string[] = [];
    if (picks) {
      for (let i = 0; i < picks.conversations.length; i += 1) {
        const pick = picks.conversations[i];
        if (!pick.pinned || dirSet.has(pick.sessionId)) continue;
        const key = encodeURIComponent(pick.machineId) + ':' + encodeURIComponent(pick.sessionId);
        if (!convSet.has(key)) {
          convSet.set(key, true);
          convKeys.push(key);
        }
      }
    }
    convKeys.sort((a: string, b: string): number => (a < b ? -1 : (a > b ? 1 : 0)));
    const encodedDirs: string[] = [];
    for (let i = 0; i < dirIds.length; i += 1) {
      encodedDirs.push(encodeURIComponent(dirIds[i]));
    }
    return encodedDirs.join(',') + '|' + convKeys.join(',');
  }

  private rebuildPinState(): void {
    const counts = countPinnedTargets(this.pins, this.picks);
    this.pinnedDirectionsCount = counts.directions;
    this.pinnedConversationsCount = counts.conversations;
    const pinByDir: Map<string, ModelDirectionPin> = new Map<string, ModelDirectionPin>();
    if (this.pins) {
      for (let i = 0; i < this.pins.pins.length; i += 1) {
        pinByDir.set(this.pins.pins[i].directionId, this.pins.pins[i]);
      }
    }
    const rows: ModelSwitchDirectionLeadRow[] = [];
    const leads: readonly ModelDirectionLead[] = this.pins ? this.pins.leads : [];
    for (let i = 0; i < leads.length; i += 1) {
      const lead = leads[i];
      rows.push({
        directionId: lead.directionId,
        title: lead.title,
        pin: pinByDir.get(lead.directionId) ?? null,
        ownerGeneration: this.ownerGeneration
      });
    }
    this.directionLeadRows = rows;
  }

  async loadAll(client: ClientModel, force: boolean = false): Promise<void> {
    this.syncOwner(client);
    await Promise.all([
      this.loadSources(client, force),
      this.loadPinCounts(client)
    ]);
  }

  async loadCatalogMeta(client: ClientModel): Promise<boolean> {
    this.syncOwner(client);
    const gen = ++this.catalogMetaGeneration;
    const ownerGen = this.ownerGeneration;
    const headers = this.extraHeaders(client);
    try {
      const res = await client.repo().call(
        '/api/v1/model-config?view=inheritance',
        'GET',
        undefined,
        '',
        undefined,
        false,
        undefined,
        false,
        undefined,
        headers
      );
      if (this.catalogMetaGeneration !== gen || !this.sameOwner(client, ownerGen)) return false;
      const inh = parseModelInheritanceCatalog(res);
      this.catalog = inh;
      if (!inh?.overrideWrites || inh.overridesRevision !== this.inheritanceRevision) this.clearResetPreview();
      const nextRev = inh ? inh.overridesRevision : '';
      if ((this.previewRevision && nextRev !== this.previewRevision) ||
        (this.previewInFlight && this.inFlightPreviewRevision && nextRev !== this.inFlightPreviewRevision)) {
        this.invalidatePreview();
      }
      this.inheritanceRevision = nextRev;
      this.switchAllSupported = inh ? inh.switchAll : false;
      return this.switchAllSupported;
    } catch (e) {
      if (this.catalogMetaGeneration !== gen || !this.sameOwner(client, ownerGen)) return false;
      if ((e instanceof HttpFailure && (e.status === 404 || e.status === 403)) || !this.inheritanceRevision) {
        this.switchAllSupported = false;
        this.catalog = null;
        this.clearResetPreview();
      }
      return false;
    }
  }

  willSkip(): PinnedTargetCounts {
    return { directions: this.pinnedDirectionsCount, conversations: this.followDefaults ? this.pinnedConversationsCount : 0 };
  }

  purposeName(id: string): string {
    return this.catalog?.purposes.find((row: ModelPurposeInheritanceView) => row.id === id)?.name || id;
  }

  private sameOwner(client: ClientModel, generation: number): boolean {
    return this.ownerGeneration === generation && this.ownerKey === this.computeOwnerKey(client) &&
      this.clientGeneration === client.connectionGeneration();
  }

  // This preference is saved separately and must never be included in a strict Switch-All body.
  async loadFollowAcross(client: ClientModel): Promise<void> {
    this.syncOwner(client);
    if (this.activeMutationKind === 'across') return;
    const generation = ++this.acrossGeneration;
    const owner = this.ownerGeneration;
    const headers = this.extraHeaders(client);
    const manager = headers?.[INTEGRATIONS_MANAGER_HEADER] || '';
    // A transient miss (null) says nothing about the last snapshot. Only an explicit
    // denial or missing endpoint (undefined) withdraws that endpoint's preference.
    const read = async (path: string): Promise<Record<string, Object> | null | undefined> => {
      try {
        return await client.repo().call(path, 'GET', undefined, '', undefined, false, undefined, false, undefined, headers);
      } catch (e) {
        return e instanceof HttpFailure && (e.status === 403 || e.status === 404) ? undefined : null;
      }
    };
    const result = await Promise.all([read('/api/v1/assistant'), read('/api/v1/assistant/segments')]);
    if (!this.sameOwner(client, owner) || generation !== this.acrossGeneration) return;
    const assistant = result[0];
    const segments = result[1];
    let next = this.followAcross;
    if (assistant === undefined) next = null;
    else if (assistant !== null) next = parseFollowAcrossAgents(assistant, manager) ?? next;
    let segmentsOff = this.segmentsOff;
    const enabled = segments?.['enabled'];
    if (segments === undefined) segmentsOff = false;
    else if (typeof enabled === 'boolean') segmentsOff = !enabled;
    if (next !== this.followAcross || segmentsOff !== this.segmentsOff) this.invalidatePreview();
    this.followAcross = next;
    this.segmentsOff = segmentsOff;
  }

  async saveFollowAcross(client: ClientModel, on: boolean): Promise<boolean> {
    this.syncOwner(client);
    if (this.followAcross === null || this.followAcross === on || this.choicesLocked()) return false;
    const owner = this.ownerGeneration;
    const headers = this.extraHeaders(client);
    const manager = headers?.[INTEGRATIONS_MANAGER_HEADER] || '';
    const before = this.followAcross;
    this.acrossGeneration += 1;
    this.activeMutationKind = 'across';
    this.followAcross = on;
    this.invalidatePreview();
    try {
      const saved = await client.repo().call('/api/v1/assistant', 'PUT', buildFollowAcrossAgentsRequest(on), '',
        (): boolean => this.sameOwner(client, owner), false, undefined, false, undefined, headers);
      if (!this.sameOwner(client, owner)) return false;
      if (parseFollowAcrossAgents(saved, manager) !== on) throw new Error('request_failed');
      return true;
    } catch (e) {
      if (this.sameOwner(client, owner)) {
        this.followAcross = before;
        this.error = 'request_failed';
      }
      return false;
    } finally {
      if (this.ownerGeneration === owner) {
        this.activeMutationKind = '';
        this.syncBusy();
      }
    }
  }

  clearResetPreview(): void {
    this.resetGeneration += 1;
    this.resetPreview = null;
    this.resetScope = null;
  }

  canWriteOverrides(): boolean {
    return this.catalog?.overrideWrites === true && this.catalog.overridesRevision === this.inheritanceRevision &&
      this.busy === '' && !this.choicesLocked();
  }

  async previewReset(client: ClientModel, scope: ModelOverrideScopeView): Promise<boolean> {
    this.syncOwner(client);
    if (!this.canWriteOverrides()) return false;
    this.clearResetPreview();
    const snapshot: ModelOverrideScopeView = { kind: scope.kind, id: scope.id };
    return this.submitOverrides(client, 'resetPreview', snapshot);
  }

  async applyReset(client: ClientModel): Promise<boolean> {
    this.syncOwner(client);
    if (!this.canWriteOverrides() || !this.resetScope || !this.resetPreview || !this.resetPreview.planned.length ||
      this.resetPreview.revision !== this.inheritanceRevision) return false;
    return this.submitOverrides(client, 'reset', this.resetScope);
  }

  canUndoReset(): boolean {
    // Restore is receipt-bound, not revision-bound. A transient catalog read failure must not strand it.
    return this.catalog?.overrideWrites === true && !!this.resetResult?.undoReceipt && this.busy === '' && !this.choicesLocked();
  }

  async undoReset(client: ClientModel): Promise<boolean> {
    this.syncOwner(client);
    if (!this.canUndoReset()) return false;
    return this.submitOverrides(client, 'restore', null);
  }

  // Bind the review and its write to one scope and revision. Collapse discards reviews, not committed receipts.
  private async submitOverrides(client: ClientModel, kind: 'resetPreview' | 'reset' | 'restore',
    scope: ModelOverrideScopeView | null): Promise<boolean> {
    const owner = this.ownerGeneration;
    const revision = this.inheritanceRevision;
    const generation = this.resetGeneration;
    const preview = kind === 'resetPreview';
    const body = scope ? buildModelOverrideResetRequest(scope, revision, preview) :
      buildModelOverrideRestoreRequest(this.resetResult?.undoReceipt || '');
    if (!body) return false;
    const path = kind === 'restore' ? '/api/v1/model-config/overrides/restore' : '/api/v1/model-config/overrides/reset';
    this.activeMutationKind = kind;
    this.resetError = '';
    this.syncBusy();
    if (!preview) {
      this.clearResetPreview();
      this.invalidatePreview();
      this.catalogMetaGeneration += 1;
    }
    try {
      const res = await client.repo().call(path, 'POST', body, '', (): boolean => this.sameOwner(client, owner) &&
        this.catalog?.overrideWrites === true && this.inheritanceRevision === revision,
        false, undefined, false, undefined, this.extraHeaders(client));
      if (!this.sameOwner(client, owner) || (preview && generation !== this.resetGeneration)) return false;
      if (kind === 'restore') {
        const restored = parseModelOverrideRestoreResult(res);
        if (!restored) throw new Error('request_failed');
        this.restoreResult = restored;
        this.resetResult = null;
        this.inheritanceRevision = restored.revision;
      } else {
        const result = parseModelOverrideResetResult(res);
        if (!result) throw new Error('request_failed');
        if (preview) {
          if (result.revision !== revision || result.applied.length || result.undoReceipt) throw new Error('request_failed');
          this.resetScope = scope;
          this.resetPreview = result;
          return true;
        }
        this.inheritanceRevision = result.revision;
        if (result.applied.length || !this.resetResult?.undoReceipt) this.resetResult = result;
        this.restoreResult = null;
      }
      await this.loadCatalogMeta(client);
      return this.sameOwner(client, owner);
    } catch (e) {
      if (!this.sameOwner(client, owner) || (preview && generation !== this.resetGeneration)) return false;
      const status = e instanceof HttpFailure ? e.status : 0;
      if (kind === 'restore' && (status === 409 || status === 410)) {
        this.resetResult = null;
        this.resetError = status === 410 ? 'wave61_switch_all_undo_expired' : 'wave61_switch_all_undo_conflict';
      } else {
        this.resetError = status === 409 ? 'wave61_switch_all_conflict' :
          (e instanceof HttpFailure && e.userMessage ? e.userMessage : 'request_failed');
      }
      if (status === 409 || !preview) await this.loadCatalogMeta(client);
      return false;
    } finally {
      if (this.ownerGeneration === owner) {
        this.activeMutationKind = '';
        this.syncBusy();
      }
    }
  }

  async loadSources(client: ClientModel, force: boolean = false): Promise<void> {
    this.syncOwner(client);
    if (!force && this.sourcesLoaded) return;
    if (this.loadingSources) return;
    this.legacyBackgroundConfirmed = false;
    this.invalidatePreview();
    const gen = ++this.sourcesGeneration;
    const ownerGen = this.ownerGeneration;
    const headers = this.extraHeaders(client);
    this.loadingSources = true;
    try {
      const res = await client.repo().call(
        '/api/v1/model-config/switch-sources',
        'GET',
        undefined,
        '',
        undefined,
        false,
        undefined,
        false,
        undefined,
        headers
      );
      if (this.sourcesGeneration !== gen || this.ownerGeneration !== ownerGen) return;
      const parsed = parseModelSwitchSources(res);
      this.unavailable = false;
      this.sources = parsed.sources.slice();
      this.sourcesLoaded = true;
      this.balancedSupported = parsed.balanced;
      if (!this.balancedSupported && this.mode === 'balanced') {
        this.mode = 'single';
      }
      this.backgroundOptInSupported = parsed.backgroundOptIn;
      if (!this.backgroundOptInSupported && this.includeBackground) {
        this.includeBackground = false;
      }
      if (this.provider && !this.sources.some((s: ModelSwitchSource) => s.provider === this.provider)) {
        this.provider = '';
        this.model = '';
        this.effort = '';
        this.sourceExplicitlySelected = false;
      }
      if (!this.provider && this.sources.length > 0) {
        this.provider = this.sources[0].provider;
        this.sourceExplicitlySelected = false;
      }
      this.error = '';
    } catch (e) {
      if (this.sourcesGeneration !== gen || this.ownerGeneration !== ownerGen) return;
      if (e instanceof HttpFailure && e.status === 404) {
        this.unavailable = true;
        this.sources = [];
        this.sourcesLoaded = false;
        this.balancedSupported = false;
        this.backgroundOptInSupported = false;
        this.includeBackground = false;
        this.error = '';
      } else {
        this.error = e instanceof HttpFailure ? (e.userMessage || e.code || 'request_failed') : 'request_failed';
      }
    } finally {
      if (this.sourcesGeneration === gen) {
        this.loadingSources = false;
      }
    }
  }

  async loadPinCounts(client: ClientModel): Promise<void> {
    this.syncOwner(client);
    const gen = ++this.pinGeneration;
    const ownerGen = this.ownerGeneration;
    const headers = this.extraHeaders(client);
    let loadedPins: ModelDirectionPins | null = this.pins;
    let loadedPicks: ModelConversationPicks | null = this.picks;
    let failed = false;
    const pinTask = client.repo().call(
      '/api/v1/model-config/direction-pins',
      'GET',
      undefined,
      '',
      undefined,
      false,
      undefined,
      false,
      undefined,
      headers
    ).then((res: Record<string, Object>) => {
      loadedPins = parseModelDirectionPins(res);
    }).catch((e: Object) => {
      if (e instanceof HttpFailure && e.status === 404 && loadedPins === null) {
        return;
      }
      failed = true;
    });
    const pickTask = client.repo().call(
      '/api/v1/model-config/conversation-picks',
      'GET',
      undefined,
      '',
      undefined,
      false,
      undefined,
      false,
      undefined,
      headers
    ).then((res: Record<string, Object>) => {
      loadedPicks = parseModelConversationPicks(res);
    }).catch((e: Object) => {
      if (e instanceof HttpFailure && e.status === 404 && loadedPicks === null) {
        return;
      }
      failed = true;
    });
    await Promise.all([pinTask, pickTask]);
    if (this.pinGeneration !== gen || this.ownerGeneration !== ownerGen) return;
    const prevSig = this.pinnedTargetSignature(this.pins, this.picks);
    const nextSig = this.pinnedTargetSignature(loadedPins, loadedPicks);
    this.pins = loadedPins;
    this.picks = loadedPicks;
    this.pinLoadError = failed ? 'request_failed' : '';
    this.rebuildPinState();
    if (prevSig !== nextSig && (this.preview !== null || this.previewInFlight)) {
      this.invalidatePreview();
    }
  }

  setMode(next: ModelSwitchAllMode): void {
    if (this.choicesLocked() || next === this.mode) return;
    if (next === 'balanced' && !this.balancedSupported) return;
    this.mode = next;
    this.invalidatePreview();
  }

  pickSource(nextProvider: string): void {
    if (this.choicesLocked()) return;
    const clean = (nextProvider || '').trim();
    if (!clean) return;
    if (clean === this.provider) {
      this.sourceExplicitlySelected = true;
      return;
    }
    this.provider = clean;
    this.sourceExplicitlySelected = true;
    this.model = '';
    this.effort = '';
    this.invalidatePreview();
  }

  pickModel(nextModel: string): void {
    if (this.choicesLocked() || nextModel === this.model) return;
    this.model = nextModel;
    this.effort = '';
    this.invalidatePreview();
  }

  pickEffort(nextEffort: string): void {
    if (this.choicesLocked() || nextEffort === this.effort) return;
    this.effort = nextEffort;
    this.invalidatePreview();
  }

  toggleBalancedSource(targetProvider: string): void {
    if (this.choicesLocked()) return;
    const clean = (targetProvider || '').trim();
    if (!clean) return;
    const idx = this.balancedPicks.findIndex((p: ModelSwitchBalancedPick) => p.provider === clean);
    if (idx >= 0) {
      this.balancedPicks = this.balancedPicks.filter((p: ModelSwitchBalancedPick) => p.provider !== clean);
      this.invalidatePreview();
      return;
    }
    if (this.balancedPicks.length >= 3) return;
    this.balancedPicks = this.balancedPicks.concat([{ provider: clean, model: '' }]);
    this.invalidatePreview();
  }

  pickBalancedModel(targetProvider: string, nextModel: string): void {
    if (this.choicesLocked()) return;
    const updated: ModelSwitchBalancedPick[] = [];
    let changed = false;
    for (let i = 0; i < this.balancedPicks.length; i += 1) {
      const p = this.balancedPicks[i];
      if (p.provider === targetProvider) {
        if (p.model !== nextModel) changed = true;
        updated.push({ provider: p.provider, model: nextModel });
      } else {
        updated.push(p);
      }
    }
    if (!changed) return;
    this.balancedPicks = updated;
    this.invalidatePreview();
  }

  setIncludeBackground(on: boolean): void {
    if (this.choicesLocked()) return;
    if (on && !this.backgroundOptInSupported) return;
    if (this.includeBackground === on) return;
    this.includeBackground = on;
    this.invalidatePreview();
  }

  confirmLegacyBackgroundSwitch(confirmed: boolean): void {
    if (this.choicesLocked() || !this.needsLegacyBackgroundConfirmation()) return;
    if (this.legacyBackgroundConfirmed === confirmed) return;
    this.legacyBackgroundConfirmed = confirmed;
    this.invalidatePreview();
  }

  setIncludeOverrides(on: boolean): void {
    if (this.choicesLocked() || this.includeOverrides === on) return;
    this.includeOverrides = on;
    this.invalidatePreview();
  }

  setIncludeTiers(on: boolean): void {
    if (this.choicesLocked() || this.includeTiers === on) return;
    this.includeTiers = on;
    if (!on) this.replaceBalancedTiers = false;
    this.invalidatePreview();
  }

  setReplaceBalancedTiers(on: boolean): void {
    if (this.choicesLocked() || !this.includeTiers || this.replaceBalancedTiers === on) return;
    this.replaceBalancedTiers = on;
    this.invalidatePreview();
  }

  setTiersOnly(on: boolean): void {
    if (this.choicesLocked() || this.tiersOnly === on) return;
    this.tiersOnly = on;
    this.invalidatePreview();
  }

  setClearRoutines(on: boolean): void {
    if (this.choicesLocked() || this.clearRoutines === on) return;
    this.clearRoutines = on;
    this.invalidatePreview();
  }

  setFollowDefaults(on: boolean): void {
    if (this.choicesLocked() || this.followDefaults === on) return;
    this.followDefaults = on;
    this.invalidatePreview();
  }

  buildRequest(dryRun: boolean, expectedRevision: string): Record<string, Object> {
    if (this.isBalanced() && this.balancedPicks.length >= 2) {
      const targets: ModelSwitchSourceTarget[] = this.balancedPicks.map((p: ModelSwitchBalancedPick): ModelSwitchSourceTarget => ({
        provider: p.provider,
        model: p.model || undefined
      }));
      return buildModelSwitchAllRequest({
        provider: targets[0].provider,
        expectedRevision: expectedRevision,
        dryRun: dryRun,
        sources: targets,
        backgroundOptIn: this.backgroundOptInSupported,
        includeBackground: this.includeBackground,
        includeOverrides: this.includeOverrides,
        includeTiers: true,
        tiersOnly: this.tiersOnly,
        followDefaults: this.followDefaults,
        clearRoutineOverrides: this.clearRoutines
      });
    }
    return buildModelSwitchAllRequest({
      provider: this.provider,
      expectedRevision: expectedRevision,
      dryRun: dryRun,
      model: this.model || undefined,
      effort: this.effort || undefined,
      backgroundOptIn: this.backgroundOptInSupported,
      includeBackground: this.includeBackground,
      includeOverrides: this.includeOverrides,
      includeTiers: this.includeTiers,
      tiersOnly: this.tiersOnly,
      tiersMode: this.includeTiers ? (this.replaceBalancedTiers ? 'all' : 'keep_balanced') : undefined,
      followDefaults: this.followDefaults,
      clearRoutineOverrides: this.clearRoutines
    });
  }

  async runPreview(
    client: ClientModel,
    expectedRevision: string,
    onCatalogChanged?: () => Promise<void>
  ): Promise<boolean> {
    return this.submit(client, true, expectedRevision, onCatalogChanged);
  }

  async runApply(
    client: ClientModel,
    expectedRevision: string,
    onCatalogChanged?: () => Promise<void>
  ): Promise<boolean> {
    return this.submit(client, false, expectedRevision, onCatalogChanged);
  }

  private async submit(
    client: ClientModel,
    dryRun: boolean,
    expectedRevision: string,
    onCatalogChanged?: () => Promise<void>
  ): Promise<boolean> {
    this.syncOwner(client);
    const ownerGen = this.ownerGeneration;
    const headers = this.extraHeaders(client);
    if (dryRun) {
      if (this.busy !== '' || this.activeMutationKind !== '' || this.pinBusyId !== '' || !this.canPreview()) return false;
      const cleanRev = (expectedRevision || this.inheritanceRevision || '').trim();
      if (!cleanRev) {
        this.error = 'wave61_switch_all_missing_revision';
        return false;
      }
      // Clear any previous preview before starting a new dry run, while preserving any committed Apply receipt.
      this.conversationsExpanded = false;
      this.preview = null;
      this.previewRevision = '';
      this.previewBackgroundSkips = [];
      this.previewPinnedSkips = [];
      this.previewOtherSkips = [];
      this.error = '';
      const prevGen = ++this.previewGeneration;
      this.previewInFlight = true;
      this.inFlightPreviewRevision = cleanRev;
      this.syncBusy();
      const body = this.buildRequest(true, cleanRev);
      try {
        const res = await client.repo().call(
          '/api/v1/model-config/switch-all',
          'POST',
          body,
          '',
          undefined,
          false,
          undefined,
          false,
          undefined,
          headers
        );
        if (this.previewGeneration !== prevGen || this.ownerGeneration !== ownerGen) return false;
        if (this.inheritanceRevision && this.inheritanceRevision !== cleanRev) {
          this.invalidatePreview();
          return false;
        }
        const parsed = parseModelSwitchAllResult(res);
        this.preview = parsed;
        this.previewRevision = cleanRev;
        const parted = partitionModelSwitchSkipsDetailed(parsed.skipped);
        this.previewBackgroundSkips = parted.backgroundKept.slice();
        this.previewPinnedSkips = parted.pinnedSkips.slice();
        this.previewOtherSkips = parted.otherSkips.slice();
        return true;
      } catch (e) {
        if (this.previewGeneration !== prevGen || this.ownerGeneration !== ownerGen) return false;
        if (e instanceof HttpFailure && e.status === 409) {
          this.invalidatePreview();
          this.error = 'wave61_switch_all_conflict';
          if (onCatalogChanged) await onCatalogChanged();
          return false;
        }
        this.error = e instanceof HttpFailure ? (e.userMessage || e.code || 'request_failed') : 'request_failed';
        return false;
      } finally {
        if (this.previewGeneration === prevGen && this.ownerGeneration === ownerGen) {
          this.previewInFlight = false;
          this.inFlightPreviewRevision = '';
          this.syncBusy();
        }
      }
    }

    if (this.activeMutationKind !== '' || this.pinBusyId !== '' || !this.canApply()) return false;
    const previewRev = this.previewRevision.trim();
    const requestedRev = (expectedRevision || '').trim();
    if (!previewRev) {
      this.error = 'wave61_switch_all_missing_revision';
      return false;
    }
    if (requestedRev && requestedRev !== previewRev) {
      this.invalidatePreview();
      this.error = 'wave61_switch_all_conflict';
      return false;
    }
    const token = ++this.nextMutationToken;
    this.activeMutationToken = token;
    this.clearResetPreview();
    this.activeMutationKind = 'apply';
    this.syncBusy();
    this.error = '';
    this.applyError = '';
    this.undoError = '';
    const body = this.buildRequest(false, previewRev);
    try {
      const res = await client.repo().call(
        '/api/v1/model-config/switch-all',
        'POST',
        body,
        '',
        undefined,
        false,
        undefined,
        false,
        undefined,
        headers
      );
      // The hub already committed the switch: keep its Undo receipt & reload catalog even if
      // `close()` ran while Apply was in flight (#34578). Only an owner change or newer token drops it.
      if (this.ownerGeneration !== ownerGen || this.activeMutationToken !== token) return false;
      const parsed = parseModelSwitchAllResult(res);
      if (parsed.revision) {
        this.inheritanceRevision = parsed.revision;
      }
      this.applied = parsed;
      this.undone = false;
      this.applyError = '';
      // Clear reviewed preview while keeping `activeMutationKind === 'apply'` locked through refresh.
      this.invalidatePreview();
      if (onCatalogChanged) await onCatalogChanged();
      if (this.ownerGeneration !== ownerGen || this.activeMutationToken !== token) return false;
      await this.loadPinCounts(client);
      return this.ownerGeneration === ownerGen && this.activeMutationToken === token;
    } catch (e) {
      if (this.ownerGeneration !== ownerGen || this.activeMutationToken !== token) return false;
      if (e instanceof HttpFailure && e.status === 409) {
        this.invalidatePreview();
        this.error = 'wave61_switch_all_conflict';
        this.applyError = 'wave61_switch_all_conflict';
        if (onCatalogChanged) await onCatalogChanged();
        return false;
      }
      const msg = e instanceof HttpFailure ? (e.userMessage || e.code || 'request_failed') : 'request_failed';
      this.error = msg;
      this.applyError = msg;
      return false;
    } finally {
      if (this.ownerGeneration === ownerGen && this.activeMutationToken === token) {
        this.activeMutationToken = 0;
        this.activeMutationKind = '';
        this.syncBusy();
      }
    }
  }

  async runUndo(
    client: ClientModel,
    onCatalogChanged?: () => Promise<void>
  ): Promise<boolean> {
    this.syncOwner(client);
    if (!this.canUndo() || this.applied === null) return false;
    const req = buildModelOverrideRestoreRequest(this.applied.undoReceipt);
    if (!req) return false;
    const ownerGen = this.ownerGeneration;
    const token = ++this.nextMutationToken;
    const headers = this.extraHeaders(client);
    this.activeMutationToken = token;
    this.clearResetPreview();
    this.activeMutationKind = 'undo';
    this.invalidatePreview();
    this.syncBusy();
    this.undoError = '';
    try {
      await client.repo().call(
        '/api/v1/model-config/overrides/restore',
        'POST',
        req,
        '',
        undefined,
        false,
        undefined,
        false,
        undefined,
        headers
      );
      if (this.ownerGeneration !== ownerGen || this.activeMutationToken !== token) return false;
      this.applied = null;
      this.undone = true;
      if (onCatalogChanged) await onCatalogChanged();
      if (this.ownerGeneration !== ownerGen || this.activeMutationToken !== token) return false;
      await this.loadPinCounts(client);
      return this.ownerGeneration === ownerGen && this.activeMutationToken === token;
    } catch (e) {
      if (this.ownerGeneration !== ownerGen || this.activeMutationToken !== token) return false;
      if (e instanceof HttpFailure && e.status === 410 && this.applied !== null) {
        this.clearUndoReceipt();
        this.undoError = 'wave61_switch_all_undo_expired';
        return false;
      }
      if (e instanceof HttpFailure && e.status === 409 && this.applied !== null) {
        this.clearUndoReceipt();
        this.undoError = 'wave61_switch_all_undo_conflict';
        if (onCatalogChanged) await onCatalogChanged();
        return false;
      }
      this.undoError = e instanceof HttpFailure ? (e.userMessage || e.code || 'request_failed') : 'request_failed';
      return false;
    } finally {
      if (this.ownerGeneration === ownerGen && this.activeMutationToken === token) {
        this.activeMutationToken = 0;
        this.activeMutationKind = '';
        this.syncBusy();
      }
    }
  }

  private applyLocalDirectionPin(directionId: string, committed: ModelDirectionPin): void {
    const existingPins = this.pins ? this.pins.pins : [];
    const nextPins: ModelDirectionPin[] = [];
    let replaced = false;
    for (let i = 0; i < existingPins.length; i += 1) {
      if (existingPins[i].directionId === directionId) {
        nextPins.push(committed);
        replaced = true;
      } else {
        nextPins.push(existingPins[i]);
      }
    }
    if (!replaced) nextPins.push(committed);
    const existingLeads = this.pins ? this.pins.leads : [];
    const nextLeads: ModelDirectionLead[] = existingLeads.map((l: ModelDirectionLead): ModelDirectionLead => ({
      directionId: l.directionId,
      title: l.title,
      pinned: l.directionId === directionId ? true : l.pinned
    }));
    this.pinGeneration += 1;
    this.pins = {
      pins: nextPins,
      leads: nextLeads,
      hasLeadsField: this.pins ? this.pins.hasLeadsField : nextLeads.length > 0
    };
    this.rebuildPinState();
  }

  private removeLocalDirectionPin(directionId: string): void {
    const existingPins = this.pins ? this.pins.pins : [];
    const nextPins = existingPins.filter((p: ModelDirectionPin) => p.directionId !== directionId);
    const existingLeads = this.pins ? this.pins.leads : [];
    const nextLeads: ModelDirectionLead[] = existingLeads.map((l: ModelDirectionLead): ModelDirectionLead => ({
      directionId: l.directionId,
      title: l.title,
      pinned: l.directionId === directionId ? false : l.pinned
    }));
    this.pinGeneration += 1;
    this.pins = {
      pins: nextPins,
      leads: nextLeads,
      hasLeadsField: this.pins ? this.pins.hasLeadsField : nextLeads.length > 0
    };
    this.rebuildPinState();
  }

  async saveDirectionPin(
    client: ClientModel,
    directionId: string,
    provider: string,
    model: string = '',
    effort: string = '',
    expectedOwnerGeneration?: number
  ): Promise<boolean> {
    this.syncOwner(client);
    if (expectedOwnerGeneration !== undefined && expectedOwnerGeneration !== this.ownerGeneration) {
      return false;
    }
    const cleanId = (directionId || '').trim();
    const cleanProvider = (provider || '').trim();
    const cleanModel = (model || '').trim();
    const cleanEffort = (effort || '').trim();
    if (!cleanId || !cleanProvider || !this.canMutatePins()) return false;
    if (!this.sourcesLoaded) return false;
    const target = this.eligibleSelectedPinTarget();
    if (!target || target.provider !== cleanProvider) return false;
    if (cleanEffort && !cleanModel) return false;
    if (cleanModel) {
      const matched = target.models.find((m: ModelSwitchSourceModel) => m.id === cleanModel);
      if (!matched) return false;
      if (cleanEffort && !matched.efforts.includes(cleanEffort)) return false;
    }
    const ownerGen = this.ownerGeneration;
    const pinToken = ++this.nextPinMutationToken;
    const headers = this.extraHeaders(client);
    this.invalidatePreview();
    this.activePinMutationToken = pinToken;
    this.pinBusyId = cleanId;
    this.pinError = '';
    this.pinNotice = '';
    try {
      const res = await client.repo().call(
        '/api/v1/model-config/direction-pins/' + encodeURIComponent(cleanId),
        'PUT',
        buildModelDirectionPinRequest(cleanProvider, cleanModel, cleanEffort),
        '',
        undefined,
        false,
        undefined,
        false,
        undefined,
        headers
      );
      if (this.ownerGeneration !== ownerGen || this.activePinMutationToken !== pinToken) return false;
      const committed: ModelDirectionPin = {
        directionId: cleanId,
        provider: Wire.text(res, 'provider', cleanProvider),
        model: Wire.text(res, 'model', cleanModel),
        effort: Wire.text(res, 'effort', cleanEffort),
        updatedAt: Wire.text(res, 'updated_at', '')
      };
      this.applyLocalDirectionPin(cleanId, committed);
      this.pinNotice = 'wave61_pin_saved';
      await this.loadPinCounts(client);
      return this.ownerGeneration === ownerGen && this.activePinMutationToken === pinToken;
    } catch (e) {
      if (this.ownerGeneration !== ownerGen || this.activePinMutationToken !== pinToken) return false;
      this.pinError = e instanceof HttpFailure ? (e.userMessage || e.code || 'request_failed') : 'request_failed';
      return false;
    } finally {
      if (this.ownerGeneration === ownerGen && this.activePinMutationToken === pinToken) {
        this.activePinMutationToken = 0;
        this.pinBusyId = '';
      }
    }
  }

  async clearDirectionPin(
    client: ClientModel,
    directionId: string,
    expectedOwnerGeneration?: number
  ): Promise<boolean> {
    this.syncOwner(client);
    if (expectedOwnerGeneration !== undefined && expectedOwnerGeneration !== this.ownerGeneration) {
      return false;
    }
    const cleanId = (directionId || '').trim();
    if (!cleanId || !this.canMutatePins()) return false;
    const currentRow = this.directionLeadRows.find((r: ModelSwitchDirectionLeadRow) => r.directionId === cleanId);
    if (!currentRow || currentRow.pin === null) return false;
    const ownerGen = this.ownerGeneration;
    const pinToken = ++this.nextPinMutationToken;
    const headers = this.extraHeaders(client);
    this.invalidatePreview();
    this.activePinMutationToken = pinToken;
    this.pinBusyId = cleanId;
    this.pinError = '';
    this.pinNotice = '';
    try {
      await client.repo().call(
        '/api/v1/model-config/direction-pins/' + encodeURIComponent(cleanId),
        'DELETE',
        Wire.payload([], []),
        '',
        undefined,
        false,
        undefined,
        true,
        undefined,
        headers
      );
      if (this.ownerGeneration !== ownerGen || this.activePinMutationToken !== pinToken) return false;
      this.removeLocalDirectionPin(cleanId);
      this.pinNotice = 'wave61_pin_cleared';
      await this.loadPinCounts(client);
      return this.ownerGeneration === ownerGen && this.activePinMutationToken === pinToken;
    } catch (e) {
      if (this.ownerGeneration !== ownerGen || this.activePinMutationToken !== pinToken) return false;
      this.pinError = e instanceof HttpFailure ? (e.userMessage || e.code || 'request_failed') : 'request_failed';
      return false;
    } finally {
      if (this.ownerGeneration === ownerGen && this.activePinMutationToken === pinToken) {
        this.activePinMutationToken = 0;
        this.pinBusyId = '';
      }
    }
  }
}
