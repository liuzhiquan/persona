import { common } from '@kit.AbilityKit';
import { relationalStore } from '@kit.ArkData';
import { isLegacyShareDraft, legacyShareDestination, matchesHubScopeKey } from '../core/StorageOwnership';
import { feedMemoryCacheFor, purgeFeedMemoryCacheForHub } from '../core/FeedCacheSync';

export interface UniqueLocalKey {
  prefix:string;
  suffix:string;
  valueContains:string;
  key:string;
}

export interface ProfileSelection {
  registry: string;
  selectionEpoch: string;
}

export interface ProfileSelectionGuard {
  selectionEpoch: string;
  matches: (registry: string) => boolean;
  commitIfPaired: (commit: () => Promise<void>) => Promise<void>;
}

const SELECTION_SQL: string = "SELECT COALESCE((SELECT value FROM client_state WHERE key='profiles'), ''), " +
  "COALESCE((SELECT value FROM client_state WHERE key='selection_epoch'), '0')";

function activeSelection(raw: string): string {
  if (!raw) return '';
  try {
    const saved = JSON.parse(raw) as Record<string, Object>;
    const active = saved['active'];
    if (typeof active !== 'string' || !active) return '';
    const profiles = saved['profiles'] as Record<string, Object>[];
    const profile = Array.isArray(profiles) ? profiles.find((item: Record<string, Object>): boolean => item['id'] === active) : undefined;
    const manager = profile ? profile['manager'] : '';
    return JSON.stringify([active, typeof manager === 'string' ? manager as string : '']);
  } catch (_) { return 'invalid'; } // A damaged registry must still be replaceable.
}

