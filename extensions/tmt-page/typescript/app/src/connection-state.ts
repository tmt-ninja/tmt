import { SessionEndedError } from './ask-remote.js';
import { AdmissionRefusedError, ReopenFailedError } from './registration.js';
import { SessionLimitError } from './session-limit-error.js';

/** Why a live page ended for good. Each cause owns one `strings.ts` sentence. */
export type FailureCause =
  | 'access'
  | 'revoked'
  | 'expired'
  | 'mismatch'
  | 'gone'
  | 'session'
  | 'large'
  | 'unpaired'
  | 'capacity'
  | 'generic';

/**
 * What the page does about a failure before it gives up:
 * - `resync`: the tunnel dropped or the fold needs catchup; reconnect on the same session.
 * - `session`: the Remote session ended; open a replacement.
 * - `reopen`: the epoch advanced under a paired owner; bind the new epoch (#2557).
 * - `retry`: a fresh open was refused for a reason that may pass; keep trying.
 * - `none`: nothing recovers it.
 */
export type Recovery = 'resync' | 'session' | 'reopen' | 'retry' | 'none';

export interface Classification {
  readonly recovery: Recovery;
  /** The sentence the card shows if recovery is exhausted or `none`. */
  readonly cause: FailureCause;
}

/** The opaque message Connection gives a socket error or close. */
export const SYNC_DISCONNECTED = 'Sync disconnected';
/** An append's receipt did not arrive in time. The serve may hold the append, so the replacement
 * connection's catch-up decides it: see `Writer`. */
export const RECEIPT_TIMED_OUT = 'Append receipt timed out';

/** A save, block or work reply did not arrive in time. Its operation ID is looked up once on the
 * replacement connection; the operation is never sent again. */
export const REPLY_TIMED_OUT = 'Save reply timed out';

/** No answer came to a request about a stored file. An upload asks on the replacement connection what
 * became of it. */
export const OBJECT_TIMED_OUT = 'Object reply timed out';

export class ResumeRejected extends Error {}

const end = (cause: FailureCause): Classification => ({ recovery: 'none', cause });
const generic = end('generic');
const recover = (recovery: Recovery, cause: FailureCause = 'generic'): Classification => ({
  recovery,
  cause,
});

/**
 * Every raw token the live path can fail with, decided once. A token absent here is unknown:
 * it is not recovered, gets the generic sentence and stays visible as the reference.
 */
export const CONNECTION_CODES: Readonly<Record<string, Classification>> = {
  [SYNC_DISCONNECTED]: recover('resync'),
  [RECEIPT_TIMED_OUT]: recover('resync'),
  [REPLY_TIMED_OUT]: recover('resync'),
  [OBJECT_TIMED_OUT]: recover('resync'),
  RESYNC_REQUIRED: recover('resync'),
  'Fresh membership catchup required': recover('resync'),
  'Remote session ended': recover('session'),
  // None says the device lost access: reopening binds the new epoch, and a revoked
  // device is refused by that fresh open, which is terminal.
  STALE_EPOCH: recover('reopen', 'access'),
  DENIED: recover('reopen', 'access'),
  EXPIRED: recover('reopen', 'access'),
  'Access ended': end('access'),
  REMOTE_SCOPE_DENIED: end('access'),
  // Remote's close is never revoke proof (#2619): one silent re-admission first, and the card
  // only when the fresh open is refused.
  REMOTE_CLOSED: recover('session', 'access'),
  REMOTE_GRANT_CHANGED: recover('session', 'access'),
  REMOTE_SERVE_STOPPED: recover('session'),
  REMOTE_DEVICE_REVOKED: end('revoked'),
  REMOTE_DEVICE_NOT_FOUND: end('unpaired'),
  REMOTE_GRANT_EXPIRED: end('expired'),
  'Page unavailable': end('gone'),
  REMOTE_SESSION_ENDED: end('session'),
  REMOTE_SEQUENCE_UNAVAILABLE: end('session'),
  CAPACITY: end('large'),
  'Sync message capacity': end('large'),
  REMOTE_INPUT_TOO_LARGE: end('large'),
  // Internal refusals that reach the card only when nothing recovered them.
  INVALID: generic,
  GAP: generic,
  CONFLICT: generic,
  REMOTE_INPUT_INVALID: generic,
  REMOTE_REPLAY: generic,
  REMOTE_INTENT_CONFLICT: generic,
  // These pass by themselves, and come with a restart or an upgrade: the page waits (#8174).
  REMOTE_RATE_LIMITED: recover('retry'),
  REMOTE_STATE_UNAVAILABLE: recover('retry'),
  REMOTE_CORE_UNAVAILABLE: recover('retry'),
};

/** HTTP statuses that pass: the door's mount reports that the extension behind it is not serving, or
 * that it was asked too often (429). */
const PASSING_STATUSES: readonly number[] = [404, 429, 502, 503, 504];

/** The decision for each reason Remote gives when a fresh open fails (R2). */
const REOPEN_REASONS: Readonly<Record<ReopenFailedError['reason'], Classification>> = {
  unreachable: recover('retry'),
  unconfirmed: recover('retry'),
  transient: recover('retry'),
  unpaired: end('unpaired'),
  // A different saved identity can still be paired; it is not proof of pairing loss.
  mismatch: end('mismatch'),
  revoked: end('revoked'),
  expired: end('expired'),
  // The verified limit refusal arrives as a `SessionLimitError` (registration.ts) and has its own
  // card; a capacity reason without one is unverifiable and ends as a plain failure.
  capacity: generic,
};

/** Whether a failure of a fresh open or read passes by itself, as while Colab or Remote stops and
 * starts (#8174): no answer, none in time, or a refusal that says so. */
export function passes(error: unknown): boolean {
  if (error instanceof TypeError) return true;
  if (error instanceof DOMException && error.name === 'TimeoutError') return true;
  if (!(error instanceof Error)) return false;
  const { recovery } = classify(error);
  return recovery === 'retry' || recovery === 'resync';
}

/** The single decision for a live-path failure; callers never read raw messages. */
export function classify(error: Error): Classification {
  if (error instanceof ReopenFailedError) return REOPEN_REASONS[error.reason];
  // Nothing recovers it inside the page: Remote does not retry a limit refusal, and a reload
  // after another session frees is the reader's one action.
  if (error instanceof SessionLimitError) return end('capacity');
  if (error instanceof AdmissionRefusedError) {
    // Unlike an old transport closing, a named refusal of the fresh admission ends access.
    if (error.code === 'REMOTE_CLOSED') return end('access');
    const named =
      error.code && Object.hasOwn(CONNECTION_CODES, error.code)
        ? CONNECTION_CODES[error.code]
        : undefined;
    // A named ending keeps its reason.
    if (named?.recovery === 'none' && named.cause !== 'generic') return named;
    // The mount answering for an extension that is not there (restarting or upgrading) says
    // nothing about the device, so it waits in the silent transport loop.
    if (named?.recovery === 'retry' || (!named && PASSING_STATUSES.includes(error.status)))
      return recover('retry');
    // A stale or unclassified HTTP admission uses the existing finite reopen owner.
    return recover('reopen');
  }
  const known = Object.hasOwn(CONNECTION_CODES, error.message)
    ? CONNECTION_CODES[error.message]!
    : generic;
  // A typed session end replaces the session whatever its code; an eviction is not in
  // the table, so it stays unrecovered and the page shows its own session-limit card.
  return error instanceof SessionEndedError ? { ...known, recovery: 'session' } : known;
}
