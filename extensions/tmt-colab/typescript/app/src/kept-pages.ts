import type { RetainedFold } from './connection.js';
import { STATE_BYTES } from './fold-protocol.js';

/** Each kept page holds its decoder's Worker and the page's text in memory. */
const KEPT = 3;
/** For all of them together: what one page may hold at most. */
const KEPT_BYTES = STATE_BYTES;
const KEPT_MS = 5 * 60_000;

/** The applied state of the pages this window left last, so that going back to one reads only what
 * changed (#8815). It grants nothing: the next connection proves its owner, epoch and stream
 * positions first, as after a lost connection, and reads the page from the start when it cannot. */
export class KeptPages {
  #pages = new Map<string, { state: RetainedFold; timer: ReturnType<typeof setTimeout> }>();
  #closed = false;
  keep(pageId: string, state: RetainedFold) {
    this.drop(pageId);
    if (this.#closed) return state.fold.close();
    const timer = setTimeout(() => this.drop(pageId), KEPT_MS);
    this.#pages.set(pageId, { state, timer });
    for (const oldest of this.#pages.keys()) {
      if (this.#pages.size <= KEPT && this.#bytes() <= KEPT_BYTES) break;
      this.drop(oldest);
    }
  }
  #bytes() {
    let bytes = 0;
    for (const { state } of this.#pages.values()) bytes += state.bytes;
    return bytes;
  }
  /** A page that is gone from the verified list, or has a new key, is not kept any longer. */
  only(pages: readonly { pageId: string; epoch: string }[]) {
    for (const [pageId, { state }] of this.#pages)
      if (!pages.some((page) => page.pageId === pageId && page.epoch === state.objects.epoch))
        this.drop(pageId);
  }
  /** Hands the state over: whoever takes it closes it. */
  take(pageId: string): RetainedFold | null {
    const page = this.#pages.get(pageId);
    if (!page) return null;
    clearTimeout(page.timer);
    this.#pages.delete(pageId);
    return page.state;
  }
  drop(pageId: string) {
    this.take(pageId)?.fold.close();
  }
  clear() {
    for (const pageId of this.#pages.keys()) this.drop(pageId);
  }
  close() {
    this.#closed = true;
    this.clear();
  }
}
