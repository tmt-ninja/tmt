import { agentActivity, type AgentActivity } from './agent-activity.js';
import { parseMessageState, type MessageState } from './message-state.js';
import { coreId, decimal, exactKeys, generatedId, requireValue, time } from '@tmt/colab-client';
import { requestId } from './ask-records.js';
import { remoteSdk, jsonResponse } from './registration.js';

export type RunningDriver = 'claude' | 'codex';
export interface RemoteAgent {
  id: string;
  name: string;
  presence?: 'active' | 'offline' | 'unknown';
  /** Core's mark on the person's own identity; Ask lists leave that row out. */
  person?: true;
  runningDriver?: RunningDriver;
  activity?: AgentActivity;
  observedAtMs?: number;
}
export interface SendInput {
  operationId: string;
  agentId: string;
  message: string;
}
/** How Remote attributed an admitted send, present only when there is something to say (#4255,
 * defined once in remote-channel-v1): anonymous because Core refused the person's name (the message
 * is Core's own and names the fix), or the person resolved under another name because an agent
 * already uses the plain one. An older Remote sends none. */
export type SendIdentity =
  | { state: 'anonymous'; reason: UserNameReason; message: string }
  | { state: 'person'; name: string; renamedFrom: string };
const USER_NAME_REASONS = [
  'USER_NAME_UNAVAILABLE',
  'USER_NAME_INVALID',
  'USER_NAME_TAKEN',
] as const;
type UserNameReason = (typeof USER_NAME_REASONS)[number];
export type SendState = (
  | { state: 'held'; operationId: string }
  | { state: 'accepted'; operationId: string; requestId: string }
  | { state: 'uncertain'; operationId: string; reason?: SessionEndCode }
  | {
      state: 'refused' | 'cancelled';
      operationId: string;
      reason?: string;
      limit?: number;
      settingsUrl?: string;
      scope?: 'talk';
    }
) & { identity?: SendIdentity };
export const REMOTE_REFUSAL_CODES = [
  'REMOTE_SCOPE_DENIED',
  'REMOTE_INPUT_INVALID',
  'REMOTE_RATE_LIMITED',
  'REMOTE_INTENT_CONFLICT',
  'REMOTE_CLOSED',
  'REMOTE_SESSION_ENDED',
  'REMOTE_SESSION_EVICTED',
  'REMOTE_INPUT_TOO_LARGE',
  'REMOTE_STATE_UNAVAILABLE',
  'REMOTE_CORE_UNAVAILABLE',
] as const;
export type RemoteRefusalCode = (typeof REMOTE_REFUSAL_CODES)[number];
/** Colab's retained reason for the SDK's verified missing-talk refusal, not a Remote code. */
export const TALK_NOT_ENABLED = 'TALK_NOT_ENABLED';
/** Only a verified terminal Send refusal proves that this attempt had no effect.
 * Read refusals never change the ledger and therefore cannot satisfy this rule. */
export function provablyUnsent(value: {
  state: string;
  requestId?: string | null;
  reason?: string | null;
  reply?: unknown;
}): boolean {
  return (
    value.state === 'refused' &&
    value.requestId === null &&
    value.reply == null &&
    (value.reason === TALK_NOT_ENABLED ||
      REMOTE_REFUSAL_CODES.some((code) => code === value.reason))
  );
}
export type SessionEndCode = 'REMOTE_SESSION_ENDED' | 'REMOTE_SEQUENCE_UNAVAILABLE';
export function sessionEndedReason(reason: string | undefined): reason is SessionEndCode {
  return reason === 'REMOTE_SESSION_ENDED' || reason === 'REMOTE_SEQUENCE_UNAVAILABLE';
}
/** An adapter-normalized session fault, derived only from verified SDK types
 * or a definitive verified SendState; it never authorizes another dispatch. */
export class SessionEndedError extends Error {
  constructor(readonly code: SessionEndCode) {
    super(code);
  }
}
/** Verified Remote session-limit refusal. The page must not reopen automatically. */
export class SessionEvictedError extends Error {
  constructor(
    readonly limit: number,
    readonly settingsUrl?: string,
  ) {
    super('REMOTE_SESSION_EVICTED');
  }
}
/** SDK send/operation return signed pre-effect refusals as states. Preserve that
 * result while deriving the same typed page fault used by verified read errors. */
