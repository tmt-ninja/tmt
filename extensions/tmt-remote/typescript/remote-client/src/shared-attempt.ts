/** One attempt shared by every waiter. Each waiter leaves with its own signal; the attempt itself
 * is abandoned only when no waiter is left. A result that arrives after that is never adopted:
 * `abandon` releases it instead. */
export function sharedAttempt<T>(steps: {
  start: (signal: AbortSignal) => Promise<T>;
  adopt: (value: T) => void;
  abandon: (value: T) => void;
}): (signal?: AbortSignal) => Promise<T> {
  let current: { controller: AbortController; waiters: number; result: Promise<T> } | undefined;
  function begin() {
    const controller = new AbortController();
    const attempt = { controller, waiters: 0, result: undefined as unknown as Promise<T> };
    attempt.result = steps.start(controller.signal).then((value) => {
      if (controller.signal.aborted) {
        steps.abandon(value);
        throw controller.signal.reason;
      }
      steps.adopt(value);
      return value;
    });
    current = attempt;
    void attempt.result
      .finally(() => {
        if (current === attempt) current = undefined;
      })
      .catch(() => {});
    return attempt;
  }
  return (signal) => {
    signal?.throwIfAborted();
    const attempt = current ?? begin();
    attempt.waiters++;
    // A caller without a signal never leaves, so it keeps the attempt alive.
    if (!signal) return attempt.result;
    return new Promise<T>((resolve, reject) => {
      const leave = () => {
        signal.removeEventListener('abort', aborted);
        attempt.waiters--;
      };
      const aborted = () => {
        leave();
        reject(signal.reason);
        if (attempt.waiters === 0) {
          if (current === attempt) current = undefined;
          attempt.controller.abort(signal.reason);
        }
      };
      signal.addEventListener('abort', aborted, { once: true });
      attempt.result.then(
        (value) => {
          leave();
          resolve(value);
        },
        (error: unknown) => {
          leave();
          reject(error);
        },
      );
    });
  };
}
