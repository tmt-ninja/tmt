/**
 * Whether the owner's Mac answers, as the hosted service tells it:
 * contracts/share-service-v1.md, "Whether the Mac answers". `silent` is that nothing
 * came back from the Mac; `unknown` is that the question itself failed, which says
 * nothing about the Mac.
 */
export type MacPresence = 'answers' | 'silent' | 'unknown';

/** The service waits 5 seconds for the Mac. */
const WAIT_MS = 8_000;

/** Asks once, and keeps nothing. It throws only when `signal` ends the question. */
export async function askMac(signal?: AbortSignal): Promise<MacPresence> {
  signal?.throwIfAborted();
  const late = AbortSignal.timeout(WAIT_MS);
  try {
    const response = await fetch('/api/mac', {
      cache: 'no-store',
      // A sign-in that has ended is refused so, and not sent on to a page to sign in at.
      headers: { 'X-Requested-With': 'XMLHttpRequest' },
      redirect: 'error',
      signal: signal ? AbortSignal.any([signal, late]) : late,
    });
    if (response.status === 200) {
      const mac = ((await response.json()) as { mac?: unknown } | null)?.mac;
      if (mac === 'answers' || mac === 'silent') return mac;
    }
  } catch {
    signal?.throwIfAborted();
  }
  return 'unknown';
}
