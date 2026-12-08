import type { attachment } from '@tmt/colab-client';
import type { AttachmentBinding } from './attachment-service.js';
import { RASTER_TYPES } from './attachment-file.js';
import { rasterDataUrl } from './attachment-raster.js';
import { readFailure } from './attachments.js';

export const IMAGE_BYTES = 64 * 1024 * 1024;
export const IMAGE_REFERENCES = 128;
/** Reads of one image while the page keeps moving under it. */
const CHANGED_READS = 3;
export const IMAGE_REFERENCE =
  /^colab-attachment:(?:[0-9a-f]{8}|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})$/;
export type ImageReason = 'unavailable' | 'unsupported' | 'not-here' | 'limit';
export type ImageDisplay = { url: string } | { reason: ImageReason };
export type DocumentImage = { reference: string } & ImageDisplay;
export interface DocumentImageInput {
  binding?: AttachmentBinding;
  descriptors: readonly attachment.AttachmentDescriptor[];
  /** False while the page cannot read its attachments yet: its binding is still verifying, or has
   * lost its connection. Nothing is read meanwhile, and a read then is no answer (#6976, #7402). */
  ready?: boolean;
}
/** The binding a page may read its images through now: none until its attachments are ready. */
export function readableBinding(input: DocumentImageInput | undefined) {
  return input?.ready === false ? undefined : input?.binding;
}

/** One render's serial, bounded disclosure. Frame claims select only this page's
 * verified document list; they never supply a descriptor, URL or authority. */
export class DocumentImages {
  private readonly scope: string;
  private readonly cache = new Map<string, ImageDisplay>();
  private readonly seen = new Set<string>();
  private bytes = 0;
  private closed = false;
  private tail = Promise.resolve();
  /** What the frame asked for before the page could read its attachments (#7402). */
  private waiting: { references: readonly string[]; publish(image: DocumentImage): void }[] = [];
  constructor(
    private input: DocumentImageInput,
    private standing: () => boolean,
  ) {
    this.scope = input.binding?.scope?.() ?? '';
  }
  close(): void {
    this.closed = true;
    this.cache.clear();
    this.waiting = [];
  }
  /** Only whether the page can read its attachments changed: the request stands. What was asked
   * while it could not is answered once it can, in the placeholders the frame already drew. False
   * for any other input (another binding, scope or list, or no change), which needs a new request. */
  follow(next: DocumentImageInput): boolean {
    const waited = this.input.ready === false;
    if (
      this.closed ||
      (next.ready === false) === waited ||
      next.binding !== this.input.binding ||
      next.descriptors !== this.input.descriptors ||
      (next.binding?.scope?.() ?? '') !== this.scope
    )
      return false;
    this.input = next;
    if (waited)
      for (const { references, publish } of this.waiting.splice(0))
        void this.resolve(references, publish);
    return true;
  }
  private current(): boolean {
    return !this.closed && this.standing() && (this.input.binding?.scope?.() ?? '') === this.scope;
  }
  resolve(references: readonly string[], publish: (image: DocumentImage) => void): Promise<void> {
    // A read before the page's attachments are ready would fail, and that failure is not an
    // answer: the image stays as the frame drew it until `follow` (#7402).
    if (this.input.ready === false) {
      if (!this.closed) this.waiting.push({ references, publish });
      return this.tail;
    }
    this.tail = this.tail.then(async () => {
      for (const reference of references) {
        if (!this.current()) return;
        if (this.seen.has(reference) || this.seen.size >= IMAGE_REFERENCES) continue;
        this.seen.add(reference);
        const token = reference.slice('colab-attachment:'.length);
        const matches = this.input.descriptors.filter((d) =>
          token.length === 8 ? d.attachmentId.startsWith(token) : d.attachmentId === token,
        );
        let result: ImageDisplay = { reason: this.input.binding ? 'unavailable' : 'not-here' };
        const descriptor =
          IMAGE_REFERENCE.test(reference) && matches.length === 1 ? matches[0] : undefined;
        if (descriptor) {
          const cached = this.cache.get(descriptor.attachmentId);
          if (cached) result = cached;
          else if (!this.input.binding) result = { reason: 'not-here' };
          else if (!(RASTER_TYPES as readonly string[]).includes(descriptor.mediaType))
            result = { reason: 'unsupported' };
          else if (this.bytes + Number(descriptor.plaintextBytes) > IMAGE_BYTES)
            result = { reason: 'limit' };
          else {
            this.bytes += Number(descriptor.plaintextBytes);
            let bytes: Uint8Array | undefined;
            try {
              // A read names the page's revision when it starts; one that moves before the read is
              // admitted ('changed') is read again at the new revision, a bounded few times.
              for (let attempt = 1; ; attempt++) {
                try {
                  bytes = await this.input.binding.open({ kind: 'document' }, descriptor);
                  break;
                } catch (error) {
                  if (readFailure(error) !== 'changed' || attempt === CHANGED_READS) throw error;
                  if (!this.current()) return;
                }
              }
              if (!this.current()) return;
              result = { url: await rasterDataUrl(descriptor.mediaType, bytes) };
            } catch {
              result = { reason: 'unavailable' };
            } finally {
              bytes?.fill(0);
            }
          }
          if (this.current()) this.cache.set(descriptor.attachmentId, result);
        }
        if (this.current()) publish({ reference, ...result });
      }
    });
    return this.tail;
  }
}
