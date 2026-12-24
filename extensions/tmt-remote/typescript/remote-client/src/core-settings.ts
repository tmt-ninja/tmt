/**
 * The two signed operations on Core's settings (contracts/remote-channel-v1.md, Core settings).
 * Remote decides who may change what; nothing here grants it. A change is sent once: an answer
 * that does not arrive is `unknown`, and the caller reads with `show` what holds now.
 */
import type { Session } from './device.js';
import { exact, object, valid } from './management-codec.js';
import { ClientError, RefusalError, verifiedSessionRequest } from './operations.js';
import type { CoreAccess, CoreSettingGroup, CoreValue } from './settings-source.js';

export interface CoreSettingsView extends CoreAccess {
  groups: readonly CoreSettingGroup[];
}
export interface CoreSettingChange {
  key: string;
  /** The value that the person saw. */
  seen: CoreValue;
  /** null is back to the default. */
  value: CoreValue | null;
}
export type CoreSettingOutcome =
  | { state: 'saved' | 'stale'; groups: readonly CoreSettingGroup[] }
  | {
      state: 'refused';
      reason: 'invalid_value' | 'core_refused' | 'core_unavailable' | 'not_chosen' | 'not_sent';
    }
  | { state: 'unknown' };
export interface CoreSettings {
  show(): Promise<CoreSettingsView>;
  set(change: CoreSettingChange): Promise<CoreSettingOutcome>;
}

function groups(value: unknown): readonly CoreSettingGroup[] {
  valid(Array.isArray(value) && value.length > 0);
  for (const entry of value) {
    const group = object(entry);
    valid(typeof group.id === 'string' && typeof group.title === 'string');
    valid(Array.isArray(group.settings));
    for (const setting of group.settings) valid(typeof object(setting).key === 'string');
  }
  return value as CoreSettingGroup[];
}
/** The two members that the signed view and the door's settings read have in common. */
export function coreAccess({ writable, readOnlyReason }: Partial<CoreAccess>): CoreAccess {
  valid(Array.isArray(writable) && writable.every((key) => typeof key === 'string'));
  valid(readOnlyReason === null || readOnlyReason === 'local_cli_required');
  valid(readOnlyReason === null || writable!.length === 0);
  return { writable, readOnlyReason } as CoreAccess;
}
function view(value: unknown): CoreSettingsView {
  const row = object(value);
  exact(row, ['groups', 'writable', 'readOnlyReason']);
  return { groups: groups(row.groups), ...coreAccess(row) };
}
function outcome(value: unknown): CoreSettingOutcome {
  const row = object(value);
  if (row.state === 'saved' || row.state === 'stale') {
    exact(row, ['state', 'groups']);
    return { state: row.state, groups: groups(row.groups) };
  }
  if (row.state === 'refused') {
    exact(row, ['state', 'reason']);
    const { reason } = row;
    valid(reason === 'invalid_value' || reason === 'core_refused' || reason === 'core_unavailable');
    return { state: 'refused', reason };
  }
  exact(row, ['state']);
  valid(row.state === 'unknown');
  return { state: 'unknown' };
}

/** `session` gives the page's verified Session; `forget` retires one that has ended. */
export function coreSettings(
  session: () => Promise<Session>,
  forget: (session: Session) => void = () => {},
): CoreSettings {
  async function call<T>(
    operation: string,
    value: unknown,
    parse: (value: unknown) => T,
    change = false,
  ): Promise<T> {
    for (let again = false; ; again = true) {
      const current = await session();
      try {
        const request = verifiedSessionRequest(current);
        return await request(operation, crypto.randomUUID(), value, parse, change);
      } catch (error) {
        // A Session that is known to have ended refuses before it sends anything, so a change may
        // go out on a new one. Any later end of a change is a ClientError, never this refusal.
        const ended =
          error instanceof RefusalError &&
          ['REMOTE_SESSION_ENDED', 'REMOTE_SESSION_EVICTED', 'REMOTE_SERVE_STOPPED'].includes(
            error.code,
          );
        if (ended) forget(current);
        if (!ended || again) throw error;
      }
    }
  }
  return {
    show: () => call('core.settings.show', {}, view),
    async set({ key, seen, value }) {
      try {
        return await call('core.settings.set', { key, seen, value }, outcome, true);
      } catch (error) {
        if (error instanceof ClientError) return { state: 'unknown' };
        if (error instanceof RefusalError)
          return {
            state: 'refused',
            reason: error.code === 'REMOTE_MANAGEMENT_READ_ONLY' ? 'not_chosen' : 'core_refused',
          };
        return { state: 'refused', reason: 'not_sent' };
      }
    },
  };
}
