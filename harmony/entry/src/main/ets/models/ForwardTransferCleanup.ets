import type { LocalStore } from '../platform/LocalStore';
import type { DraftForwardImage } from './ChatDraftStore';
import { ChatDraft, ChatDraftStore, draftForwardRows } from './ChatDraftStore';
import { Wire } from './Wire';

/** A detached transfer owns its refs and note until a terminal receipt. Only photo handles survive delivery. */
export class ForwardTransferCleanup {
  // Any receipt landing or finishing while a draft read is suspended invalidates that read.
  static revision: number = 0;
  private static pending: Map<string, ForwardTransferCleanup> = new Map();
  private local: LocalStore;
  private target: string;
  private transfer: string;
  private key: string;
  private epoch: number;
  private media: string;
  private quarantine: string = '';
  private repairing: boolean = false;
  private backoff: number = 1000;

  constructor(local: LocalStore, target: string, transfer: string, context: string) {
    this.local = local;
    this.target = target;
    this.transfer = transfer;
    this.key = ForwardTransferCleanup.prefix(target) + encodeURIComponent(transfer);
    this.epoch = local.revision(this.key);
    this.media = this.handles(context);
  }

  private handles(context: string): string {
    const transfer = this.transfer;
    const photos: Record<string, Object>[] = [];
    for (const ref of draftForwardRows(context)) {
      if (Wire.text(ref, 'local_transfer') === transfer) photos.push(...Wire.rows(ref, 'local_images'));
    }
    const handle = Wire.payload(['kind', 'local_transfer', 'local_images'], ['forward', transfer, photos]);
    return JSON.stringify(Wire.payload(['contexts'], [[handle]]));
  }

  private static prefix(target: string): string { return 'draftmedia:' + target + ':delivered:'; }
  valid(): boolean { return this.local.accepts(this.key, this.epoch); }

  private acquire(): void {
    if (!this.valid()) throw new Error('scope_retired');
    if (ForwardTransferCleanup.pending.get(this.key)?.valid()) throw new Error('pending_action');
    ForwardTransferCleanup.pending.set(this.key, this);
    ForwardTransferCleanup.revision++;
  }

  release(): void {
    if (ForwardTransferCleanup.pending.get(this.key) !== this) return;
    ForwardTransferCleanup.pending.delete(this.key);
    ForwardTransferCleanup.revision++;
  }

  // Use ChatDraftStore's chunk format, but never append a detached selection to a sendable draft.
  private stageMedia(refs: Record<string, Object>[], images: DraftForwardImage[], values: Map<string, string>): Record<string, Object>[] {
    if (!refs.length || refs.length > 30 || images.length > 4) throw new Error('request_updated');
    const chunkSize = 128 * 1024;
    const moved = refs.map((ref: Record<string, Object>): Record<string, Object> => Wire.parse(JSON.stringify(ref)));
    for (const ref of moved) ref['local_transfer'] = this.transfer;
    for (const file of images) {
      const ref = moved.find((row: Record<string, Object>): boolean => Wire.text(row, 'msg') === file.item);
      if (!ref || !file.data || !/^[0-9a-f-]{36}$/i.test(file.id) || !['image/jpeg', 'image/png'].includes(file.mime) ||
        file.data.length > 4 * 1024 * 1024) throw new Error('chat_attachment_request_too_large');
      const chunks = Math.ceil(file.data.length / chunkSize);
      for (let i = 0; i < chunks; i++) {
        values.set('draftmedia:' + this.target + ':' + file.id + ':' + i, file.data.slice(i * chunkSize, (i + 1) * chunkSize));
      }
      const photos = Wire.rows(ref, 'local_images');
      photos.push(Wire.payload(['id', 'mime', 'chunks'], [file.id, file.mime, chunks]));
      ref['local_images'] = photos;
    }
    return moved;
  }

