import { classify, type FailureCause } from './connection-state.js';
import type { PageTransport } from './transport.js';

/** The machine itself said that this browser may not open the space any more. */
const ENDED: readonly FailureCause[] = ['revoked', 'unpaired', 'expired'];

/** Proof that the pairing ended. A closed connection or a machine out of reach proves nothing. */
export const pairingEnded = (error: unknown): error is Error =>
  error instanceof Error && ENDED.includes(classify(error).cause);

/**
 * The end of this window's access to the space (#8762). Whoever learns of it says so here once, and
 * everything that shows or keeps something of the space lets go of it in the same moment. Only a
 * new document opens the space again.
 */
export class AccessEnd {
  #error: Error | undefined;
  readonly #listeners = new Set<() => void>();
  readonly error = () => this.#error;
  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => void this.#listeners.delete(listener);
  };
  end(error: Error) {
    if (this.#error) return;
    this.#error = error;
    for (const listener of this.#listeners) listener();
  }
}

const own = new WeakMap<PageTransport, AccessEnd>();
/** The transport's own, or one for a transport that learns of it only through its pages. */
export function accessEnd(transport: PageTransport): AccessEnd {
  if (transport.access) return transport.access;
  let access = own.get(transport);
  if (!access) own.set(transport, (access = new AccessEnd()));
  return access;
}

/** A refusal that proves the end, by its code. */
const PROOF: Partial<Record<FailureCause, string>> = {
  revoked: 'REMOTE_DEVICE_REVOKED',
  unpaired: 'REMOTE_DEVICE_NOT_FOUND',
  expired: 'REMOTE_GRANT_EXPIRED',
};

/** Every tab of one pairing follows its end: the tab that learns of it tells the others. A new
 * pairing has another `device`, so an old tab never ends it. */
export function shareAccessEnd(access: AccessEnd, device: string, signal: AbortSignal): void {
  if (typeof BroadcastChannel === 'undefined' || signal.aborted) return;
  const channel = new BroadcastChannel(`tmt-access-${device}`);
  channel.addEventListener('message', ({ data }: MessageEvent<unknown>) => {
    if (Object.values(PROOF).includes(data as string)) access.end(new Error(data as string));
  });
  const stop = access.subscribe(() => channel.postMessage(PROOF[classify(access.error()!).cause]));
  signal.addEventListener(
    'abort',
    () => {
      stop();
      channel.close();
    },
    { once: true },
  );
}
