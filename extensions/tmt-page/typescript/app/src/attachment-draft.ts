import type { FrozenAttachmentUpload } from './attachment-channel.js';
import {
  attachmentFilename,
  refuseFile,
  storedMediaType,
  type FileRefusal,
} from './attachment-file.js';
import {
  AttachmentUploadError,
  type AttachmentBinding,
  type AttachmentTarget,
  type RefusalReason,
  type StoredAttachment,
} from './attachment-service.js';
import type { MessageAttachments } from './thread-store.js';
import { rasterDataUrl } from './attachment-raster.js';

export type ChipState =
  | { kind: 'ready' }
  | { kind: 'uploading'; sent: number; total: number }
  | { kind: 'stored'; stored: StoredAttachment }
  /** Not usable as it is; the local bytes upload again under a fresh original. */
  | { kind: 'again'; why: 'page-changed' | 'not-stored'; old?: FrozenAttachmentUpload }
  /** Possibly stored. Only status of this same original, or removal, resolves it. */
  | { kind: 'unknown'; original: FrozenAttachmentUpload }
  | {
      kind: 'refused';
      reason: RefusalReason;
      usage?: import('./attachment-channel.js').UsageDetails;
    };

export interface Chip {
  id: string;
  filename: string;
  mediaType: string;
  size: number;
  state: ChipState;
  /** Files that came in as one name the same: they also go together. */
  together?: string;
}
export interface Notice {
  id: string;
  filename: string;
  reason: FileRefusal | 'unreadable';
}
export interface DraftSnapshot {
  chips: readonly Chip[];
  notices: readonly Notice[];
  messageId: string;
}
export type PrepareResult =
  | { ok: true; attach: MessageAttachments | undefined }
  | { ok: false; why: 'unknown' | 'refused' | 'failed' };

/** One composer's attachments. Picking, pasting and dropping only add local chips:
 * nothing is stored, sent or prepared until `prepare` runs inside an explicit Send, and
 * the message text is never read or changed here. Local bytes stay with the chip so a
 * stale or lost upload attaches again without asking for the file a second time. */