  async stage(refs: Record<string, Object>[], images: DraftForwardImage[], note: string, current: () => boolean): Promise<void> {
    this.acquire();
    try {
      if (await this.local.get(this.key)) throw new Error('pending_action');
      const key = 'draft:' + this.target, original = await this.local.get(key), draft = Wire.parse(original);
      const doc = Wire.parse(Wire.text(draft, 'context')), rows = Wire.rows(doc, 'contexts');
      if (!rows.length && Wire.text(doc, 'kind')) rows.push(doc);
      const kept = rows.filter((row: Record<string, Object>): boolean => Wire.text(row, 'local_transfer') !== this.transfer);
      const expected = new Map<string, string>(), values = new Map<string, string>();
      expected.set(key, original); expected.set(this.key, '');
      if (kept.length !== rows.length) {
        const context = kept.length ? JSON.stringify(Wire.payload(['contexts'], [kept])) : '';
        draft['context'] = context;
        if (Wire.text(draft, 'revision') === this.transfer) draft['revision'] = context || Wire.text(draft, 'text') ? this.transfer + ':settled' : '';
        values.set(key, JSON.stringify(draft));
      }
      const moved = this.stageMedia(refs, images, values);
      this.quarantine = JSON.stringify(Wire.payload(['pending', 'phase', 'note', 'contexts'], [true, 'staged', note, moved]));
      this.media = this.handles(this.quarantine);
      values.set(this.key, this.quarantine);
      await this.local.updateRecords(this.key, this.epoch, values, [], current, expected);
    } catch (error) {
      this.release();
      throw error as Error;
    }
  }

  // Phase-less markers predate the admission fence and may already have been sent.
  staged(): boolean { return Wire.text(Wire.parse(this.quarantine), 'phase') === 'staged'; }

  async submitted(operationId: string): Promise<void> {
    const saved = Wire.parse(this.quarantine);
    saved['phase'] = 'submitted'; saved['operationId'] = operationId;
    const next = JSON.stringify(saved), expected = new Map<string, string>(), values = new Map<string, string>();
    expected.set(this.key, this.quarantine); values.set(this.key, next);
    await this.local.updateRecords(this.key, this.epoch, values, [], (): boolean => this.valid(), expected);
    this.quarantine = next;
  }

  /** Release an unsent or definitively rejected transfer into the latest draft. */
  async reject(current: () => boolean): Promise<ChatDraft> {
    const key = 'draft:' + this.target, raw = await this.local.get(key);
    const data = Wire.parse(raw), draft = new ChatDraft();
    draft.text = Wire.text(data, 'text'); draft.context = Wire.text(data, 'context');
    const saved = Wire.parse(this.quarantine), note = Wire.text(saved, 'note');
    const doc = Wire.parse(draft.context), rows = Wire.rows(doc, 'contexts');
    if (!rows.length && Wire.text(doc, 'kind')) rows.push(doc);
    if (!rows.some((ref: Record<string, Object>): boolean => Wire.text(ref, 'local_transfer') === this.transfer)) {
      rows.push(...Wire.rows(saved, 'contexts'));
    }
    draft.context = JSON.stringify(Wire.payload(['contexts'], [rows]));
    if (note) draft.text = draft.text ? draft.text + '\n\n' + note : note;
    draft.revision = this.transfer;
    const expected = new Map<string, string>(), values = new Map<string, string>();
    expected.set(key, raw); expected.set(this.key, this.quarantine);
    values.set(key, JSON.stringify(draft));
    await this.local.updateRecords(this.key, this.epoch, values, [this.key], current, expected);
    return draft;
  }

  async acknowledge(): Promise<void> {
    if (ForwardTransferCleanup.pending.get(this.key) !== this) this.acquire();
    this.repairing = true;
    await this.repair(true);
  }

