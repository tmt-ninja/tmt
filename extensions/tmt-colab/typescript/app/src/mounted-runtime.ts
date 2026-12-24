import { mountUrl } from './bootstrap.js';
import { buildWatch } from './app-build.js';
import { createAppRouter } from './router.js';
import { mountedTransport, sharedMountedTransport, type SharedSession } from './mounted.js';
import { DeviceKeyError } from './keyring.js';
import { ReopenFailedError } from './registration.js';
import { SessionLimitError } from './session-limit-error.js';

export type MountedSnapshot =
  | { state: 'loading' }
  | { state: 'failed'; limit?: SessionLimitError; keys?: DeviceKeyError; retrying?: boolean }
  | { state: 'ready'; router: ReturnType<typeof createAppRouter> };

/**
 * A tab's paired Colab: its Remote session, registration, discovery and page bindings, from
 * `start` until `close`. It lives outside React, so the shell can keep it while Colab's route is
 * left and show its last page again on return without opening anything (#5954).
 */
export function startMounted(options: { session?: SharedSession } = {}) {
  const controller = new AbortController();
  const listeners = new Set<() => void>();
  let snapshot: MountedSnapshot = { state: 'loading' };
  let mounted: Awaited<ReturnType<typeof mountedTransport>> | null = null;
  let closed = false;
  let retry: number | undefined;
  const publish = (next: MountedSnapshot) => {
    if (closed) return;
    snapshot = next;
    for (const listener of listeners) listener();
  };
  const close = () => {
    if (closed) return;
    closed = true;
    window.clearTimeout(retry);
    controller.abort();
    mounted?.close();
    if (snapshot.state === 'ready') snapshot.router.history.destroy();
    window.removeEventListener('pagehide', close);
    window.removeEventListener('pageshow', restore);
  };
  const restore = (event: PageTransitionEvent) => {
    if (event.persisted) location.reload();
  };
  window.addEventListener('pagehide', close);
  window.addEventListener('pageshow', restore);
  async function open() {
    try {
      mountUrl();
    } catch {
      return publish({ state: 'failed' });
    }
    try {
      const next = options.session
        ? await sharedMountedTransport(controller.signal, { session: options.session })
        : await mountedTransport(controller.signal);
      if (closed) return next.close();
      mounted = next;
      publish({
        state: 'ready',
        router: createAppRouter(next.transport, next.space, next.pages),
      });
    } catch (error) {
      if (closed) return;
      // Remote leaves a spent device budget indistinguishable from other unsigned refusals.
      // Give the entire window time to expire, once, before registration has even started.
      if (
        retry === undefined &&
        error instanceof ReopenFailedError &&
        error.reason === 'unconfirmed'
      ) {
        retry = window.setTimeout(() => {
          publish({ state: 'loading' });
          void open();
        }, 60_000);
        return publish({ state: 'failed', retrying: true });
      }
      publish({
        state: 'failed',
        limit: error instanceof SessionLimitError ? error : undefined,
        keys: error instanceof DeviceKeyError ? error : undefined,
      });
      void buildWatch.check();
    }
  }
  void open();
  return {
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    snapshot: () => snapshot,
    close,
  };
}
export type MountedRuntime = ReturnType<typeof startMounted>;
