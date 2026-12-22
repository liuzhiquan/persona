import { HubAccess } from '../core/HubAccess';
import { common } from '@kit.AbilityKit';
import { util } from '@kit.ArkTS';
import { fileIo } from '@kit.CoreFileKit';
import { ScreenCredentialStore } from './ScreenCredentialStore';
import {
  readScopedAssetSecret,
  removeScopedAssetSecret,
  upsertScopedAssetSecret,
  validateAssetScopeId
} from './AssetStoreUtil';

const PREFIX: string = 'persona.harmony.device-token.v1:';
const ENVELOPE: string = '\u0000persona.harmony.pairing.v1\u0000';
// Format: generation\0epoch\0credential. Introduced on this branch; no intermediate format shipped or produced retained state.
const ENVELOPE_V2: string = '\u0000persona.harmony.pairing.v2\u0000';
const EPOCH_FILE: string = '/device-credentials.epoch';
const MAX_EPOCH_FILE_BYTES: number = 32;
export type CredentialRemoval = 'removed' | 'replaced' | 'absent';

export interface PairingRead {
  hubId: string;
  generation?: string;
}

interface StoredPairing {
  generation: string;
  epoch: number;
  credential: string;
}

function validateHub(hubId: string): void {
  validateAssetScopeId(hubId);
  if (!hubId.trim()) throw new Error('invalid_hub_id');
  // UTF-8 encoders replace lone surrogates, which would alias distinct IDs to the same asset.
  try { encodeURIComponent(hubId); } catch (_) { throw new Error('invalid_hub_id'); }
}

export class CredentialVault {
  // Headless services and UI windows can have independent vault objects for the same alias.
  private static writes: Map<string, Promise<void>> = new Map();
  // Serialize in-process callers per lock path so concurrent cross-Hub operations never starve the native file I/O pool.
  private static lockQueues: Map<string, Promise<void>> = new Map();
  private static failedRemovals: Map<string, Set<string>> = new Map();
  private static failedRemovalEpochs: Map<string, number> = new Map();
  private static failedUnverifiedRemovals: Set<string> = new Set();
  private static lastEpoch: number = 0;
  private static revisions: Map<string, number> = new Map();
  // One receipt per foreground dial, never shared between manager connections.
  pendingSession: PairingRead | undefined;
  private readonly context: common.Context;
  constructor(context: common.Context) { this.context = context; }

  revision(hubId: string): number { return CredentialVault.revisions.get(hubId) || 0; }

  private async readPairing(hubId: string): Promise<StoredPairing | null> {
    const secret = await readScopedAssetSecret(PREFIX, hubId);
    if (!secret) return null;
    const stored = util.TextDecoder.create('utf-8', { fatal: true }).decodeToString(secret);
    if (stored.startsWith(ENVELOPE_V2)) {
      const genEnd = stored.indexOf('\u0000', ENVELOPE_V2.length);
      if (genEnd <= ENVELOPE_V2.length) throw new Error('storage_unavailable');
      const epochEnd = stored.indexOf('\u0000', genEnd + 1);
      if (epochEnd <= genEnd + 1 || epochEnd === stored.length - 1) throw new Error('storage_unavailable');
      const epochRaw = stored.slice(genEnd + 1, epochEnd);
      if (!/^[1-9][0-9]*$/.test(epochRaw)) throw new Error('storage_unavailable');
      const epoch = Number(epochRaw);
      if (!Number.isSafeInteger(epoch) || epoch <= 0) throw new Error('storage_unavailable');
      if (epoch > CredentialVault.lastEpoch) CredentialVault.lastEpoch = epoch;
      return {
        generation: stored.slice(ENVELOPE_V2.length, genEnd),
        epoch,
        credential: stored.slice(epochEnd + 1)
      };
    }
    // Both legacy plain tokens and protected HubAccess records predate the generation.
    if (!stored.startsWith(ENVELOPE)) {
      return { generation: 'legacy', epoch: 0, credential: stored };
    }
    const end = stored.indexOf('\u0000', ENVELOPE.length);
    if (end <= ENVELOPE.length || end === stored.length - 1) throw new Error('storage_unavailable');
    return { generation: stored.slice(ENVELOPE.length, end), epoch: 0, credential: stored.slice(end + 1) };
  }

  async pairingGeneration(hubId: string): Promise<string> {
    validateHub(hubId);
    const pairing = await this.readPairing(hubId);
    return pairing ? pairing.generation : '';
  }

