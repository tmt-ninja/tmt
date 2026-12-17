/**
 * Retries only an acquisition read; validation and writes stay with the caller. Delays double from
 * 1 s up to `maxDelay`; `retryIf(failure, delay)` sees the next delay, so a deadline-bound caller
 * can stop before sleeping past it.
 */
export function retryReleaseRead(
  read,
  {
    label,
    attempts = 3,
    maxDelay = Infinity,
    retryIf = () => true,
    sleep = (milliseconds) =>
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds),
  }
) {
  for (let attempt = 1; ; attempt += 1) {
    try {
      return read();
    } catch (failure) {
      const delay = Math.min(1000 * 2 ** (attempt - 1), maxDelay);
      if (attempt >= attempts || !retryIf(failure, delay)) throw failure;
      process.stderr.write(
        `${label} attempt ${attempt}/${attempts} failed: ${failure.message}\nRetrying in ${delay} ms.\n`
      );
      sleep(delay);
    }
  }
}

// Name the request without including response bytes or write arguments in logs.
export class InvalidReleaseResponse extends Error {}

export function parseReleaseJson(body, call, successful = true) {
  try {
    return JSON.parse(body);
  } catch {
    const message = `${call}: GitHub returned empty or invalid JSON`;
    if (!successful) throw new Error(message);
    throw new InvalidReleaseResponse(message);
  }
}
