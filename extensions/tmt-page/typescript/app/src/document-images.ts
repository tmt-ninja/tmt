import type { attachment } from '@tmt/colab-client';
import type { AttachmentBinding } from './attachment-service.js';
import { RASTER_TYPES } from './attachment-file.js';
import { rasterDataUrl } from './attachment-raster.js';
import { readFailure, type ReadFailure } from './attachments.js';

export const IMAGE_BYTES = 64 * 1024 * 1024;
export const IMAGE_REFERENCES = 128;
/** A moving revision or a temporary loss of service can clear between image reads. */
export function imageRetryDelay(failure: ReadFailure, attempt: number): number | undefined {
  if (failure === 'changed' || failure === 'unavailable') return [100, 300][attempt];
}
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
  // Only the head of the serial queue can be waiting for readiness or a retry.
  private resume?: () => void;
  private backoff?: ReturnType<typeof setTimeout>;
  constructor(
    private input: DocumentImageInput,
    private standing: () => boolean,
  ) {
    this.scope = input.binding?.scope?.() ?? '';
  }
  close(): void {
    this.closed = true;
    this.cache.clear();
    clearTimeout(this.backoff);
    this.resume?.();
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
    if (waited && this.backoff === undefined) this.resume?.();
    return true;
  }
  private current(): boolean {
    return !this.closed && this.standing() && (this.input.binding?.scope?.() ?? '') === this.scope;
  }
  private async wait(delay?: number) {
    await new Promise<void>((resolve) => {
      this.resume = resolve;
      if (delay !== undefined) this.backoff = setTimeout(resolve, delay);
    });
    this.resume = undefined;
    this.backoff = undefined;
  }
  private async read(binding: AttachmentBinding, descriptor: attachment.AttachmentDescriptor) {
    for (let attempt = 0; ; attempt++) {
      try {
        return await binding.open({ kind: 'document' }, descriptor);
      } catch (error) {
        const delay = imageRetryDelay(readFailure(error), attempt);
        if (!this.current()) return;
        if (delay === undefined) throw error;
        await this.wait(delay);
        // A disconnect during backoff must not consume another attempt.
        while (this.input.ready === false && this.current()) await this.wait();
        if (!this.current()) return;
      }
    }
  }
  resolve(references: readonly string[], publish: (image: DocumentImage) => void): Promise<void> {
    if (this.closed) return Promise.resolve();
    this.tail = this.tail.then(async () => {
      for (const reference of references) {
        while (this.input.ready === false && this.current()) await this.wait();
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
              bytes = await this.read(this.input.binding, descriptor);
              if (!bytes || !this.current()) return;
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
    // A request made while offline is queued for follow(), not a refusal (#7402).
    return this.input.ready === false ? Promise.resolve() : this.tail;
  }
}
