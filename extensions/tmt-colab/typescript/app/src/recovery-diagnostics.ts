import type { Classification } from './connection-state.js';
import { pageHidden } from './page-visibility.js';

type Visibility = 'visible' | 'hidden';
type Phase = 'reconnect' | 'auth' | 'sync' | 'first-paint' | 'attachments-ready';
export type ClientDrop = 'offline' | 'session-ended' | 'resync' | 'connection-failure';
type DropEvent = {
  event: 'drop';
  atMs: number;
  visibility: Visibility;
  side: 'client' | 'unknown';
  category: ClientDrop | 'close-event' | 'socket-error';
  code?: number;
};
type Event =
  | DropEvent
  | ({ event: 'failure'; atMs: number } & Classification)
  | { event: 'phase'; atMs: number; phase: Phase; elapsedMs: number };

const EVENT_LIMIT = 50;
const WINDOW_MS = 24 * 60 * 60 * 1000;
const REPORT_DELAY_MS = 250;
const REPORT_TIMEOUT_MS = 3000;

/** One recent trace per tab. Only fixed categories and numbers enter it. */
class RecoveryDiagnostics {
  #events: Event[] = [];

  #record(event: Event) {
    this.#events.push(event);
    if (this.#events.length > EVENT_LIMIT) this.#events.shift();
  }

  drop(side: DropEvent['side'], category: DropEvent['category']): DropEvent {
    const event: DropEvent = {
      event: 'drop',
      atMs: Date.now(),
      side,
      category,
      visibility: pageHidden() ? 'hidden' : 'visible',
    };
    this.#record(event);
    return event;
  }

  failure({ cause, recovery }: Classification) {
    this.#record({ event: 'failure', atMs: Date.now(), cause, recovery });
  }

  phase(phase: Phase, started: number) {
    const elapsedMs = Math.round(performance.now() - started);
    if (elapsedMs < 0 || elapsedMs > WINDOW_MS) return;
    this.#record({ event: 'phase', phase, elapsedMs, atMs: Date.now() });
  }

  /** Only a recovered, painted view queues a report. The delay batches late attachment readiness. */
  reportAfterReady(mount: URL, stillReady: () => boolean) {
    if (
      !['127.0.0.1', 'localhost', '[::1]'].includes(mount.hostname) ||
      mount.origin !== globalThis.location?.origin ||
      !/^\/r\/[a-z2-7]{16}\/x\/colab\/$/.test(mount.pathname)
    )
      return;
    setTimeout(() => {
      if (!stillReady()) return;
      const cutoff = Date.now() - WINDOW_MS;
      const report = this.#events.filter((event) => event.atMs >= cutoff);
      if (report.length === 0) return;
      void fetch(new URL('../-/diagnostics', mount), {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify(report),
        signal: AbortSignal.timeout(REPORT_TIMEOUT_MS),
        credentials: 'same-origin',
        redirect: 'error',
      }).catch(() => {});
    }, REPORT_DELAY_MS);
  }
}

export const recoveryDiagnostics = new RecoveryDiagnostics();
