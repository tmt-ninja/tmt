import type { FrozenAttachmentUpload } from './attachment-channel.js';
import {
  attachmentFilename,
  GENERIC_MEDIA_TYPE,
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
  /** Its bytes are not here yet; a file that has to be fetched first can take long. */
  | { kind: 'reading'; end(): void }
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
  | { ok: false; why: 'unread' | 'unknown' | 'refused' | 'failed' };

/** One composer's attachments. Picking, pasting and dropping only add local chips:
 * nothing is stored, sent or prepared until `prepare` runs inside an explicit Send, and
 * the message text is never read or changed here. Local bytes stay with the chip so a
 * stale or lost upload attaches again without asking for the file a second time. */
export class AttachmentDraft {
  #chips: (Chip & { bytes: Uint8Array })[] = [];
  #notices: Notice[] = [];
  #messageId = crypto.randomUUID();
  /** The words that the files were last sent with. */
  #words: string | undefined;
  #listeners = new Set<() => void>();
  #snapshot: DraftSnapshot;
  #previews = new Map<string, Promise<string | undefined>>();
  /** How far each chip's upload came; what goes on after a cut goes on from there. */
  #reached = new Map<string, { sent: number; total: number }>();
  /** Files that were given and are still being read: each says whether they are there to send. */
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
  get reading() {
    return this.#chips.some((c) => c.state.kind === 'reading');
  }
  get uploading() {
    return this.#chips.some((c) => c.state.kind === 'uploading');
  }
  /** A display copy of already-picked bytes, never a read/upload or a snapshot byte field.
   * The chip lifetime owns it: removal, publication or disposal invalidates late results. */
  preview(id: string): Promise<string | undefined> {
    const chip = this.#chips.find((value) => value.id === id);
    if (!chip || chip.state.kind === 'reading') return Promise.resolve(undefined);
    const held = this.#previews.get(id);
    if (held) return held;
    const work = rasterDataUrl(chip.mediaType, chip.bytes)
      .then((url) => (this.#chips.includes(chip) ? url : undefined))
      .catch(() => undefined);
    this.#previews.set(id, work);
    return work;
  }
  async add(files: readonly File[]) {
    await Promise.all(files.map((file) => this.#read(this.#take([file]))));
  }
  /** Files that mean nothing without each other: all of them become chips, or none. A refusal names
   * the first one. */
  async addTogether(files: readonly File[]) {
    await this.#read(this.#take(files));
  }
  async #read(reading: Promise<boolean>) {
    this.#reading.add(reading);
    await reading;
    this.#reading.delete(reading);
  }
  /** Waits for the files that are still being read, so what is sent has every file that was given
   * before (#9494). False as soon as one of them is not there to send: it was taken away, or its
   * notice says why. */
  async whole(): Promise<boolean> {
    const missing = Promise.withResolvers<boolean>();
    const all = [...this.#reading].map((reading) =>
      reading.then((there) => there || missing.resolve(false)),
    );
    return Promise.race([missing.promise, Promise.all(all).then(() => true)]);
  }
  /** The files are chips from the start, so a long read shows, keeps its place and can be ended. */
  async #take(files: readonly File[]): Promise<boolean> {
    const first = this.#chips.length;
    const refuse = (reason: Notice['reason']) => {
      const filename = attachmentFilename(files[0]!.name);
      this.#notices.push({ id: crypto.randomUUID(), filename, reason });
      this.#emit();
      return false;
    };
    const refused = (sizes: readonly number[]) =>
      sizes.map((size, at) => refuseFile(size, first + at)).find((reason) => reason);
    const refusal = refused(files.map(({ size }) => size));
    if (refusal) return refuse(refusal);
    const together = files.length > 1 ? crypto.randomUUID() : undefined;
    const ended = Promise.withResolvers<undefined>();
    const chips = files.map((file): Chip & { bytes: Uint8Array } => ({
      id: crypto.randomUUID(),
      filename: attachmentFilename(file.name),
      // The name's type, until the bytes tell the true one.
      mediaType: file.type || GENERIC_MEDIA_TYPE,
      size: file.size,
      bytes: new Uint8Array(),
      state: { kind: 'reading', end: () => ended.resolve(undefined) },
      ...(together && { together }),
    }));
    this.#chips.push(...chips);
    this.#emit();
    let reason: Notice['reason'] | undefined;
    try {
      const read = await Promise.race([
        Promise.all(files.map(async (file) => new Uint8Array(await file.arrayBuffer()))),
        ended.promise,
      ]);
      if (!read) return false;
      // A file may have changed since it was picked; the bytes read are the truth.
      reason = refused(read.map(({ length }) => length));
      if (!reason) {
        for (const [at, bytes] of read.entries())
          Object.assign(chips[at]!, {
            mediaType: storedMediaType(bytes),
            size: bytes.length,
            bytes,
            state: { kind: 'ready' },
          });
        this.#emit();
        return true;
      }
    } catch {
      reason = 'unreadable';
    }
    this.#chips = this.#chips.filter((chip) => !chips.includes(chip));
    return refuse(reason);
  }
  dismiss(id: string) {
    this.#notices = this.#notices.filter((n) => n.id !== id);
    this.#emit();
  }
  /** Removes the chip; whatever it left in storage is released best effort. */
  remove(id: string) {
    const chip = this.#chips.find((c) => c.id === id);
    if (!chip || chip.state.kind === 'uploading') return;
    // Files that mean nothing without each other also go together while they are read.
    const gone =
      chip.state.kind === 'reading' && chip.together
        ? this.#chips.filter(({ together }) => together === chip.together)
        : [chip];
    this.#chips = this.#chips.filter((c) => !gone.includes(c));
    this.#previews.delete(id);
    this.#reached.delete(id);
    this.#release(chip.state);
    this.#emit();
  }
  #release(state: ChipState) {
    if (state.kind === 'reading') state.end();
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
    if (this.#reading.size && !(await this.whole())) return { ok: false, why: 'unread' };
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
  /** `prepare` for a message or an answer: a connection lost on the way is no answer about a file,
   * so the same files go on over the next one (#7613). It waits for connections for up to `ms` in
   * all, however long the uploads take, and ends with the fifth that is lost: an answer that never
   * comes loses each of them. Whatever else fails is told at once. */
  async prepareThrough(ms = FILES_RECONNECT_MS): Promise<PrepareResult> {
    const messageId = this.#messageId;
    for (let left = ms, lines = 1; ; lines++) {
      const line = this.source()?.line?.();
      const prepared = await this.prepare();
      if (prepared.ok || prepared.why === 'unread') return prepared;
      const now = this.source();
      if (!now?.line || (line && line === now.line()) || lines === LINES) return prepared;
      const lost = Date.now();
      if (!(await this.#stands(lost + left))) return prepared;
      left -= Date.now() - lost;
      await this.#checkUnknown();
      // The composer went away meanwhile: its message is not sent without its files.
      if (this.#messageId !== messageId) return prepared;
    }
  }
  /** The connection was lost under `prepare` or the save after it: readies what only that refused,
   * waits until a connection stands, and asks what became of an unconfirmed upload. False when none
   * stands before `until`; an unconfirmed upload is then still to be asked for. */
  async reconnected(until: number): Promise<boolean> {
    if (!(await this.#stands(until))) return false;
    await this.#checkUnknown();
    return true;
  }
  async #checkUnknown() {
    for (const { id, state } of this.#chips) if (state.kind === 'unknown') await this.check(id);
  }
  /** Readies what only the lost connection refused, and waits until one stands. */
  async #stands(until: number): Promise<boolean> {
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
        if (this.binding.line?.()) return true;
      } catch {
        // Not yet.
      }
      await new Promise((resolve) => setTimeout(resolve, RECONNECT_POLL_MS));
    }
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
  /** The words that this Send has. Other words than before are another message, with an ID of its own:
   * its files go up again, and what the first message left stays, as the page may have it (#9798). */
  saying(words: string) {
    if (this.#words !== undefined && this.#words !== words) {
      this.#messageId = crypto.randomUUID();
      this.#reached.clear();
      for (const chip of this.#chips)
        if (['stored', 'unknown', 'again'].includes(chip.state.kind))
          chip.state = { kind: 'ready' };
      this.#emit();
    }
    this.#words = words;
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
    for (const { state } of this.#chips) if (state.kind === 'reading') state.end();
    this.#previews.clear();
    this.#chips = [];
    this.#notices = [];
    this.#words = undefined;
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
    this.#snapshot = this.#view();
  }
}

/** How long a message with files waits for a lost connection to come back. */
export const FILES_RECONNECT_MS = 30_000;
/** The connections that one message with files may use up. */
const LINES = 5;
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
