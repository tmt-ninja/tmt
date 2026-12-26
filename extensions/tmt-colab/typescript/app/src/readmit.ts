import { classify, passes } from './connection-state.js';

/** At most `limit` automatic reopens inside `windowMs`; a page that keeps failing then stops. */
export class ReadmitBudget {
  #times: number[] = [];
  constructor(
    private readonly limit = 3,
    private readonly windowMs = 60_000,
  ) {}
  take(now: number): boolean {
    this.#times = this.#times.filter((time) => now - time < this.windowMs);
    if (this.#times.length >= this.limit) return false;
    this.#times.push(now);
    return true;
  }
}

/** Pause before each reopen attempt: the first is immediate, later ones wait out a lagging epoch. */
export const READMIT_DELAYS_MS: readonly number[] = [0, 1000, 3000, 8000, 15_000];

/** The first mount probe is quick; a long outage uses fewer relay requests. */
export const FIRST_MOUNT_PROBE_DELAY_MS = 1_000;
export function nextMountProbeDelay(delayMs: number): number {
  return Math.min(delayMs * 2, 30_000);
}

/** How often a view may fail alike while Colab answers: over 15 seconds, by the probe's waits. */
const FAILURES_WHILE_ANSWERED = 5;

/**
 * Tells a fault of this app from a stop of Colab (#9434): both can be a `TypeError`, but only the
 * fault comes again each time while Colab answers the whole time.
 */
export class AnsweredFailures {
  #failure: string | undefined;
  #tries = 0;
  /** Colab answered and the view is tried again, after `error`. `away`: it had not answered before,
   * so this was a stop, and the count begins again. */
  again(error: unknown, away: boolean): void {
    const failure = String(error);
    this.#tries = away ? 0 : failure === this.#failure ? this.#tries + 1 : 1;
    this.#failure = failure;
  }
  /** Whether waiting any longer for `error` to pass would promise too much. */
  stays(error: unknown): boolean {
    return (
      error instanceof TypeError &&
      String(error) === this.#failure &&
      this.#tries >= FAILURES_WHILE_ANSWERED - 1
    );
  }
}

/** A failed reopen worth another attempt: a readmittable refusal or a cause nobody classified. */
export function retryableReopen(error: Error): boolean {
  const { recovery, cause } = classify(error);
  return recovery === 'reopen' || cause === 'generic' || passes(error);
}

export type Reopened<T> = { readonly value: T } | { readonly error: Error };

/**
 * Reopen a page for its new epoch, retrying a lagging epoch or a transient refusal with the
 * delays above. A refusal that says the access ended, or the last failed attempt, is the answer; a
 * failure that passes is no answer.
 */
export async function reopenWithBackoff<T>(
  open: () => Promise<T>,
  options: {
    signal: AbortSignal;
    retryable: (error: Error) => boolean;
    wait?: (ms: number, signal: AbortSignal) => Promise<void>;
    delays?: readonly number[];
  },
): Promise<Reopened<T>> {
  const delays = options.delays ?? READMIT_DELAYS_MS;
  const wait = options.wait ?? waitReadmitDelay;
  let last = new Error('Reopen aborted');
  // One that passes is waited out, however long Colab is away (#8174).
  for (let index = 0; index < delays.length || passes(last); index++) {
    const delay = delays[Math.min(index, delays.length - 1)]!;
    if (delay > 0) await wait(delay, options.signal);
    if (options.signal.aborted) return { error: last };
    try {
      return { value: await open() };
    } catch (error) {
      last = error instanceof Error ? error : new Error(String(error));
      if (!options.retryable(last)) return { error: last };
    }
  }
  return { error: last };
}

/** Shared bounded reopen delay; cancellation wakes it and removes its listener. */
export function waitReadmitDelay(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) return resolve();
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    signal.addEventListener('abort', done, { once: true });
  });
}

/**
 * One page's reopen state: at most one attempt in flight, and the controller of the binding the
 * last successful reopen produced (its signal closes that binding). `reset()` ends both, so a
 * route reload that brings a newer binding cannot leave a reopened one open beside it.
 */
export class PageReopener<T> {
  #pending: AbortController | null = null;
  #life: AbortController | null = null;

  get busy(): boolean {
    return this.#pending !== null;
  }

  start(
    open: (signal: AbortSignal) => Promise<T>,
    options: {
      retryable: (error: Error) => boolean;
      done: (result: Reopened<T>) => void;
      wait?: (ms: number, signal: AbortSignal) => Promise<void>;
    },
  ): void {
    if (this.#pending) return;
    const controller = new AbortController();
    this.#pending = controller;
    void reopenWithBackoff(() => open(controller.signal), {
      signal: controller.signal,
      retryable: options.retryable,
      wait: options.wait,
    }).then((result) => {
      if (controller.signal.aborted) return;
      this.#pending = null;
      if ('value' in result) {
        this.#life?.abort();
        this.#life = controller;
      }
      options.done(result);
    });
  }

  reset(): void {
    this.#pending?.abort();
    this.#life?.abort();
    this.#pending = null;
    this.#life = null;
  }
}