// Application-sandbox data only. Credentials are kept separately in Asset Store.
export class LocalStore {
  private static retired: Map<string, Set<string>> = new Map();
  private static writes: Map<string, Promise<void>> = new Map();
  private static epochs: Map<string, Map<string, number>> = new Map();
  private static pendingPurges: Map<string, Set<string>> = new Map();
  private static openStores: Map<string, Set<LocalStore>> = new Map();
  private store: relationalStore.RdbStore | undefined;
  private context: common.Context | undefined;
  private readonly name: string;
  private readonly persist: boolean;
  constructor(name: string = 'persona.db', persist: boolean = true) {
    this.persist = persist;
    if (!/^[a-zA-Z0-9_-]+\.db$/.test(name) || name.length > 96) throw new Error('invalid_store_name');
    this.name = name;
  }
  private pendingWrites(): Promise<void> { return LocalStore.writes.get(this.name) || Promise.resolve(); }
  private queue(action: () => Promise<void>): Promise<void> {
    const write = this.pendingWrites().then(action); LocalStore.writes.set(this.name, write.catch(() => {})); return write;
  }
  private retiredKey(key: string): boolean {
    // Re-pair may be admitted before asynchronous deletion completes (or after it failed).
    for (const bucket of [LocalStore.retired, LocalStore.pendingPurges]) {
      const hubs = bucket.get(this.name);
      if (hubs) for (const hub of hubs) if (matchesHubScopeKey(key, hub)) return true;
    }
    return false;
  }
  allowHub(hub: string): void { LocalStore.retired.get(this.name)?.delete(hub); }
  private keyEpoch(key: string): number {
    const epochs = LocalStore.epochs.get(this.name); if (!epochs) return 0;
    for (const hub of epochs.keys()) if (matchesHubScopeKey(key, hub)) return epochs.get(hub) || 0;
    return 0;
  }
  revision(key: string): number { return this.keyEpoch(key); }
  accepts(key: string, revision: number): boolean { return revision === this.keyEpoch(key) && !this.retiredKey(key); }
  private activeRdbStore(): relationalStore.RdbStore | undefined {
    if (this.store) return this.store;
    const open = LocalStore.openStores.get(this.name);
    if (!open) return undefined;
    for (const inst of open) {
      if (inst.store) return inst.store;
    }
    return undefined;
  }
  // First open migrates drafts before publishing the handle. Forget repeats the check
  // inside its transaction in case an older writer has added more bare drafts.
  private async cleanupRows(store: relationalStore.RdbStore, hub: string = ''): Promise<void> {
    await store.beginTransaction();
    try {
      const result = hub ? await store.querySql('SELECT key FROM client_state') :
        await store.querySql('SELECT key FROM client_state WHERE key >= ? AND key < ?', ['draft:', 'draft;']);
      const keys: string[] = [];
      try {
        while (result.goToNextRow()) {
          const key = result.getString(0);
          if (matchesHubScopeKey(key, hub) || isLegacyShareDraft(key)) keys.push(key);
        }
      } finally { result.close(); }
      for (const key of keys) {
        if (isLegacyShareDraft(key)) {
          const row = await store.querySql('SELECT value FROM client_state WHERE key = ?', [key]);
          let destination = '';
          try { if (row.goToFirstRow()) destination = legacyShareDestination(key, row.getString(0)); }
          finally { row.close(); }
          if (destination && !matchesHubScopeKey(destination, hub) && !this.retiredKey(destination)) {
            // A newer scoped draft always wins.
            await store.executeSql('INSERT OR IGNORE INTO client_state(key, value) SELECT ?, value FROM client_state WHERE key = ?',
              [destination, key]);
          }
        }
        await store.executeSql('DELETE FROM client_state WHERE key = ?', [key]);
      }
      await store.commit();
    } catch (error) { await store.rollBack(); throw error as Error; }
  }
  private async openDatabase(context: common.Context): Promise<relationalStore.RdbStore> {
    const opened = await relationalStore.getRdbStore(context, {
      name: this.name, securityLevel: relationalStore.SecurityLevel.S3, persist: this.persist
    });
    try {
      await opened.executeSql('CREATE TABLE IF NOT EXISTS client_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)');
      return opened;
    } catch (error) { await opened.close(); throw error as Error; }
  }
  async open(context: common.Context): Promise<void> {
    this.context = context;
    const opened = await this.openDatabase(context);
    try {
      await this.queue(async () => {
        if (!opened.version) {
          await this.cleanupRows(opened);
          opened.version = 1;
        }
        while (true) {
          const pending = LocalStore.pendingPurges.get(this.name);
          if (!pending || pending.size === 0) break;
          const batch = Array.from(pending);
          for (const hub of batch) {
            await this.cleanupRows(opened, hub);
            pending.delete(hub);
          }
          if (pending.size === 0) LocalStore.pendingPurges.delete(this.name);
        }
        this.store = opened;
        let active = LocalStore.openStores.get(this.name);
        if (!active) { active = new Set(); LocalStore.openStores.set(this.name, active); }
        active.add(this);
      });
    } catch (error) { await opened.close(); throw error as Error; }
  }
  async get(key: string): Promise<string> {
    if (!this.store || this.retiredKey(key)) return '';
    const epoch = this.keyEpoch(key), result = await this.store.querySql('SELECT value FROM client_state WHERE key = ?', [key]);
    try { return epoch === this.keyEpoch(key) && !this.retiredKey(key) && result.goToFirstRow() ? result.getString(0) : ''; } finally { result.close(); }
  }
  // Read both rows in one SQLite snapshot, including when the UI and extension use different processes.
  private readSelection(row: relationalStore.ResultSet): ProfileSelection {
    try {
      if (!row.goToFirstRow()) throw new Error('storage_unavailable');
      return { registry: row.getString(0), selectionEpoch: row.getString(1) };
    } finally { row.close(); }
  }
  async profileSelection(): Promise<ProfileSelection> {
    if (!this.store) throw new Error('storage_unavailable');
    return this.readSelection(await this.store.querySql(SELECTION_SQL));
  }
  // Pairing admits each staggered route probe synchronously, including in an extension process.
  profileSelectionSync(): ProfileSelection {
    if (!this.store) throw new Error('storage_unavailable');
    return this.readSelection(this.store.querySqlSync(SELECTION_SQL));
  }
  async put(key: string, value: string, expectedEpoch: number = this.keyEpoch(key)): Promise<void> {
    if (!this.store) throw new Error('storage_unavailable');
    if (key === 'profiles') {
      const values = new Map<string, string>(); values.set(key, value);
      return this.updateRecords(key, expectedEpoch, values, [], (): boolean => true);
    }
    const store = this.store, epoch = expectedEpoch;
    await this.queue(async () => {
      if (epoch !== this.keyEpoch(key) || this.retiredKey(key)) throw new Error('scope_retired');
      await store.insert('client_state', { key: key, value: value }, relationalStore.ConflictResolution.ON_CONFLICT_REPLACE);
    });
  }
  /** Commit related records together, optionally requiring the original values to remain unchanged. */
  async updateRecords(mainKey:string,epoch:number,values:Map<string,string>,deletions:string[],current:()=>boolean,
    expected?:Map<string,string>,unique?:UniqueLocalKey,selection?:ProfileSelectionGuard):Promise<void> {
    const store=this.store;if(!store)throw new Error('cache_unavailable');
    await this.queue(async():Promise<void>=>{
      const admitted = (): boolean => {
        if (!current() || !this.accepts(mainKey, epoch)) return false;
        for (const key of values.keys()) if (!this.accepts(key, epoch)) return false;
        for (const key of deletions) if (!this.accepts(key, epoch)) return false;
        return true;
      };
      if (!admitted()) throw new Error('scope_retired');
      await store.beginTransaction();
      try {
        const changesRegistry = values.has('profiles') || deletions.includes('profiles');
        if (selection || changesRegistry) {
          const prior = this.readSelection(await store.querySql(SELECTION_SQL));
          if (selection && selection.selectionEpoch !== prior.selectionEpoch) throw new Error('scope_retired');
          if (selection && !selection.matches(prior.registry)) throw new Error('request_updated');
          if (changesRegistry && activeSelection(prior.registry) !== activeSelection(values.get('profiles') || '')) {
            const next = Number(prior.selectionEpoch) + 1;
            if (!Number.isSafeInteger(next)) throw new Error('storage_unavailable');
            await store.executeSql('INSERT OR REPLACE INTO client_state(key, value) VALUES (?, ?)', ['selection_epoch', String(next)]);
          }
        }
        if(expected) {
          for(const pair of expected) {
            const previous=await store.querySql('SELECT value FROM client_state WHERE key = ?', [pair[0]]);
            try { if ((previous.goToFirstRow()?previous.getString(0):'')!==pair[1]) throw new Error('request_updated'); }
            finally { previous.close(); }
          }
        }
        if(unique) {
          const matches=await store.querySql(
            'SELECT key FROM client_state WHERE substr(key,1,length(?)) = ? AND substr(key,-length(?)) = ? AND instr(value,?) > 0 LIMIT 2',
            [unique.prefix,unique.prefix,unique.suffix,unique.suffix,unique.valueContains]);
          try {
            if(!matches.goToFirstRow() || matches.getString(0)!==unique.key || matches.goToNextRow()) throw new Error('request_updated');
          } finally { matches.close(); }
        }
        for(const pair of values) await store.executeSql('INSERT OR REPLACE INTO client_state(key, value) VALUES (?, ?)',[pair[0],pair[1]]);
        for(const key of deletions) await store.executeSql('DELETE FROM client_state WHERE key = ?',[key]);
        const commit = async (): Promise<void> => {
          if (!admitted()) throw new Error('scope_retired');
          await store.commit();
        };
        if (selection) await selection.commitIfPaired(commit);
        else await commit();
      } catch(error) { await store.rollBack();throw error as Error; }
    });
  }
  async remove(key: string, expectedEpoch: number = this.keyEpoch(key), expectedValue?: string): Promise<void> {
    if (!this.store) {
      if (key.startsWith('transcript:') && expectedValue === undefined) {
        feedMemoryCacheFor(this as Object).delete(key.slice('transcript:'.length));
      }
      return;
    }
    if (key === 'profiles') {
      const expected = new Map<string, string>();
      if (expectedValue !== undefined) expected.set(key, expectedValue);
      return this.updateRecords(key, expectedEpoch, new Map<string, string>(), [key], (): boolean => true, expected);
    }
    const store = this.store, epoch = expectedEpoch;
    await this.queue(async () => {
      if (epoch !== this.keyEpoch(key)) {
        if (key.startsWith('transcript:')) {
          feedMemoryCacheFor(this as Object).delete(key.slice('transcript:'.length));
        }
        return;
      }
      if (expectedValue === undefined) {
        await store.executeSql('DELETE FROM client_state WHERE key = ?', [key]);
        if (key.startsWith('transcript:')) {
          feedMemoryCacheFor(this as Object).delete(key.slice('transcript:'.length));
        }
      } else if (!this.retiredKey(key)) {
        await store.executeSql('DELETE FROM client_state WHERE key = ? AND value = ?', [key, expectedValue]);
        if (key.startsWith('transcript:')) {
          const check = await store.querySql('SELECT value FROM client_state WHERE key = ?', [key]);
          try {
            if (!check.goToFirstRow()) {
              feedMemoryCacheFor(this as Object).delete(key.slice('transcript:'.length));
            }
          } finally {
            check.close();
          }
        }
      }
    });
  }
  async keys(prefix?:string, valueContains:string = ''): Promise<string[]> {
    if (!this.store) return [];
    await this.pendingWrites();
    const result = prefix === undefined ? await this.store.querySql('SELECT key FROM client_state') :
      await this.store.querySql('SELECT key FROM client_state WHERE substr(key,1,length(?)) = ? AND instr(value,?) > 0',
        [prefix,prefix,valueContains]);
    const keys: string[] = [];
    try {
      while (result.goToNextRow()) {
        const key = result.getString(0);
        if (!this.retiredKey(key)) keys.push(key);
      }
    } finally { result.close(); }
    return keys;
  }
  async purgeHub(hub: string, context: common.Context | undefined = this.context): Promise<void> {
    if (!hub || !hub.trim()) return;
    purgeFeedMemoryCacheForHub(this as Object, hub);
    const open = LocalStore.openStores.get(this.name);
    if (open) for (const peer of open) purgeFeedMemoryCacheForHub(peer as Object, hub);
    let hubs = LocalStore.retired.get(this.name);
    if (!hubs) { hubs = new Set(); LocalStore.retired.set(this.name, hubs); }
    hubs.add(hub);
    let epochs = LocalStore.epochs.get(this.name);
    if (!epochs) { epochs = new Map(); LocalStore.epochs.set(this.name, epochs); }
    epochs.set(hub, (epochs.get(hub) || 0) + 1);
    let pending = LocalStore.pendingPurges.get(this.name);
    if (!pending) { pending = new Set(); LocalStore.pendingPurges.set(this.name, pending); }
    pending.add(hub);
    await this.queue(async () => {
      // Pending is a process-local admission fence, not evidence of deletion. A
      // closed handle must commit via a temporary connection or report failure.
      const store = this.activeRdbStore();
      if (store) await this.cleanupRows(store, hub);
      else {
        if (!context) throw new Error('storage_unavailable');
        const temporary = await this.openDatabase(context);
        try { await this.cleanupRows(temporary, hub); }
        finally { await temporary.close(); }
      }
      const pending = LocalStore.pendingPurges.get(this.name);
      if (pending) {
        pending.delete(hub);
        if (pending.size === 0) LocalStore.pendingPurges.delete(this.name);
      }
    });
  }
  async close(): Promise<void> {
    await this.pendingWrites();
    const store = this.store;
    this.store = undefined;
    feedMemoryCacheFor(this as Object).clear();
    const active = LocalStore.openStores.get(this.name);
    if (active) {
      active.delete(this);
      if (active.size === 0) LocalStore.openStores.delete(this.name);
    }
    if (!this.persist && !active?.size) {
      LocalStore.writes.delete(this.name);
      LocalStore.epochs.delete(this.name);
      LocalStore.retired.delete(this.name);
      LocalStore.pendingPurges.delete(this.name);
    }
    try { if (store) await store.close(); }
    catch (error) { throw error as Error; }
  }
}
