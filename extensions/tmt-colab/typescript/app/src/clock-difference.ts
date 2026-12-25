/** Remote refuses a device whose clock is more than this away from its own (remote-channel-v1). The
 * second less is the grain of the time that an answer carries. */
const TOLD_FROM_MS = 59_000;
const LOOK_EVERY_MS = 2_000;

/**
 * How far this device's clock is ahead of the machine's, in milliseconds; negative when it is
 * behind. Colab's server puts its time on every answer, and its entry file needs no session.
 * Undefined when nothing answered or the answer has no time.
 */
export async function clockDifference(
  mount: URL,
  signal: AbortSignal,
): Promise<number | undefined> {
  try {
    const asked = Date.now();
    const response = await fetch(new URL('assets/colab-module.js', mount), {
      cache: 'no-store',
      signal: AbortSignal.any([signal, AbortSignal.timeout(4_000)]),
    });
    const answered = Date.now();
    void response.body?.cancel().catch(() => {});
    const time = Date.parse(response.headers.get('Date') ?? '');
    // The answer's time has whole seconds, so it is half a second more on average.
    return Number.isNaN(time) ? undefined : Math.round((asked + answered) / 2 - time - 500);
  } catch {
    return undefined;
  }
}

/** The difference explains a refused opening. */
export const clockRefused = (difference: number | undefined): difference is number =>
  difference !== undefined && Math.abs(difference) > TOLD_FROM_MS;

/**
 * Calls `moved` when this device's clock was set, and again until it answers true: nothing may have
 * answered at that moment. Returns how to stop.
 */
export function watchClock(moved: () => Promise<boolean>): () => void {
  const reading = () => Date.now() - performance.now();
  let last = reading();
  let asking = false;
  const timer = window.setInterval(() => {
    const now = reading();
    if (asking || Math.abs(now - last) < 1_000) return;
    asking = true;
    void moved().then((told) => {
      if (told) last = now;
      asking = false;
    });
  }, LOOK_EVERY_MS);
  return () => window.clearInterval(timer);
}