  private readEpochFile(epochPath: string): number {
    if (!fileIo.accessSync(epochPath)) return 0;
    const file = fileIo.openSync(epochPath, fileIo.OpenMode.READ_ONLY | fileIo.OpenMode.NOFOLLOW);
    try {
      const size = fileIo.statSync(file.fd).size;
      if (!Number.isSafeInteger(size) || size <= 0 || size > MAX_EPOCH_FILE_BYTES) {
        throw new Error('storage_unavailable');
      }
      const buf = new ArrayBuffer(size + 1);
      const bytes = fileIo.readSync(file.fd, buf, { offset: 0 });
      if (bytes !== size) throw new Error('storage_unavailable');
      const view = new Uint8Array(buf, 0, bytes);
      if (view[0] < 0x31 || view[0] > 0x39) throw new Error('storage_unavailable');
      let parsed = view[0] - 0x30;
      for (let i = 1; i < bytes; i++) {
        const b = view[i];
        if (b < 0x30 || b > 0x39) throw new Error('storage_unavailable');
        parsed = parsed * 10 + (b - 0x30);
        if (!Number.isSafeInteger(parsed)) throw new Error('storage_unavailable');
      }
      return parsed;
    } finally {
      fileIo.closeSync(file);
    }
  }

  // Persist the cross-process monotonic counter via temp-file write + fsync + atomic rename
  // + parent-directory fsync while holding /device-credentials.lock, keeping the lock inode untouched.
  private nextLockEpoch(floor: number = 0): number {
    const dir = this.context.getApplicationContext().filesDir;
    const epochPath = dir + EPOCH_FILE;
    const tmpPath = epochPath + '.tmp';
    const current = this.readEpochFile(epochPath);
    const base = Math.max(current, floor, CredentialVault.lastEpoch);
    if (!Number.isSafeInteger(base) || base >= Number.MAX_SAFE_INTEGER) {
      throw new Error('storage_unavailable');
    }
    const next = base + 1;
    const bytes = new util.TextEncoder().encodeInto(String(next));
    let committed = false;
    try {
      const tmp = fileIo.openSync(
        tmpPath,
        fileIo.OpenMode.CREATE | fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC | fileIo.OpenMode.NOFOLLOW
      );
      try {
        const written = fileIo.writeSync(tmp.fd, bytes.buffer, { offset: 0, length: bytes.byteLength });
        if (written !== bytes.byteLength) throw new Error('storage_unavailable');
        fileIo.fsyncSync(tmp.fd);
      } finally {
        fileIo.closeSync(tmp);
      }
      fileIo.renameSync(tmpPath, epochPath);
      const dirFile = fileIo.openSync(dir, fileIo.OpenMode.READ_ONLY);
      try {
        fileIo.fsyncSync(dirFile.fd);
      } finally {
        fileIo.closeSync(dirFile);
      }
      committed = true;
    } finally {
      if (!committed) {
        try { fileIo.unlinkSync(tmpPath); } catch (_) {}
      }
    }
    CredentialVault.lastEpoch = next;
    return next;
  }

  private async withLock(action: () => Promise<void>, name: string = '/device-credentials.lock'): Promise<void> {
    const path = this.context.getApplicationContext().filesDir + name;
    const previous = CredentialVault.lockQueues.get(path) || Promise.resolve();
    let releaseQueue: () => void = (): void => {};
    const gate = new Promise<void>((resolve: () => void): void => { releaseQueue = resolve; });
    const tail = previous.then((): Promise<void> => gate);
    CredentialVault.lockQueues.set(path, tail);
    await previous;
    try {
      const file = await fileIo.open(path, fileIo.OpenMode.CREATE | fileIo.OpenMode.READ_WRITE | fileIo.OpenMode.NOFOLLOW);
      try {
        await file.lock(true);
        try { await action(); } finally { file.unlock(); }
      } finally { await fileIo.close(file); }
    } finally {
      releaseQueue();
      if (CredentialVault.lockQueues.get(path) === tail) CredentialVault.lockQueues.delete(path);
    }
  }

  // Serialize the final SQLite commit with replacement, not the network request or transaction body.
  async commitIfPaired(hubId: string, generation: string, commit: () => Promise<void>): Promise<void> {
    await this.withLock(async (): Promise<void> => {
      if (!generation || await this.pairingGeneration(hubId) !== generation) throw new Error('scope_retired');
      await commit();
    });
  }

  // A failed comparison may concern a different session than an earlier failed
  // removal. Only a verified replacement can lift those blocks, not a legacy read.
  private admitsGeneration(hubId: string, pairing: StoredPairing, prior?: Set<string>,
    priorEpoch: number = 0, priorUnverified: boolean = false): boolean {
    const failed = CredentialVault.failedRemovals.get(hubId);
    const failedEpoch = Math.max(priorEpoch, CredentialVault.failedRemovalEpochs.get(hubId) || 0);
    const unverified = priorUnverified || CredentialVault.failedUnverifiedRemovals.has(hubId);
    if (!failed && !prior && failedEpoch === 0 && !unverified) return true;
    if (unverified) return false;
    if (!/^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(pairing.generation)) return false;
    if (prior && prior.has(pairing.generation)) return false;
    if (failed && failed.has(pairing.generation)) return false;
    if (failedEpoch > 0 && pairing.epoch <= failedEpoch) return false;
    CredentialVault.failedRemovals.delete(hubId);
    CredentialVault.failedRemovalEpochs.delete(hubId);
    return true;
  }