  private async repair(first: boolean): Promise<void> {
    if (ForwardTransferCleanup.pending.get(this.key) !== this) return;
    let durable = false;
    try {
      if (this.valid()) {
        await this.local.put(this.key, this.media, this.epoch);
        durable = true;
        const store = new ChatDraftStore(this.local);
        if (this.valid()) await store.removeForwardTransfer(this.target, this.transfer);
        // An edit may already have dropped the refs, but not their photo chunks.
        if (this.valid()) await store.discardForwardMedia(this.target, this.media, '');
        if (this.valid()) await this.local.remove(this.key, this.epoch, this.media);
      }
      this.release();
    } catch (error) {
      setTimeout((): void => { void this.repair(false); }, this.backoff);
      this.backoff = Math.min(60000, this.backoff * 2);
      if (first && !durable) throw error as Error;
    }
  }

  /** A pending marker is not a receipt. Only the same scoped operation can settle it. */
  static async resume(local: LocalStore, scope: string = '',
    settle?: (receipt: ForwardTransferCleanup, target: string, id: string) => Promise<void>): Promise<void> {
    const prefix = 'draftmedia:' + (scope ? '[' + JSON.stringify(scope) + ',' : '');
    for (const key of await local.keys(prefix)) {
      const separator = key.lastIndexOf(':delivered:');
      if (separator < 0 || key.slice(separator + ':delivered:'.length).includes(':')) continue;
      const epoch = local.revision(key), media = await local.get(key);
      if (!media || !local.accepts(key, epoch) || ForwardTransferCleanup.pending.get(key)?.valid()) continue;
      const target = key.slice('draftmedia:'.length, separator), transfer = decodeURIComponent(key.slice(separator + ':delivered:'.length));
      const receipt = new ForwardTransferCleanup(local, target, transfer, media);
      if (!Wire.bool(Wire.parse(media), 'pending')) {
        void receipt.acknowledge().catch((): void => {});
      } else if (settle) {
        receipt.quarantine = media;
        receipt.acquire();
        try { await settle(receipt, target, Wire.text(Wire.parse(media), 'operationId', transfer)); }
        catch (error) {
          // LocalStore rejects stale snapshots and live draft edits separately. Leave this
          // marker for the next reconciliation without blocking other receipts or outboxes.
          const reason = (error as Error).message;
          if (reason !== 'request_updated' && reason !== 'scope_retired') throw error as Error;
        } finally { if (!receipt.repairing) receipt.release(); }
      }
    }
  }

  /** Never publish a delivered selection, including while the retry is waiting on storage. */
  static async restore(local: LocalStore, target: string, draft: ChatDraft): Promise<void> {
    if (!draft.context.includes('"local_transfer"')) return;
    const prefix = ForwardTransferCleanup.prefix(target), epoch = local.revision(prefix);
    const refs = Wire.rows(Wire.parse(draft.context), 'contexts');
    const receipts = new Set<string>();
    for (const ref of refs) {
      const id = Wire.text(ref, 'local_transfer');
      if (!id || receipts.has(id)) continue;
      const key = prefix + encodeURIComponent(id);
      if (ForwardTransferCleanup.pending.get(key)?.valid()) receipts.add(id);
      else {
        const media = await local.get(key);
        if (!local.accepts(prefix, epoch)) throw new Error('scope_retired');
        if (!media) continue;
        receipts.add(id);
        if (!Wire.bool(Wire.parse(media), 'pending') && !ForwardTransferCleanup.pending.get(key)?.valid()) {
          void new ForwardTransferCleanup(local, target, id, media).acknowledge().catch((): void => {});
        }
      }
    }
    const suppressed = (id: string): boolean => receipts.has(id) || !!ForwardTransferCleanup.pending.get(prefix + encodeURIComponent(id))?.valid();
    const kept = refs.filter((ref: Record<string, Object>): boolean => !suppressed(Wire.text(ref, 'local_transfer')));
    if (kept.length === refs.length) return;
    draft.context = kept.length ? JSON.stringify(Wire.payload(['contexts'], [kept])) : '';
    if (suppressed(draft.revision)) draft.revision = draft.text || draft.context ? draft.revision + ':settled' : '';
  }
}
