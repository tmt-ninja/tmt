import type { VerifiedAsks } from './ask-records.js';
import type { RetainedFold } from './connection.js';
import type { Drawings } from './diagram-block.js';
import type { OwnerRead } from './owner-activity.js';
import type { PageChannel } from './page-channel.js';
import type { PageView } from './transport.js';

/** What a kept page costs, as measured in Chromium (#9038): the Worker of its decoder, 4.2 to
 * 4.5 MiB on a page of little text, and up to 29 bytes for each byte of the updates it has read. */
const WORKER_BYTES = 5 * 1024 * 1024;
const HELD_PER_BYTE = 32;
/** For all of them together. */
const KEPT_BYTES = 128 * 1024 * 1024;

/** What parts of the page found out for themselves and drew last. Each part writes its own here, and a
 * return starts from it instead of finding it out again (#9038). */
export interface LastDrawn {
  readonly diagrams: Drawings;
  owner?: OwnerRead;
}

/** All a page that is left goes on from: its applied updates, and where it stood in the page store. */
export interface KeptPage {
  readonly state: RetainedFold;
  readonly texts: PageChannel;
  /** The asks whose signatures were verified; each is known by its own bytes. */
  readonly asks: VerifiedAsks;
  readonly shown: ShownPart;
  readonly last: LastDrawn;
}

/** What the page showed beside its document, which a return shows again until its own answers come. */
export interface ShownPart extends Pick<PageView, 'workFacts' | 'todoNumbers'> {
  /** Verified, with the `own` state it was read from. */
  readonly discussion?: Pick<
    PageView,
    'own' | 'asks' | 'threads' | 'threadPresentations' | 'editLocks'
  >;
}

function release({ state, texts }: KeptPage) {
  state.fold.close();
  texts.close();
}

/** The pages this window left, so that going back to one reads only what changed (#8815). It
 * grants nothing: the next connection proves its owner, epoch and stream positions first, as after
 * a lost connection, and reads the page from the start when it cannot. Memory is the only limit;
 * the page left longest ago goes first. */
export class KeptPages {
  #pages = new Map<string, KeptPage>();
  #leaving = new Map<string, Promise<void>>();
  #closed = false;
  #clears = 0;
  /** A page that was left while its last change was on its way is kept, or not, once that is
   * answered. A later leave of the same page counts instead, whichever is done first. */
  leaving(pageId: string, page: Promise<KeptPage | undefined>) {
    const clears = this.#clears;
    const done = page.then((page) => {
      const latest = this.#leaving.get(pageId) === done;
      if (latest) this.#leaving.delete(pageId);
      if (page && latest && clears === this.#clears) this.keep(pageId, page);
      else if (page) release(page);
    });
    this.#leaving.set(pageId, done);
  }
  /** Whether going back to the page goes on from here, now or once its last change is stored. */
  has(pageId: string): boolean {
    return this.#pages.has(pageId) || this.#leaving.has(pageId);
  }
  /** Until the page is no longer being left, or the reader gives up waiting. */
  async left(pageId: string, signal?: AbortSignal): Promise<void> {
    const given = new Promise<void>((resolve) =>
      signal?.addEventListener('abort', () => resolve(), { once: true }),
    );
    for (let done; !signal?.aborted && (done = this.#leaving.get(pageId));)
      await Promise.race([done, given]);
  }
  /** Takes over both; the caller holds `texts` for it. */
  keep(pageId: string, page: KeptPage) {
    this.#leaving.delete(pageId);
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
    for (const { state, last } of this.#pages.values()) {
      bytes += WORKER_BYTES + HELD_PER_BYTE * state.bytes;
      for (const { svg } of last.diagrams.values()) bytes += 2 * svg.length;
    }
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
    if (page) release(page);
  }
  /** Also of the pages still being left: they store their last change, then are released. */
  clear() {
    this.#clears++;
    for (const pageId of this.#pages.keys()) this.drop(pageId);
  }
  close() {
    this.#closed = true;
    this.clear();
  }
}
