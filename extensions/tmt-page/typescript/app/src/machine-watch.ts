import {
  addVisibilityListener,
  pageHidden,
  pageSuspended,
  removeVisibilityListener,
} from './page-visibility.js';

export const WATCH_EVERY_MS = 15_000;
export const WATCH_ANSWER_MS = 6_000;

/**
 * Notice a machine that went silent. A phone that leaves the network, or a computer that sleeps,
 * closes no connection, so the page would go on saying that it is live (#8762). While the page is
 * in sight it asks now and then, and at once when the page comes back or the network changes.
 * `ask` settles on any answer; `lost` runs when none came in time. Returns the end of the watch.
 *
 * Every tab follows the pairing: `cover` leaves the page's bare frame from the moment it goes out of
 * sight until the machine answered after its return. No answer says nothing about the pairing, so
 * the page is there again and reconnects.
 */
export function watchMachine(
  ask: (signal: AbortSignal) => Promise<unknown>,
  lost: () => void,
  cover: (covered: boolean) => void = () => {},
): () => void {
  const lifetime = new AbortController();
  let asking: AbortController | undefined;
  const check = async () => {
    if (asking || lifetime.signal.aborted || pageHidden()) return;
    const mine = (asking = new AbortController());
    // Out of sight a browser holds requests back: that says nothing about the machine, and an
    // answer from before says nothing about now.
    const current = () => !lifetime.signal.aborted && !mine.signal.aborted && !pageHidden();
    try {
      const timeout = AbortSignal.timeout(WATCH_ANSWER_MS);
      await ask(AbortSignal.any([lifetime.signal, mine.signal, timeout]));
    } catch {
      if (current()) lost();
    } finally {
      if (current()) cover(false);
      if (asking === mine) asking = undefined;
    }
  };
  const now = () => void check();
  const seen = () => {
    cover(!pageSuspended());
    if (pageHidden()) {
      asking?.abort();
      asking = undefined;
    } else now();
  };
  const timer = setInterval(now, WATCH_EVERY_MS);
  addVisibilityListener(seen);
  globalThis.addEventListener?.('offline', now, { signal: lifetime.signal });
  return () => {
    lifetime.abort();
    clearInterval(timer);
    removeVisibilityListener(seen);
    cover(false);
  };
}
