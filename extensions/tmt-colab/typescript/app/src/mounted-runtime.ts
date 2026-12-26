import { mountUrl } from './bootstrap.js';
import { buildWatch } from './app-build.js';
import { createAppRouter } from './router.js';
import { mountedTransport, sharedMountedTransport, type SharedSession } from './mounted.js';
import { clockDifference, clockRefused, watchClock } from './clock-difference.js';
import { DeviceKeyError } from './keyring.js';
import { passes } from './connection-state.js';
import { mountAnswers } from './mount-probe.js';
import { AnsweredFailures, FIRST_MOUNT_PROBE_DELAY_MS, nextMountProbeDelay } from './readmit.js';
import { ReopenFailedError } from './registration.js';
import { SessionLimitError } from './session-limit-error.js';

export type MountedSnapshot =
  | { state: 'loading' }
  | {
      state: 'failed';
      limit?: SessionLimitError;
      keys?: DeviceKeyError;
      retrying?: boolean;
      /** Colab does not answer; the tab opens by itself once it does. */
      waiting?: boolean;
      /** Colab answers, and the tab failed alike each time it was tried. */
      stays?: boolean;
      /** How far this device's clock is ahead of the machine's, when that is why it was refused. */
      clock?: number;
    }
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
  let probe: number | undefined;
  let probeDelay = FIRST_MOUNT_PROBE_DELAY_MS;
  let stopClock: (() => void) | undefined;
  const failures = new AnsweredFailures();
  const publish = (next: MountedSnapshot) => {
    if (closed) return;
    snapshot = next;
    for (const listener of listeners) listener();
  };
  const close = () => {
    if (closed) return;
    closed = true;
    window.clearTimeout(retry);
    window.clearTimeout(probe);
    stopClock?.();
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
  /** Tells of the clock, and opens once it is set right. */
  function tellClock(mount: URL, clock: number) {
    publish({ state: 'failed', clock });
    stopClock?.();
    stopClock = watchClock(async () => {
      const now = await clockDifference(mount, controller.signal);
      if (closed || now === undefined) return false;
      if (clockRefused(now)) publish({ state: 'failed', clock: now });
      else {
        stopClock?.();
        publish({ state: 'loading' });
        void open();
      }
      return true;
    });
  }
  /** Colab stopped while the tab opened. It opens again once Colab answers, and waits longer after
   * each attempt, one that failed again included (#8174). */
  function openOnceBack(error: unknown, away = false) {
    probe = window.setTimeout(async () => {
      probeDelay = nextMountProbeDelay(probeDelay);
      const back = await mountAnswers(mountUrl(), controller.signal);
      if (closed) return;
      if (!back) return openOnceBack(error, true);
      failures.again(error, away);
      publish({ state: 'loading' });
      void open();
    }, probeDelay);
  }
  async function open() {
    let mount: URL;
    try {
      mount = mountUrl();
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
      // Remote refuses a wrong clock and a spent device budget alike, without a reason. The clock
      // can be checked from here.
      const unconfirmed = error instanceof ReopenFailedError && error.reason === 'unconfirmed';
      if (unconfirmed) {
        const clock = await clockDifference(mount, controller.signal);
        if (closed) return;
        if (clockRefused(clock)) return tellClock(mount, clock);
      }
      // For a spent budget, give the entire window time to expire, once, before registration has
      // even started.
      if (retry === undefined && unconfirmed) {
        retry = window.setTimeout(() => {
          publish({ state: 'loading' });
          void open();
        }, 60_000);
        return publish({ state: 'failed', retrying: true });
      }
      const stays = failures.stays(error);
      if (!unconfirmed && !stays && passes(error)) {
        publish({ state: 'failed', waiting: true });
        void buildWatch.check();
        return openOnceBack(error);
      }
      publish({
        state: 'failed',
        stays,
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