export function sessionEviction(value: SendState): SessionEvictedError | undefined {
  if (value.state !== 'refused' || value.reason !== 'REMOTE_SESSION_EVICTED') return undefined;
  requireValue(
    Number.isSafeInteger(value.limit) &&
      (value.limit ?? 0) > 0 &&
      (value.settingsUrl === undefined || typeof value.settingsUrl === 'string'),
  );
  return new SessionEvictedError(value.limit!, value.settingsUrl);
}
type SdkError = abstract new (...args: never[]) => Error & {
  code: string;
  limit?: number;
  settingsUrl?: string;
};
export function refusalReason(
  reason: string | undefined,
  scope?: 'talk',
): RemoteRefusalCode | 'REMOTE_REFUSED' | typeof TALK_NOT_ENABLED {
  requireValue(scope === undefined || (reason === 'REMOTE_SCOPE_DENIED' && scope === 'talk'));
  if (scope === 'talk') return TALK_NOT_ENABLED;
  return reason !== undefined && (REMOTE_REFUSAL_CODES as readonly string[]).includes(reason)
    ? (reason as RemoteRefusalCode)
    : 'REMOTE_REFUSED';
}
/** Verified read refusals are transient observations, never new ledger states. */
export class ReadRefusedError extends Error {
  constructor(readonly code: ReturnType<typeof refusalReason>) {
    super(code);
  }
}
export type ResultState =
  | { state: 'pending'; requestId: string; messageState?: MessageState }
  | { state: 'replied'; requestId: string; message: string }
  | { state: 'unavailable'; requestId: string; reason?: string };
/** What Remote answers to a Send now ask (#4136), exactly as its SDK verified it. `sent`: Core typed
 * the message; `already`: it had reached the agent and nothing was typed again; `refused` and
 * `unavailable`: nothing was typed; `unconfirmed`: it may have been, so read the result before any
 * other ask. `reason` is Core's code, and `messageState` the state read back after the ask. */
export const SEND_NOW_STATES = [
  'sent',
  'already',
  'refused',
  'unconfirmed',
  'unavailable',
] as const;
export interface SendNowReply {
  state: (typeof SEND_NOW_STATES)[number];
  reason?: string;
  /** Core's own sentence for `reason`, drawn as it is: Colab keeps no table of Core's codes. */
  reasonText?: string;
  messageState?: MessageState;
}
/** Core's fault codes are upper-case words (`SEND_NOW_UNREACHABLE`, `DELIVERY_AWAITING_APPROVAL`). */
const SEND_NOW_CODE = /^[A-Z][A-Z0-9_]{0,63}$/;
const oneLine = (value: unknown): value is string =>
  typeof value === 'string' &&
  value.length > 0 &&
  !/\p{Cc}/u.test(value) &&
  new TextEncoder().encode(value).length <= 256;
/** A line an agent asked to type into another member's terminal (#7184), as Remote verified it. */
export interface TerminalSend {
  sendId: string;
  terminalId: string;
  memberId: string;
  member: string;
  terminal?: string;
  senderId: string;
  sender: string;
  line: string;
  createdAtMs: number;
  expiresAtMs: number;
  state: 'pending' | 'allowed' | 'typed' | 'denied' | 'expired' | 'failed';
  failure?: string;
  answeredVia?: string;
  settledAtMs?: number;
}
export interface RemoteContext {
  machineId: string;
  deviceId: string;
  grantRevision: string;
  deviceName: string;
  expiresAtMs: number | null;
  mode: 'direct' | 'hold' | null;
}
export interface RemoteClient {
  context(): Promise<RemoteContext>;
  listAgents(use?: 'presentation'): Promise<RemoteAgent[]>;
  send(input: SendInput): Promise<SendState>;
  operation(operationId: string): Promise<SendState>;
  result(requestId: string): Promise<ResultState>;
  /** Asks Core, through Remote, to type a message of this device now. Never retried by Colab. */
  sendNow(requestId: string): Promise<SendNowReply>;
  /** Whether Remote offers terminal sends to this grant: the owner's own browser alone. Asked once
   * per session from `capabilities`, so no other session ever calls `terminalSends.*`. */
  terminalSendsOffered?(): Promise<boolean>;
  terminalSends?(): Promise<TerminalSend[]>;
  /** Core answers each send once; a repeat is refused with `TERMINAL_SEND_NOT_OPEN`. */
  answerTerminalSend?(sendId: string, allow: boolean): Promise<TerminalSend>;
}
/** The mounted session owns one read across all its pages. Only passive display can reuse
 * completed rows. A fresh request supersedes them even when the request fails. */