export class AttachmentDraft {
  #chips: (Chip & { bytes: Uint8Array })[] = [];
  #notices: Notice[] = [];
  #messageId = crypto.randomUUID();
  #listeners = new Set<() => void>();
  #snapshot: DraftSnapshot;
  #previews = new Map<string, Promise<string | undefined>>();
  /** How far each chip's upload came; what goes on after a cut goes on from there. */
  #reached = new Map<string, { sent: number; total: number }>();
  /** Files that were given and are still being read: each says whether all of them became chips. */
  #reading = new Set<Promise<boolean>>();
  /** The binding is read at each use: it may appear or be replaced while the composer lives. */
  constructor(
    private source: () => AttachmentBinding | undefined,
    /** Where uploads belong at the moment they run; a message draft uses its own ID. */
    private target?: () => AttachmentTarget,
  ) {
    this.#snapshot = this.#view();
  }
  get binding(): AttachmentBinding {
    const binding = this.source();
    if (!binding) throw new Error('Attachments are unavailable');
    return binding;
  }
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };
  getSnapshot = () => this.#snapshot;
  #view(): DraftSnapshot {
    return {
      chips: this.#chips.map(({ bytes: _bytes, ...chip }) => ({ ...chip })),
      notices: [...this.#notices],
      messageId: this.#messageId,
    };
  }
  #emit() {
    this.#snapshot = this.#view();
    for (const listener of this.#listeners) listener();
  }
  #set(id: string, state: ChipState) {
    const chip = this.#chips.find((c) => c.id === id);
    if (chip) chip.state = state;
    this.#emit();
  }
  #progress(id: string, sent: number, total: number) {
    this.#reached.set(id, { sent, total });
    this.#set(id, { kind: 'uploading', sent, total });
  }
  /** The part of the picked bytes that is stored, 0 to 99: they are read back before the message is
   * recorded, and only that ends it. */
  get uploaded() {
    let done = 0,
      all = 0;
    for (const { id, size, state } of this.#chips) {
      all += size;
      const reached = state.kind === 'unknown' ? this.#reached.get(id) : state;
      if (state.kind === 'stored') done += size;
      else if (reached && 'sent' in reached) done += (size * reached.sent) / reached.total;
    }
    return all ? Math.min(99, Math.floor((100 * done) / all)) : 0;
  }
  get uploading() {
    return this.#chips.some((c) => c.state.kind === 'uploading');
  }
  /** A display copy of already-picked bytes, never a read/upload or a snapshot byte field.
   * The chip lifetime owns it: removal, publication or disposal invalidates late results. */
  preview(id: string): Promise<string | undefined> {
    const chip = this.#chips.find((value) => value.id === id);
    if (!chip) return Promise.resolve(undefined);
    const held = this.#previews.get(id);
    if (held) return held;
    const work = rasterDataUrl(chip.mediaType, chip.bytes)
      .then((url) => (this.#chips.includes(chip) ? url : undefined))
      .catch(() => undefined);
    this.#previews.set(id, work);
    return work;
  }
  async add(files: readonly File[]) {
    await this.#read(async () => {
      const messageId = this.#messageId;
      let all = true;
      for (const file of files) {
        all = (await this.#take([file])) && all;
        if (this.#messageId !== messageId) return false;
      }
      return all;
    });
  }
  /** Files that mean nothing without each other: all of them become chips, or none. A refusal names
   * the first one. */
  async addTogether(files: readonly File[]) {
    await this.#read(() => this.#take(files));
  }
  async #read(work: () => Promise<boolean>) {
    const reading = work();
    this.#reading.add(reading);
    try {
      await reading;
    } finally {
      this.#reading.delete(reading);
    }
  }
  /** Waits for the files that are still being read, so what is sent has every file that was given
   * before (#9494). False when one of them did not become a chip: its notice says why. */
  async whole(): Promise<boolean> {
    if (!this.#reading.size) return true;
    return (await Promise.all(this.#reading)).every(Boolean);
  }
  async #take(files: readonly File[]): Promise<boolean> {
    const messageId = this.#messageId;
    const refused = (sizes: readonly number[]) => {
      for (const [at, size] of sizes.entries()) {
        const reason = refuseFile(size, this.#chips.length + at);
        if (reason) return reason;
      }
      return undefined;
    };
    const refuse = (reason: Notice['reason']) => {
      const filename = attachmentFilename(files[0]!.name);
      this.#notices.push({ id: crypto.randomUUID(), filename, reason });
      this.#emit();
      return false;
    };
    const refusal = refused(files.map(({ size }) => size));
    if (refusal) return refuse(refusal);
    let read: Uint8Array[];
    try {
      read = await Promise.all(files.map(async (file) => new Uint8Array(await file.arrayBuffer())));
    } catch {
      if (this.#messageId === messageId) refuse('unreadable');
      return false;
    }
    if (this.#messageId !== messageId) return false;
    // A file may have changed since it was picked, and others may have come meanwhile; the bytes
    // read are the truth.
    const again = refused(read.map(({ length }) => length));
    if (again) return refuse(again);
    const together = files.length > 1 ? crypto.randomUUID() : undefined;
    for (const [at, bytes] of read.entries())
      this.#chips.push({
        id: crypto.randomUUID(),
        filename: attachmentFilename(files[at]!.name),
        mediaType: storedMediaType(bytes),
        size: bytes.length,
        bytes,
        state: { kind: 'ready' },
        ...(together && { together }),
      });
    this.#emit();
    return true;
  }
  dismiss(id: string) {
    this.#notices = this.#notices.filter((n) => n.id !== id);
    this.#emit();
  }
  /** Removes the chip; whatever it left in storage is released best effort. */
  remove(id: string) {
    const chip = this.#chips.find((c) => c.id === id);
    if (!chip || chip.state.kind === 'uploading') return;
    this.#chips = this.#chips.filter((c) => c !== chip);
    this.#previews.delete(id);
    this.#reached.delete(id);
    this.#release(chip.state);
    this.#emit();
  }
  #release(state: ChipState) {
    const original =
      state.kind === 'stored'
        ? state.stored.original
        : state.kind === 'unknown'
          ? state.original
          : state.kind === 'again'
            ? state.old
            : undefined;
    if (original) void this.source()?.discard(original);
  }
  /** An explicit second try after a refusal. Nothing was stored, so the bytes simply go again. */
  retry(id: string) {
    const chip = this.#chips.find((c) => c.id === id);
    if (chip?.state.kind === 'refused') this.#set(id, { kind: 'ready' });
  }
  /** Asks status of the same original; a pending transfer continues, never replays. */
  async check(id: string) {
    const chip = this.#chips.find((c) => c.id === id);
    if (!chip || chip.state.kind !== 'unknown') return;
    const { original } = chip.state;
    this.#set(id, { kind: 'uploading', ...(this.#reached.get(id) ?? { sent: 0, total: 1 }) });
    try {
      const stored = await this.binding.resume(
        original,
        { filename: chip.filename, size: chip.size },
        (sent, total) => this.#progress(id, sent, total),
      );
      this.#set(id, { kind: 'stored', stored });
    } catch (error) {
      this.#set(id, failed(error, original));
    }
  }
  /** Uploads what still needs it, in order, stopping at the first failure. */
  async prepare(): Promise<PrepareResult> {
    const messageId = this.#messageId;
    if (this.#reading.size && !(await this.whole())) return { ok: false, why: 'refused' };
    if (this.#chips.some((c) => c.state.kind === 'unknown')) return { ok: false, why: 'unknown' };
    if (this.#chips.some((c) => c.state.kind === 'refused')) return { ok: false, why: 'refused' };
    // Files can open on the first document before its attachment channel is verified.
    // Settle once for the batch before reading the document target or starting any upload.
    if (this.target && this.#chips.length) {
      try {
        const binding = this.binding;
        await binding.settle?.();
        if (this.binding !== binding) return { ok: false, why: 'failed' };
      } catch {
        return { ok: false, why: 'failed' };
      }
    }
    for (const chip of this.#chips) {
      if (chip.state.kind !== 'ready' && chip.state.kind !== 'again') continue;
      const old = chip.state.kind === 'again' ? chip.state.old : undefined;
      this.#set(chip.id, { kind: 'uploading', sent: 0, total: 1 });
      try {
        const stored = await this.binding.upload(
          { filename: chip.filename, mediaType: chip.mediaType, bytes: chip.bytes },
          this.target?.() ?? { kind: 'message', messageId: this.#messageId },
          (sent, total) => this.#progress(chip.id, sent, total),
        );
        if (old) void this.binding.discard(old);
        this.#set(chip.id, { kind: 'stored', stored });
      } catch (error) {
        this.#set(chip.id, failed(error));
        return { ok: false, why: 'failed' };
      }
    }
    // The composer went away under its upload: a message without its files is never the answer.
    if (this.#messageId !== messageId) return { ok: false, why: 'failed' };
    const stored = this.#chips.flatMap((c) => (c.state.kind === 'stored' ? [c.state.stored] : []));
    return {
      ok: true,
      attach: stored.length ? { messageId: this.#messageId, stored } : undefined,
    };
  }
  /** The connection was lost under `prepare` or the save after it: readies what only that refused,
   * waits until a connection stands, and asks what became of an unconfirmed upload. False when none
   * stands before `until`; an unconfirmed upload is then still to be asked for. */
  async reconnected(until: number): Promise<boolean> {
    for (const { id, state } of this.#chips)
      if (
        state.kind === 'refused' &&
        (state.reason === 'unavailable' || state.reason === 'no-object-channel')
      )
        this.retry(id);
    for (;;) {
      const left = until - Date.now();
      if (left <= 0) return false;
      try {
        await within(this.binding.settle?.(), left);
        if (this.binding.line?.()) break;
      } catch {
        // Not yet.
      }
      await new Promise((resolve) => setTimeout(resolve, RECONNECT_POLL_MS));
    }
    for (const { id, state } of this.#chips) if (state.kind === 'unknown') await this.check(id);
    return true;
  }
  /** An explicit second try of the whole message: a part that was cut off goes on where it stopped,
   * and what was refused goes again. Waits up to `ms` for a lost connection. */
  async again(ms: number): Promise<void> {
    const { line } = this.binding;
    if (line && !this.binding.line?.()) await this.reconnected(Date.now() + ms);
    for (const { id, state } of this.#chips)
      if (state.kind === 'unknown') await this.check(id);
      else this.retry(id);
  }
  /** The page moved after these originals froze their base. */
  stale(ids: readonly string[]) {
    for (const chip of this.#chips)
      if (
        chip.state.kind === 'stored' &&
        ids.includes(chip.state.stored.original.descriptor.attachmentId)
      )
        chip.state = { kind: 'again', why: 'page-changed', old: chip.state.stored.original };
    this.#emit();
  }
  /** The message and its references were published: the chips are done, not released. */
  committed() {
    this.#previews.clear();
    this.#chips = [];
    this.#notices = [];
    this.#messageId = crypto.randomUUID();
    this.#emit();
  }
  /** Leaving the composer unsent releases what it stored; local bytes simply drop. */
  dispose() {
    this.#messageId = crypto.randomUUID();
    this.#previews.clear();
    this.#reached.clear();
    for (const chip of this.#chips) this.#release(chip.state);
    this.#chips = [];
  }
}

const RECONNECT_POLL_MS = 250;
/** `work`, or a rejection once `ms` have passed. */
function within(work: Promise<void> | undefined, ms: number): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('Not connected')), ms);
    Promise.resolve(work)
      .then(resolve, reject)
      .finally(() => clearTimeout(timer));
  });
}

function failed(error: unknown, original?: FrozenAttachmentUpload): ChipState {
  if (error instanceof AttachmentUploadError) {
    const { failure } = error;
    if (failure.kind === 'refused')
      return { kind: 'refused', reason: failure.reason, usage: failure.usage };
    if (failure.kind === 'gone') return { kind: 'again', why: 'not-stored' };
    return { kind: 'unknown', original: failure.original };
  }
  // Anything else after a status question leaves the answer unknown; before one it never started.
  return original ? { kind: 'unknown', original } : { kind: 'refused', reason: 'unavailable' };
}
