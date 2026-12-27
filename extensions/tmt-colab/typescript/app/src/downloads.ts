import { requireValue } from '@tmt/colab-client';
import type { ExportBundle } from './export.js';
import type { ExportFile } from './export-files.js';

/** Parent-only blob download lifecycle: one URL per request, revoked after hand-off and
 * on close. A request is not evidence of a saved file. */
export class BlobDownloads {
  #urls = new Map<string, ReturnType<typeof setTimeout>>();
  #closed = false;
  request(blob: Blob, filename: string): void {
    requireValue(!this.#closed);
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement('a');
    try {
      anchor.href = url;
      anchor.download = filename;
      anchor.hidden = true;
      document.body.append(anchor);
      anchor.click();
      // Let the browser consume its download request before revoking the URL.
      this.#urls.set(
        url,
        setTimeout(() => this.#revoke(url), 1000),
      );
    } catch (error) {
      URL.revokeObjectURL(url);
      throw error;
    } finally {
      anchor.remove();
    }
  }
  #revoke(url: string) {
    clearTimeout(this.#urls.get(url));
    this.#urls.delete(url);
    URL.revokeObjectURL(url);
  }
  close() {
    this.#closed = true;
    for (const url of this.#urls.keys()) this.#revoke(url);
  }
}

/** The export bundle's files through the shared download lifecycle. */
export class Downloads {
  #blobs = new BlobDownloads();
  constructor(readonly bundle: ExportBundle) {}
  request(name: ExportFile): void {
    this.#blobs.request(this.bundle.blob(name), this.bundle.downloadName(name));
  }
  close() {
    this.#blobs.close();
  }
}