  private async change(hubId: string, removing: boolean, action: () => Promise<void>,
    expectedToken?: string, expectedGeneration?: string, onRevoked?: () => Promise<void>): Promise<CredentialRemoval> {
    const before = this.revision(hubId);
    let outcome: CredentialRemoval = 'absent';
    let failedGeneration = expectedGeneration || '';
    let failedEpoch = 0;
    let preReadDone = false;
    let prePairing: StoredPairing | null = null;
    let enteredMutate = false;
    let lockedReadSucceeded = false;
    let pendingRemoval = removing;
    // The queue fences new reads; revision changes also retire reads already in flight.
    // A conditional removal must not advance over a later writer's pending revision.
    // Reserve the queue entry synchronously before any await so reads and concurrent writes stay ordered.
    if (expectedToken === undefined) CredentialVault.revisions.set(hubId, before + 1);
    const previous = CredentialVault.writes.get(hubId) || Promise.resolve();
    const mutate = async (): Promise<void> => {
      enteredMutate = true;
      if (expectedToken !== undefined) {
        const pairing = await this.readPairing(hubId);
        if (!pairing) return;
        if (pairing.generation !== expectedGeneration || HubAccess.restore(pairing.credential) !== expectedToken) {
          this.admitsGeneration(hubId, pairing);
          outcome = 'replaced';
          return;
        }
        if (this.revision(hubId) === before) CredentialVault.revisions.set(hubId, before + 1);
      } else if (removing) {
        // Forget must still attempt deletion if the old record cannot be decoded.
        try {
          const lockedPairing = await this.readPairing(hubId);
          lockedReadSucceeded = true;
          failedGeneration = lockedPairing ? lockedPairing.generation : '';
          failedEpoch = lockedPairing ? lockedPairing.epoch : 0;
        } catch (_) {
          lockedReadSucceeded = false;
        }
      }
      try {
        await action();
      } catch (err) {
        if (removing && expectedToken === undefined && !lockedReadSucceeded) {
          // Under-lock lookup and deletion both failed: never trust the pre-lock snapshot
          // (a peer may have committed a newer generation before lock acquisition). Advance the
          // shared lock epoch so both pre-lock and concurrent unread pairings stay fenced.
          failedGeneration = '';
          try { failedEpoch = this.nextLockEpoch(failedEpoch); } catch (_) { failedEpoch = 0; }
        }
        throw err as Error;
      }
      CredentialVault.failedRemovals.delete(hubId);
      CredentialVault.failedRemovalEpochs.delete(hubId);
      CredentialVault.failedUnverifiedRemovals.delete(hubId);
      if (removing) outcome = 'removed';
    };
    // Headless commits already hold SQLite when taking the asset lock. Release that
    // inner lock before flushing drafts, but keep every put behind the lifecycle lock.
    const work = previous.then(async (): Promise<void> => {
      if (removing && expectedToken === undefined) {
        // Capture pre-lock generation inside the queued turn so lock-acquisition failures can still
        // scope the block to that generation without delaying synchronous queue reservation.
        try {
          prePairing = await this.readPairing(hubId);
          preReadDone = true;
          if (prePairing) {
            failedGeneration = prePairing.generation;
            failedEpoch = prePairing.epoch;
          }
        } catch (_) {
          preReadDone = false;
        }
      }
      await this.withLock(async (): Promise<void> => {
        await this.withLock(mutate);
        pendingRemoval = false;
        if (onRevoked && outcome !== 'replaced') await onRevoked();
      }, '/device-pairing-lifecycle.lock');
    });
    const tail = work.catch((): void => {});
    CredentialVault.writes.set(hubId, tail);
    try {
      await work;
      return outcome;
    } catch (error) {
      if (pendingRemoval) {
        if (expectedToken !== undefined && !failedGeneration) {
          // An empty expectedGeneration can never match a valid pairing.
        } else if (enteredMutate && !lockedReadSucceeded && expectedToken === undefined) {
          if (failedEpoch > 0) {
            const currentEpoch = CredentialVault.failedRemovalEpochs.get(hubId) || 0;
            if (failedEpoch > currentEpoch) CredentialVault.failedRemovalEpochs.set(hubId, failedEpoch);
          } else {
            // Neither AssetStore nor the durable epoch counter could establish an ordering fence:
            // stay fail-closed until a local put/remove succeeds.
            CredentialVault.failedUnverifiedRemovals.add(hubId);
          }
        } else if (failedGeneration) {
          const failed = CredentialVault.failedRemovals.get(hubId) || new Set<string>();
          failed.add(failedGeneration);
          CredentialVault.failedRemovals.set(hubId, failed);
          if (failedEpoch > 0) {
            const currentEpoch = CredentialVault.failedRemovalEpochs.get(hubId) || 0;
            if (failedEpoch > currentEpoch) CredentialVault.failedRemovalEpochs.set(hubId, failedEpoch);
          }
        } else if (failedEpoch > 0) {
          const currentEpoch = CredentialVault.failedRemovalEpochs.get(hubId) || 0;
          if (failedEpoch > currentEpoch) CredentialVault.failedRemovalEpochs.set(hubId, failedEpoch);
        } else if (!enteredMutate && !(preReadDone && prePairing === null)) {
          // Simultaneous pre-read and lock failure: HarmonyOS sandboxes do not expose an unforgeable
          // cross-reboot boot-session identifier, so stay fail-closed until a local put/remove succeeds.
          CredentialVault.failedUnverifiedRemovals.add(hubId);
        }
        if (this.revision(hubId) === before) CredentialVault.revisions.set(hubId, before + 1);
      }
      throw error as Error;
    } finally {
      if (CredentialVault.writes.get(hubId) === tail) CredentialVault.writes.delete(hubId);
    }
  }

