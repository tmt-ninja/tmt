import type { Classification } from './connection-state.js';
import { pageHidden } from './page-visibility.js';

type Visibility = 'visible' | 'hidden';
type Phase = 'reconnect' | 'auth' | 'sync' | 'first-paint' | 'attachments-ready';
type Event =
  | { event: 'drop'; atMs: number; code: number; visibility: Visibility }
  | { event: 'socket-error'; atMs: number; visibility: Visibility }
  | ({ event: 'failure'; atMs: number } & Classification)
  | { event: 'phase'; atMs: number; phase: Phase; elapsedMs: number };

const EVENT_LIMIT = 50;
const WINDOW_MS = 24 * 60 * 60 * 1000;
const REPORT_TIMEOUT_MS = 3000;

/** One recent trace per tab. Only fixed categories and numbers enter it. */
class RecoveryDiagnostics {
  #events: Event[] = [];
  #reporting = false;
  #pending: URL | undefined;

  #record(event: Event) {
    this.#events.push(event);
    if (this.#events.length > EVENT_LIMIT) this.#events.shift();
  }

  drop(code: number) {
    if (code < 1000 || code >= 5000) return;
    this.#record({
      event: 'drop',
      code,
      atMs: Date.now(),
      visibility: pageHidden() ? 'hidden' : 'visible',
    });
  }

  socketError() {
    this.#record({
      event: 'socket-error',
      atMs: Date.now(),
      visibility: pageHidden() ? 'hidden' : 'visible',
    });
  }

  failure({ cause, recovery }: Classification) {
    this.#record({ event: 'failure', atMs: Date.now(), cause, recovery });
  }

  phase(phase: Phase, started: number) {
    const elapsedMs = Math.round(performance.now() - started);
    if (elapsedMs < 0 || elapsedMs > WINDOW_MS) return;
    this.#record({ event: 'phase', phase, elapsedMs, atMs: Date.now() });
  }

  /** A best-effort report to this tab's own paired loopback door. There is no remote export. */
  report(mount: URL) {
    if (
      !['127.0.0.1', 'localhost', '[::1]'].includes(mount.hostname) ||
      mount.origin !== globalThis.location?.origin ||
      !/^\/r\/[a-z2-7]{16}\/x\/colab\/$/.test(mount.pathname)
    )
      return;
    this.#pending = new URL('../-/diagnostics', mount);
    if (!this.#reporting) void this.#report();
  }

  async #report() {
    this.#reporting = true;
    try {
      while (this.#pending) {
        const url = this.#pending;
        this.#pending = undefined;
        const cutoff = Date.now() - WINDOW_MS;
        const report = this.#events.filter((event) => event.atMs >= cutoff);
        if (report.length === 0) continue;
        await fetch(url, {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify(report),
          signal: AbortSignal.timeout(REPORT_TIMEOUT_MS),
          credentials: 'same-origin',
          redirect: 'error',
        }).catch(() => {});
      }
    } finally {
      this.#reporting = false;
    }
  }
}

export const recoveryDiagnostics = new RecoveryDiagnostics();