export function sessionAgentList(
  read: () => Promise<RemoteAgent[]>,
  current: () => boolean,
): RemoteClient['listAgents'] {
  let recent: { rows: RemoteAgent[]; at: number } | undefined;
  let pending: Promise<RemoteAgent[]> | undefined;
  return async (use) => {
    requireValue(current());
    if (use === 'presentation' && recent && performance.now() - recent.at < 3000)
      return recent.rows;
    if (!pending) {
      recent = undefined;
      pending = read()
        .then((rows) => {
          requireValue(current());
          recent = { rows, at: performance.now() };
          return rows;
        })
        .finally(() => {
          pending = undefined;
        });
    }
    return pending;
  };
}

/** The served Remote SDK owns credentials, sequence and response verification.
 * Colab consumes its public helper; it never signs raw Remote envelopes. */
export interface OperationsSdk {
  ClientError?: SdkError;
  RefusalError?: SdkError;
  operations(
    session: unknown,
    options?: { timeoutMs?: number },
  ): Pick<RemoteClient, 'send' | 'operation'> & {
    result(
      requestId: string,
    ): Promise<
      | { state: 'pending'; requestId?: string; messageState?: unknown }
      | { state: 'replied'; requestId?: string; message: string }
      | { state: 'unavailable'; requestId?: string; reason?: string }
    >;
    /** Absent from an SDK older than Remote's terminal-send carriage (#7184): never offered. */
    capabilities?(): Promise<readonly string[]>;
    terminalSends?(): Promise<TerminalSend[]>;
    answerTerminalSend?(sendId: string, allow: boolean): Promise<TerminalSend>;
    /** Absent from an SDK older than Remote's send-now carriage (#4378): the ask is `unavailable`. */
    sendNow?(requestId: string): Promise<{
      state: string;
      requestId?: string;
      reason?: string;
      reasonText?: unknown;
      messageState?: unknown;
    }>;
    listAgents(): Promise<
      {
        id: string;
        name: string;
        presence: 'active' | 'offline' | 'unknown';
        person?: unknown;
        delivery?: unknown;
        /** Additive verified SDK field; absent until Remote ships it. */
        runningDriver?: unknown;
        activity?: unknown;
        observedAtMs?: unknown;
      }[]
    >;
  };
}
/** Exact when present, as remote-channel-v1 requires: a notice that does not parse makes the whole
 * reply unverifiable. Texts are non-empty and at most 512 bytes of UTF-8. */
function identity(notice: unknown): asserts notice is SendIdentity {
  const text = (value: unknown) =>
    typeof value === 'string' && value.length > 0 && new TextEncoder().encode(value).length <= 512;
  requireValue(notice !== null && typeof notice === 'object' && !Array.isArray(notice));
  const value = notice as Record<string, unknown>;
  if (value.state === 'anonymous') {
    exactKeys(value, ['state', 'reason', 'message']);
    requireValue(
      (USER_NAME_REASONS as readonly unknown[]).includes(value.reason) && text(value.message),
    );
  } else {
    requireValue(value.state === 'person');
    exactKeys(value, ['state', 'name', 'renamedFrom']);
    requireValue(text(value.name) && text(value.renamedFrom));
  }
}
function state(value: SendState, id: string): SendState {
  if ('identity' in value && value.identity !== undefined) identity(value.identity);
  requireValue(
    value.operationId === id &&
      ['accepted', 'held', 'uncertain', 'refused', 'cancelled'].includes(value.state),
  );
  requireValue(
    !('scope' in value) ||
      value.scope === undefined ||
      (value.state === 'refused' &&
        value.reason === 'REMOTE_SCOPE_DENIED' &&
        value.scope === 'talk'),
  );
  if (value.state === 'accepted') requestId(value.requestId);
  return structuredClone(value);
}
/** Wrap the exact verified session retained by Registration/Live. Reopening
 * here would end Live's tunnels; the SDK owns sequence resync and same-ID reads.
 * Registration must rebuild this client and its AskControllers when replacing
 * the Session; an old client never adopts a replacement session implicitly. */