  async get(hubId: string, receiveAccess?: (access: HubAccess | undefined) => void, generation?: string): Promise<string | null> {
    validateHub(hubId);
    const session = this.pendingSession;
    const revision = this.revision(hubId);
    await CredentialVault.writes.get(hubId);
    if (revision !== this.revision(hubId)) return null;
    // Another reader may observe a replacement and clear the block while this
    // query still holds the rejected generation's AssetStore snapshot.
    const prior = CredentialVault.failedRemovals.get(hubId);
    const priorEpoch = CredentialVault.failedRemovalEpochs.get(hubId) || 0;
    const priorUnverified = CredentialVault.failedUnverifiedRemovals.has(hubId);
    let pairing: StoredPairing | null;
    try { pairing = await this.readPairing(hubId); }
    catch (error) {
      if (prior || priorEpoch > 0 || priorUnverified) return null;
      throw error as Error;
    }
    if (!pairing || revision !== this.revision(hubId) || (generation !== undefined && generation !== pairing.generation)) return null;
    if (!this.admitsGeneration(hubId, pairing, prior, priorEpoch, priorUnverified)) return null;
    try {
      const token = HubAccess.restore(pairing.credential, receiveAccess);
      if (session && session.hubId === hubId) {
        // Competing reads during route selection must never relabel an older token.
        if (session.generation === undefined) session.generation = pairing.generation;
        else if (session.generation !== pairing.generation) session.generation = '';
      }
      return token;
    } catch (_) { return null; }
  }

  async put(hubId: string, token: string, access?: HubAccess): Promise<void> {
    validateHub(hubId);
    if (!this.context) throw new Error('storage_unavailable');
    if (!token || !token.trim() || token.length > 8192 || /[\r\n\u0000]/.test(token)) throw new Error('invalid_credential');
    const protectedCredential = access ? access.protect(token) : token;
    await this.change(hubId, false, async (): Promise<void> => {
      const existing = await this.readPairing(hubId).catch((): StoredPairing | null => null);
      const epoch = this.nextLockEpoch(existing ? existing.epoch : 0);
      // A single AssetStore update publishes generation, durable epoch, and credential atomically.
      const stored = ENVELOPE_V2 + util.generateRandomUUID() + '\u0000' + String(epoch) + '\u0000' + protectedCredential;
      const encoded = new util.TextEncoder().encodeInto(stored);
      await upsertScopedAssetSecret(PREFIX, hubId, encoded);
    });
  }

  async removeIfMatches(hubId: string, expectedToken: string, expectedGeneration: string,
    onRevoked?: () => Promise<void>): Promise<CredentialRemoval> {
    validateHub(hubId);
    return this.change(hubId, true, (): Promise<void> => removeScopedAssetSecret(PREFIX, hubId),
      expectedToken, expectedGeneration, onRevoked);
  }

  async remove(hubId: string, forgetScreenLogins: boolean = false): Promise<void> {
    validateHub(hubId);
    await this.change(hubId, true, async (): Promise<void> => {
      try { await removeScopedAssetSecret(PREFIX, hubId); }
      finally { if (forgetScreenLogins) await ScreenCredentialStore.forgetProfile(hubId); }
    });
  }
}
