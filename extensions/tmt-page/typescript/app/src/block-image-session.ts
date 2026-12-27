import type { attachment } from '@tmt/colab-client';
import { MINT_BATCH } from './attachment-channel.js';
import type { AttachmentBinding } from './attachment-service.js';
import { previewType, RASTER_TYPES } from './attachment-file.js';
import { rasterDataUrl, supportsRasterBlob } from './attachment-raster.js';
import { readFailure } from './attachments.js';
import {
  IMAGE_BYTES,
  IMAGE_REFERENCES,
  imageRetryDelay,
  type ImageDisplay,
} from './document-images.js';

type Descriptor = attachment.AttachmentDescriptor;
type Listener = { priority(): number; changed(): void };

// Each original has one outstanding range. Leave half of the eight-request budget for other work.
const PARALLEL_IMAGES = 4;

interface Entry {
  descriptor: Descriptor;
  key: string;
  listeners: Set<Listener>;
  result?: ImageDisplay;
  running?: boolean;
  backoff?: ReturnType<typeof setTimeout>;
  attempts: number;
  chargedBytes: number;
}

const identity = (descriptor: Descriptor) => JSON.stringify(descriptor);

/** One block page's verified full-size raster copies, bounded reads, and display URL lifetime. */
export class BlockImageSession {
  private readonly entries = new Map<string, Entry>();
  private active = 0;
  private bytes = 0;
  private scheduled = false;
  private preparing = false;
  private closed = false;
  /** Images read before the connection was replaced, each shown until its new read settled. */
  private readonly kept = new Map<string, { key: string; url: string }>();

  constructor(
    private readonly binding: AttachmentBinding,
    private readonly scope: string | undefined,
    private readonly blobImages = supportsRasterBlob,
    before?: BlockImageSession,
  ) {
    if (!before?.holds(binding)) return;
    for (const [id, image] of before.kept) this.kept.set(id, image);
    before.kept.clear();
    for (const [id, entry] of before.entries)
      if (entry.result && 'url' in entry.result) {
        this.release(id);
        this.kept.set(id, { key: entry.key, url: entry.result.url });
        entry.result = undefined;
      }
  }

  /** Whether what was read may still be shown: also while the connection is away, never after
   * the access ended. */
  holds(binding: AttachmentBinding | undefined): boolean {
    return !this.closed && this.binding === binding && binding.scope?.() !== 'blocked';
  }

  matches(binding: AttachmentBinding | undefined, scope: string | undefined): boolean {
    return !this.closed && this.binding === binding && this.scope === scope;
  }

  private standing(): boolean {
    return this.matches(this.binding, this.binding.scope?.());
  }

  sync(descriptors: readonly Descriptor[]): void {
    const listed = new Map(
      descriptors.map((descriptor) => [descriptor.attachmentId, identity(descriptor)]),
    );
    for (const entry of this.entries.values()) {
      if (listed.get(entry.descriptor.attachmentId) !== entry.key) this.drop(entry);
    }
    for (const [id, image] of this.kept) if (listed.get(id) !== image.key) this.release(id);
  }

  close(): void {
    this.closed = true;
    for (const entry of this.entries.values()) this.drop(entry);
    for (const id of this.kept.keys()) this.release(id);
  }

  /** Read on after the connection came back unchanged. */
  resume(): void {
    this.schedule();
  }

  private release(id: string): void {
    const url = this.kept.get(id)?.url;
    if (url?.startsWith('blob:')) URL.revokeObjectURL(url);
    this.kept.delete(id);
  }

  private drop(entry: Entry): void {
    clearTimeout(entry.backoff);
    if (entry.result && 'url' in entry.result && entry.result.url.startsWith('blob:'))
      URL.revokeObjectURL(entry.result.url);
    this.entries.delete(entry.descriptor.attachmentId);
    this.bytes -= entry.chargedBytes;
  }

  result(descriptor: Descriptor): ImageDisplay | undefined {
    if (!this.holds(this.binding)) return;
    const key = identity(descriptor);
    const entry = this.entries.get(descriptor.attachmentId);
    const kept = this.kept.get(descriptor.attachmentId);
    const shown = kept?.key === key ? { url: kept.url } : undefined;
    if (entry?.key === key) return entry.result ?? shown;
    if (shown) return shown;
    if (!(RASTER_TYPES as readonly string[]).includes(descriptor.mediaType)) {
      return { reason: 'unsupported' };
    }
    if (
      this.entries.size >= IMAGE_REFERENCES ||
      this.bytes + Number(descriptor.plaintextBytes) > IMAGE_BYTES
    ) {
      return { reason: 'limit' };
    }
  }