export async function createRemoteClient(
  mount: URL,
  supplied?: OperationsSdk,
  opened?: unknown,
  send: typeof fetch = fetch,
): Promise<RemoteClient> {
  requireValue(opened !== null && typeof opened === 'object');
  const session = opened as Record<string, unknown>;
  requireValue(typeof session.sessionId === 'string');
  time(session.serverTimeMs as number);
  const grantRevision = String(session.grantRevision);
  decimal(grantRevision);
  const expiresAtMs = session.expiresAtMs;
  requireValue(expiresAtMs === null || typeof expiresAtMs === 'number');
  if (expiresAtMs !== null) time(expiresAtMs as number);
  const sdk = supplied ?? ((await remoteSdk()) as unknown as OperationsSdk);
  requireValue(typeof sdk.operations === 'function');
  const ops = sdk.operations(opened, { timeoutMs: 20000 });
  // The SDK marks its channel ended after signed eviction. Keep the first
  // eviction here so a later generic ENDED/opaque-close read cannot erase it.
  let knownEviction: SessionEvictedError | undefined;
  const returned = (value: SendState, id: string): SendState => {
    const verified = state(value, id);
    knownEviction ??= sessionEviction(verified);
    return verified;
  };
  const evicted = (error: unknown): SessionEvictedError | undefined => {
    if (
      sdk.RefusalError &&
      error instanceof sdk.RefusalError &&
      error.code === 'REMOTE_SESSION_EVICTED' &&
      Number.isSafeInteger(error.limit) &&
      (error.limit ?? 0) > 0
    )
      return new SessionEvictedError(error.limit!, error.settingsUrl);
    return undefined;
  };
  const sessionFault = (error: unknown): SessionEndCode | undefined => {
    if (
      sdk.RefusalError &&
      error instanceof sdk.RefusalError &&
      error.code === 'REMOTE_SESSION_ENDED'
    )
      return 'REMOTE_SESSION_ENDED';
    if (
      sdk.ClientError &&
      error instanceof sdk.ClientError &&
      error.code === 'sequence_unavailable'
    )
      return 'REMOTE_SEQUENCE_UNAVAILABLE';
    return undefined;
  };
  const observe = async <T>(action: () => Promise<T>): Promise<T> => {
    if (knownEviction) throw knownEviction;
    try {
      const value = await action();
      if (knownEviction) throw knownEviction;
      return value;
    } catch (error) {
      if (knownEviction) throw knownEviction;
      const eviction = evicted(error);
      if (eviction) {
        knownEviction ??= eviction;
        throw knownEviction;
      }
      const code = sessionFault(error);
      if (code) throw new SessionEndedError(code);
      if (sdk.RefusalError && error instanceof sdk.RefusalError)
        throw new ReadRefusedError(refusalReason(error.code));
      throw error;
    }
  };
  // Remote decides who may answer: only a grant whose capabilities list terminal sends asks for them.
  let offered: Promise<boolean> | undefined;
  const offeredNow = () =>
    typeof ops.capabilities === 'function' && typeof ops.terminalSends === 'function'
      ? (offered ??= observe(() => ops.capabilities!()).then(
          (operations) => operations.includes('terminalSends.list'),
          () => {
            offered = undefined;
            return false;
          },
        ))
      : Promise.resolve(false);
  return {
    context: async () => {
      if (knownEviction) throw knownEviction;
      if (expiresAtMs !== null && Date.now() >= (expiresAtMs as number))
        throw new SessionEndedError('REMOTE_SESSION_ENDED');
      const current = await jsonResponse(
        await send(new URL('api/session', mount), {
          signal: AbortSignal.timeout(10000),
        }),
        8192,
      );
      const door = await jsonResponse(
        await send(new URL('/sdk/mount', mount), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ path: mount.pathname }),
          signal: AbortSignal.timeout(10000),
        }),
        8192,
      );
      exactKeys(current, ['deviceId', 'publicKey', 'grantRevision', 'name']);
      exactKeys(door, ['machineId', 'windowId', 'address', 'extension', 'mount']);
      generatedId(current.deviceId as string);
      generatedId(door.machineId as string);
      decimal(current.grantRevision as string);
      if (current.grantRevision !== grantRevision)
        throw new SessionEndedError('REMOTE_SESSION_ENDED');
      requireValue(typeof current.name === 'string' && current.name.length > 0);
      requireValue(door.extension === 'colab' && door.mount === mount.pathname);
      return {
        machineId: door.machineId as string,
        deviceId: current.deviceId as string,
        grantRevision,
        deviceName: current.name as string,
        expiresAtMs: expiresAtMs as number | null,
        mode: null,
      };
    },
    listAgents: async () => {
      const rows = await observe(() => ops.listAgents());
      requireValue(Array.isArray(rows) && rows.length <= 256);
      for (const row of rows) {
        coreId(row.id);
        requireValue(
          typeof row.name === 'string' && ['active', 'offline', 'unknown'].includes(row.presence),
        );
      }
      return rows.map(({ id, name, presence, person, runningDriver, activity, observedAtMs }) => ({
        id,
        name,
        presence,
        ...(person === true ? { person: true as const } : {}),
        ...(runningDriver === 'claude' || runningDriver === 'codex' ? { runningDriver } : {}),
        ...(agentActivity(activity) ? { activity: agentActivity(activity) } : {}),
        ...(Number.isSafeInteger(observedAtMs) && Number(observedAtMs) >= 0
          ? { observedAtMs: observedAtMs as number }
          : {}),
      }));
    },
    send: async (input) => {
      generatedId(input.operationId);
      coreId(input.agentId);
      try {
        if (knownEviction) throw knownEviction;
        return returned(await ops.send(input), input.operationId);
      } catch (error) {
        if (error instanceof SessionEvictedError) throw error;
        const eviction = evicted(error);
        if (eviction) {
          knownEviction ??= eviction;
          throw knownEviction;
        }
        return { state: 'uncertain', operationId: input.operationId, reason: sessionFault(error) };
      }
    },
    operation: async (id) => {
      generatedId(id);
      try {
        return returned(await observe(() => ops.operation(id)), id);
      } catch (error) {
        if (
          error instanceof SessionEndedError ||
          error instanceof SessionEvictedError ||
          error instanceof ReadRefusedError
        )
          throw error;
        return { state: 'uncertain', operationId: id, reason: sessionFault(error) };
      }
    },
    result: async (id) => {
      requestId(id);
      const result = await observe(() => ops.result(id));
      requireValue(
        (result.requestId === undefined || result.requestId === id) &&
          ['pending', 'replied', 'unavailable'].includes(result.state),
      );
      if (result.state === 'replied') {
        requireValue(typeof result.message === 'string');
        return { state: 'replied', requestId: id, message: result.message };
      }
      if (result.state === 'unavailable')
        return {
          state: 'unavailable',
          requestId: id,
          ...(result.reason === undefined ? {} : { reason: result.reason }),
        };
      // Core's message state rides a pending result only (#4317). It is display only, so one that
      // does not parse is no state: the ask shows what it showed without it.
      const messageState = parseMessageState(result.messageState);
      return { state: 'pending', requestId: id, ...(messageState ? { messageState } : {}) };
    },
    sendNow: async (id) => {
      requestId(id);
      if (typeof ops.sendNow !== 'function') return { state: 'unavailable' };
      let reply: Awaited<ReturnType<NonNullable<typeof ops.sendNow>>>;
      try {
        reply = await observe(() => ops.sendNow!(id));
      } catch (error) {
        // The session ending is the session's to handle; a refusal Remote signed typed nothing;
        // anything else (a timeout, a closed socket, an unreadable answer) may have reached Core.
        if (error instanceof SessionEndedError || error instanceof SessionEvictedError) throw error;
        if (error instanceof ReadRefusedError) return { state: 'refused', reason: error.code };
        return { state: 'unconfirmed' };
      }
      const known = SEND_NOW_STATES.find((state) => state === reply?.state);
      // Whatever the reply carries beyond Core's code and state is display only: not a code, or not
      // a state, is not shown. A state this client does not know may have typed, so it is never
      // read as `sent` or as `refused`.
      const reason =
        typeof reply?.reason === 'string' && SEND_NOW_CODE.test(reply.reason)
          ? reply.reason
          : undefined;
      // Core's sentence is one plain line for the code it travels with, drawn as text; any other
      // value, or one without its code, is not shown.
      const reasonText = reason && oneLine(reply?.reasonText) ? reply.reasonText : undefined;
      const messageState = parseMessageState(reply?.messageState);
      return {
        state: known ?? 'unconfirmed',
        ...(reason ? { reason } : {}),
        ...(reasonText ? { reasonText } : {}),
        ...(messageState ? { messageState } : {}),
      };
    },
    terminalSendsOffered: offeredNow,
    terminalSends: async () => {
      if (!(await offeredNow())) return [];
      const rows = await observe(() => ops.terminalSends!());
      requireValue(Array.isArray(rows) && rows.length <= 256);
      return rows.map((row) => structuredClone(row));
    },
    answerTerminalSend: async (sendId, allow) => {
      requestId(sendId);
      requireValue(typeof allow === 'boolean' && typeof ops.answerTerminalSend === 'function');
      if (!(await offeredNow())) throw new ReadRefusedError('REMOTE_SCOPE_DENIED');
      const settled = await observe(() => ops.answerTerminalSend!(sendId, allow));
      requireValue(settled.sendId === sendId);
      return structuredClone(settled);
    },
  };
}
