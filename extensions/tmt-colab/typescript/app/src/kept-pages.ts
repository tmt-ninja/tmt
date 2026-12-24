import type { VerifiedAsks } from './ask-records.js';
import type { RetainedFold } from './connection.js';
import type { PageChannel } from './page-channel.js';

/** What a kept page costs beside its text: its decoder's Worker. */
const WORKER_BYTES = 8 * 1024 * 1024;
/** For all of them together. */
const KEPT_BYTES = 128 * 1024 * 1024;

/** All a page that is left goes on from: its applied updates, and where it stood in the page store. */
export interface KeptPage {
  readonly state: RetainedFold;
  readonly texts: PageChannel;
  /** The asks whose signatures were verified; each is known by its own bytes. */
  readonly asks: VerifiedAsks;
}

/** The pages this window left, so that going back to one reads only what changed (#8815). It
 * grants nothing: the next connection proves its owner, epoch and stream positions first, as after
 * a lost connection, and reads the page from the start when it cannot. Memory is the only limit;
 * the page left longest ago goes first. */
export class KeptPages {
  #pages = new Map<string, KeptPage>();
  #leaving = new Map<string, Promise<void>>();
  #closed = false;
  /** A page that was left while its last change was on its way: it is kept, or not, once `done`. */
  leaving(pageId: string, done: Promise<void>) {
    this.#leaving.set(pageId, done);
    void done.finally(() => {
      if (this.#leaving.get(pageId) === done) this.#leaving.delete(pageId);
    });
  }
  /** Until the page is no longer being left. */
  async left(pageId: string): Promise<void> {
    await this.#leaving.get(pageId);
  }
  /** Takes over both; the caller holds `texts` for it. */
  keep(pageId: string, page: KeptPage) {
    this.drop(pageId);
    this.#pages.set(pageId, page);
    if (this.#closed) return this.clear();
    for (const oldest of this.#pages.keys()) {
      if (this.#bytes() <= KEPT_BYTES) break;
      this.drop(oldest);
    }
  }
  #bytes() {
    let bytes = 0;
    for (const { state } of this.#pages.values()) bytes += WORKER_BYTES + state.bytes;
    return bytes;
  }
  /** A page that is gone from the verified list, or has a new key, is not kept any longer. */
  only(pages: readonly { pageId: string; epoch: string }[]) {
    for (const [pageId, { state }] of this.#pages)
      if (!pages.some((page) => page.pageId === pageId && page.epoch === state.objects.epoch))
        this.drop(pageId);
  }
  /** Hands the page over: whoever takes it closes it. */
  take(pageId: string): KeptPage | undefined {
    const page = this.#pages.get(pageId);
    this.#pages.delete(pageId);
    return page;
  }
  drop(pageId: string) {
    const page = this.take(pageId);
    page?.state.fold.close();
    page?.texts.close();
  }
  clear() {
    for (const pageId of this.#pages.keys()) this.drop(pageId);
  }
  close() {
    this.#closed = true;
    this.clear();
  }
}
