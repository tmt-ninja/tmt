import type { attachment } from '@tmt/colab-client';
import type { AttachmentBinding } from './attachment-service.js';
import { previewType, RASTER_TYPES } from './attachment-file.js';
import { rasterDataUrl, supportsRasterBlob } from './attachment-raster.js';
import { readFailure } from './attachments.js';
import { IMAGE_BYTES, IMAGE_REFERENCES, type ImageDisplay } from './document-images.js';

type Descriptor = attachment.AttachmentDescriptor;
type Listener = { priority(): number; changed(): void };

// Each original has one outstanding range. Leave half of the eight-request budget for other work.
const PARALLEL_IMAGES = 4;
const BACKOFF_MS = [100, 300] as const;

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
  private listed = new Map<string, string>();
  private active = 0;
  private bytes = 0;
  private scheduled = false;
  private closed = false;

  constructor(
    private readonly binding: AttachmentBinding,
    private readonly scope: string | undefined,
    private readonly blobImages = supportsRasterBlob,
  ) {}

  matches(binding: AttachmentBinding | undefined, scope: string | undefined): boolean {
    return !this.closed && this.binding === binding && this.scope === scope;
  }

  private standing(): boolean {
    return this.matches(this.binding, this.binding.scope?.());
  }

  sync(descriptors: readonly Descriptor[]): void {
    this.listed = new Map(
      descriptors.map((descriptor) => [descriptor.attachmentId, identity(descriptor)]),
    );
    for (const entry of this.entries.values()) {
      if (this.listed.get(entry.descriptor.attachmentId) !== entry.key) this.drop(entry);
    }
  }

  close(): void {
    this.closed = true;
    for (const entry of this.entries.values()) this.drop(entry);
  }

  private drop(entry: Entry): void {
    clearTimeout(entry.backoff);
    if (entry.result && 'url' in entry.result && entry.result.url.startsWith('blob:'))
      URL.revokeObjectURL(entry.result.url);
    this.entries.delete(entry.descriptor.attachmentId);
    this.bytes -= entry.chargedBytes;
    this.notify(entry);
  }

  result(descriptor: Descriptor): ImageDisplay | undefined {
    if (!this.standing()) return;
    const entry = this.entries.get(descriptor.attachmentId);
    if (entry?.key === identity(descriptor)) return entry.result;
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
    if (!this.standing()) return () => {};
    const key = identity(descriptor);
    let entry = this.entries.get(descriptor.attachmentId);
    if (entry && entry.key !== key) {
      this.drop(entry);
      entry = undefined;
    }
    if (!entry) {
      if (this.result(descriptor)) return () => {};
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

  /** A viewer joins the same queue and cache as tiles. Abort releases only its demand. */
  load(descriptor: Descriptor, signal: AbortSignal): Promise<string> {
    const admitted = () =>
      this.standing() && this.listed.get(descriptor.attachmentId) === identity(descriptor);
    return new Promise((resolve, reject) => {
      let stop: (() => void) | undefined;
      const finish = (url?: string) => {
        signal.removeEventListener('abort', cancelled);
        stop?.();
        if (url) resolve(url);
        else reject(new Error('Image is unavailable'));
      };
      const cancelled = () => finish();
      const check = () => {
        if (signal.aborted || !admitted()) return finish();
        const result = this.result(descriptor);
        if (result) finish('url' in result ? result.url : undefined);
      };
      if (signal.aborted || !admitted()) return finish();
      this.retry(descriptor);
      stop = this.watch(descriptor, { priority: () => 0, changed: check });
      signal.addEventListener('abort', cancelled, { once: true });
      check();
    });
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
    if (this.scheduled) return;
    this.scheduled = true;
    // Defer until all blocks from this commit have registered their viewport positions.
    queueMicrotask(() => {
      this.scheduled = false;
      if (!this.standing()) {
        this.close();
        return;
      }
      const waiting = [...this.entries.values()]
        .filter(
          (entry) => !entry.result && !entry.running && !entry.backoff && entry.listeners.size,
        )
        .map((entry) => ({
          entry,
          priority: Math.min(...[...entry.listeners].map((listener) => listener.priority())),
        }))
        .sort((a, b) => a.priority - b.priority);
      for (const { entry } of waiting.slice(0, PARALLEL_IMAGES - this.active))
        void this.read(entry);
    });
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
      const delay = BACKOFF_MS[entry.attempts++];
      if ((failure === 'unavailable' || failure === 'changed') && delay !== undefined) {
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
      if (this.current(entry) && entry.result) this.notify(entry);
      this.schedule();
    }
  }
}