  watch(descriptor: Descriptor, listener: Listener): () => void {
    if (!this.holds(this.binding)) return () => {};
    const key = identity(descriptor);
    let entry = this.entries.get(descriptor.attachmentId);
    if (entry && entry.key !== key) {
      this.drop(entry);
      entry = undefined;
    }
    if (!entry) {
      const known = this.result(descriptor);
      if (known && 'reason' in known) return () => {};
      const chargedBytes = Number(descriptor.plaintextBytes);
      entry = { descriptor, key, chargedBytes, attempts: 0, listeners: new Set() };
      this.entries.set(descriptor.attachmentId, entry);
      this.bytes += chargedBytes;
    }
    const watched = entry;
    watched.listeners.add(listener);
    this.schedule();
    return () => watched.listeners.delete(listener);
  }

  retry(descriptor: Descriptor): void {
    const entry = this.entries.get(descriptor.attachmentId);
    if (!this.standing() || !entry || entry.key !== identity(descriptor)) return;
    if (!entry.result || !('reason' in entry.result) || entry.result.reason !== 'unavailable')
      return;
    entry.attempts = 0;
    entry.result = undefined;
    this.notify(entry);
    this.schedule();
  }

  private notify(entry: Entry): void {
    for (const listener of entry.listeners) listener.changed();
  }

  private schedule(): void {
    if (this.scheduled || this.preparing) return;
    this.scheduled = true;
    // Defer until all blocks from this commit have registered their viewport positions.
    queueMicrotask(async () => {
      this.scheduled = false;
      if (!this.standing()) return this.rest();
      const waiting = [...this.entries.values()]
        .filter(
          (entry) => !entry.result && !entry.running && !entry.backoff && entry.listeners.size,
        )
        .map((entry) => ({
          entry,
          priority: Math.min(...[...entry.listeners].map((listener) => listener.priority())),
        }))
        .sort((a, b) => a.priority - b.priority);
      if (this.active === PARALLEL_IMAGES || !waiting.length) return;
      const visible = waiting.filter(({ priority }) => priority === 0).slice(0, MINT_BATCH);
      if (visible.length > 1 && this.binding.prepareDocumentReads) {
        this.preparing = true;
        try {
          await this.binding.prepareDocumentReads(visible.map(({ entry }) => entry.descriptor));
        } catch {
          // Individual reads retain their ordinary admission and retry path.
        } finally {
          this.preparing = false;
        }
      }
      if (!this.standing()) return this.rest();
      const now = waiting.filter(({ entry }) => this.current(entry) && entry.listeners.size);
      for (const { entry } of now.slice(0, PARALLEL_IMAGES - this.active)) void this.read(entry);
      if (now.length < waiting.length && this.active < PARALLEL_IMAGES) this.schedule();
    });
  }

  /** Without a standing connection nothing is read; without the access nothing is kept either. */
  private rest(): void {
    if (!this.holds(this.binding)) this.close();
  }

  private current(entry: Entry): boolean {
    return this.standing() && this.entries.get(entry.descriptor.attachmentId) === entry;
  }

  private async read(entry: Entry): Promise<void> {
    entry.running = true;
    this.active++;
    const { descriptor } = entry;
    let bytes: Uint8Array | undefined;
    try {
      bytes = await this.binding.open({ kind: 'document' }, descriptor);
      if (!this.current(entry)) return;
      const type = previewType(descriptor.mediaType, bytes);
      if (!type) {
        entry.result = { reason: 'unsupported' };
      } else {
        const blobImages = await this.blobImages();
        if (!this.current(entry)) return;
        if (blobImages) {
          entry.result = { url: URL.createObjectURL(new Blob([new Uint8Array(bytes)], { type })) };
        } else {
          const url = await rasterDataUrl(type, bytes);
          if (this.current(entry)) entry.result = { url };
        }
      }
    } catch (error) {
      if (!this.current(entry)) return;
      const failure = readFailure(error);
      const delay = imageRetryDelay(failure, entry.attempts++);
      if (delay !== undefined) {
        entry.backoff = setTimeout(() => {
          entry.backoff = undefined;
          this.schedule();
        }, delay);
      } else {
        entry.result = { reason: failure === 'denied' ? 'not-here' : 'unavailable' };
      }
    } finally {
      bytes?.fill(0);
      entry.running = false;
      this.active--;
      if (this.current(entry) && entry.result) {
        this.release(descriptor.attachmentId);
        this.notify(entry);
      }
      this.schedule();
    }
  }
}
