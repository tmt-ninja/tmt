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
