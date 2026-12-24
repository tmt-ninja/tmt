import { addVisibilityListener, pageHidden, removeVisibilityListener } from './page-visibility.js';

export const WATCH_EVERY_MS = 15_000;
export const WATCH_ANSWER_MS = 6_000;

/**
 * Notice a machine that went silent. A phone that leaves the network, or a computer that sleeps,
 * closes no connection, so the page would go on saying that it is live (#8762). While the page is
 * in sight it asks now and then, and at once when the page comes back or the network changes.
 * `ask` settles on any answer; `lost` runs when none came in time. Returns the end of the watch.
 */
export function watchMachine(
  ask: (signal: AbortSignal) => Promise<unknown>,
  lost: () => void,
): () => void {
  const lifetime = new AbortController();
  let asking = false;
  const check = async () => {
    if (asking || lifetime.signal.aborted || pageHidden()) return;
    asking = true;
    try {
      await ask(AbortSignal.any([lifetime.signal, AbortSignal.timeout(WATCH_ANSWER_MS)]));
    } catch {
      // Out of sight a browser holds requests back: that says nothing about the machine.
      if (!lifetime.signal.aborted && !pageHidden()) lost();
    } finally {
      asking = false;
    }
  };
  const now = () => void check();
  const timer = setInterval(now, WATCH_EVERY_MS);
  addVisibilityListener(now);
  globalThis.addEventListener?.('offline', now, { signal: lifetime.signal });
  return () => {
    lifetime.abort();
    clearInterval(timer);
    removeVisibilityListener(now);
  };
}
