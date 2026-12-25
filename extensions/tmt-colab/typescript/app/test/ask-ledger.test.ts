import { readFileSync } from 'node:fs';
import { setTimeout as realWait } from 'node:timers/promises';
import { afterEach, describe, expect, it, vi } from 'vite-plus/test';
import { binary } from '@tmt/colab-client';
import { UnadoptedAskError, AskController, type AskControllerOptions } from '../src/ask-attempt.js';
import { AskRecordStore } from '../src/ask-record-store.js';
import { OwnRecordConflict } from '../src/own-publication.js';
import {
  ASK_OBSERVATION_MS,
  readAskViews,
  VerifiedAsks,
  type AskLedgerView,
} from '../src/ask-records.js';
import { FrozenAsk } from '../src/ask-intent.js';
import {
  createRemoteClient,
  type RemoteAgent,
  SessionEndedError,
  SessionEvictedError,
  ReadRefusedError,
  provablyUnsent,
  REMOTE_REFUSAL_CODES,
  TALK_NOT_ENABLED,
  refusalReason,
} from '../src/ask-remote.js';
import type { OwnState } from '../src/fold-protocol.js';
import type { MessageState } from '../src/message-state.js';
import type { SendNowReply } from '../src/ask-remote.js';
import { destination, id, RemoteDouble, selection } from './ask-fixtures.js';
const draft = new Map<string, unknown>();
let storageFailure: 'read' | 'write' | 'delete' | undefined;
vi.mock('../src/storage.js', () => ({
  deleteRecord: async (key: string) => {
    if (storageFailure === 'delete') throw new Error('Storage unavailable');
    draft.delete(key);
  },
  record: async (key: string, ...values: unknown[]) => {
    if (storageFailure === (values.length ? 'write' : 'read'))
      throw new Error('Storage unavailable');
    if (values.length) draft.set(key, structuredClone(values[0]));
    else return draft.get(key);
  },
}));
const locks = new Map<string, Promise<unknown>>();
vi.stubGlobal('navigator', {
  locks: {
    request: async (key: string, action: () => Promise<unknown>) => {
      const task = (locks.get(key) ?? Promise.resolve()).then(action);
      locks.set(
        key,
        task.catch(() => {}),
      );
      return task;
    },
  },
});
const vector = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/send-preview-v1.json', import.meta.url), 'utf8'),
);
const hex = (s: string) => Uint8Array.from(s.match(/../g) ?? [], (v) => parseInt(v, 16));
async function setup(
  onPublish?: (root: string, key: string) => void,
  options: Partial<AskControllerOptions> = {},
) {
  draft.clear();
  storageFailure = undefined;
  const key = await crypto.subtle.importKey(
    'pkcs8',
    hex('302e020100300506032b657004220420' + vector.seed),
    'Ed25519',
    false,
    ['sign'],
  );
  const own: OwnState = { [id(4)]: { intents: {}, messages: {}, replies: {}, threads: {} } };
  const store = new AskRecordStore({
    space: selection().space,
    page: id(1),
    deviceId: id(4),
    publicKey: hex(vector.publicKey),
    readOwn: () => own,
    publish: async (root, key, value) => {
      onPublish?.(root, key);
      own[id(4)][root][key] = structuredClone(value);
    },
  });
  const remote = new RemoteDouble();
  const controller = new AskController({ store, remote, key, selection, ...options });
  return { key, own, store, remote, controller };
}
it('coalesces concurrent inventory reads and never gates Send on missing optional activity', async () => {
  const { controller, remote } = await setup();
  const list = vi.spyOn(remote, 'listAgents');
  await Promise.all([
    controller.destinations(),
    controller.observeDestinations(),
    controller.observeDestinations(),
  ]);
  expect(list).toHaveBeenCalledTimes(1);
  const preview = controller.prepare(destination());
  const now = performance.now();
  const clock = vi.spyOn(performance, 'now').mockReturnValue(now + 5000);
  list.mockRejectedValueOnce(new Error('Optional inventory unavailable'));
  try {
    expect((await controller.send(preview)).state).toBe('accepted');
    expect(list).toHaveBeenCalledTimes(2);
    expect(remote.sends).toHaveLength(1);
  } finally {
    clock.mockRestore();
  }
});
it('a send checks its own session before the optional inventory read beside it (#8176)', async () => {
  const { controller, remote } = await setup();
  await controller.destinations();
  const preview = controller.prepare(destination());
  const now = performance.now();
  const clock = vi.spyOn(performance, 'now').mockReturnValue(now + 5000);
  const context = vi.spyOn(remote, 'context').mockRejectedValueOnce(new Error('Network lost'));
  try {
    // The first request after Send is the send's own: losing it stops the send, with nothing adopted.
    await expect(controller.send(preview)).rejects.toBeInstanceOf(UnadoptedAskError);
    expect(context).toHaveBeenCalledTimes(2);
    expect(remote.sends).toHaveLength(0);
  } finally {
    clock.mockRestore();
  }
});
it('coalesced inventory refusals retain the directory phase for every observer', async () => {
  const { controller, remote } = await setup();
  const list = vi
    .spyOn(remote, 'listAgents')
    .mockRejectedValue(new ReadRefusedError('REMOTE_SCOPE_DENIED'));
  const results = await Promise.all([
    controller.observeDestinations(),
    controller.observeDestinations(),
  ]);
  expect(list).toHaveBeenCalledTimes(1);
  expect(results).toEqual(
    [0, 1].map(() => ({
      kind: 'unavailable',
      phase: 'directory',
      failure: 'refused',
      code: 'REMOTE_SCOPE_DENIED',
    })),
  );
});
it('publishes immutable intent and dispatching before one effect, then reads an empty final without resend', async () => {
  const { controller, remote, store, own, key } = await setup();
  await controller.destinations();
  const preview = controller.prepare(destination());
  const send = remote.send.bind(remote);
  remote.send = async (input) => {
    expect((await store.view(input.operationId)).state).toBe('dispatching');
    expect(own[id(4)].intents[input.operationId]).toBeDefined();
    return send(input);
  };
  const one = controller.send(preview),
    two = controller.send(preview);
  expect(one).toBe(two);
  const accepted = await one;
  expect(accepted.state).toBe('accepted');
  expect(remote.sends).toHaveLength(1);
  expect(remote.sends[0].message).toBe(preview.view.message);
  expect(preview.view.deliveredMessage).toBe(`[remote: Fixture browser]\n${preview.view.message}`);
  const replied = await controller.recover(preview.view.operationId);
  expect(replied.reply?.body).toBe('');
  expect(replied.reply?.agentId).toBe(id(6));
  expect(remote.sends).toHaveLength(1);
  const reloaded = new AskController({ store, remote, key, selection });
  expect((await reloaded.recover(preview.view.operationId)).reply?.body).toBe('');
  expect(remote.sends).toHaveLength(1);
});
it('a malformed attribution notice makes the reply unverifiable, as the SDK parse does (#4255)', async () => {
  const good: unknown[] = [
    { state: 'anonymous', reason: 'USER_NAME_TAKEN', message: 'x'.repeat(512) },
    { state: 'person', name: 'ben-user', renamedFrom: 'ben' },
  ];
  const bad: unknown[] = [
    // a missing key, an extra key, an empty text, a text over 512 bytes (multi-byte counts as bytes)
    { state: 'person', name: 'ben-user' },
    { state: 'person', renamedFrom: 'ben' },
    { state: 'person', name: 'ben-user', renamedFrom: 'ben', extra: 1 },
    { state: 'person', name: '', renamedFrom: 'ben' },
    { state: 'person', name: 'ben-user', renamedFrom: 'x'.repeat(513) },
    { state: 'person', name: 'é'.repeat(257), renamedFrom: 'ben' },
    { state: 'anonymous', reason: 'USER_NAME_TAKEN' },
    { state: 'anonymous', message: 'm' },
    { state: 'anonymous', reason: 'USER_NAME_TAKEN', message: '' },
    { state: 'anonymous', reason: 'USER_NAME_TAKEN', message: 'x'.repeat(513) },
    { state: 'anonymous', reason: 'USER_NAME_TAKEN', message: 'm', extra: true },
    // an unknown state, a foreign reason, a non-text message, and shapes that are not notices
    { state: 'stranger', name: 'a', renamedFrom: 'b' },
    { state: 'anonymous', reason: 'REMOTE_CLOSED', message: 'm' },
    { state: 'anonymous', reason: 'USER_NAME_TAKEN', message: 7 },
    null,
    [],
    'anonymous',
  ];
  const session = {
    sessionId: id(7),
    serverTimeMs: Date.now(),
    grantRevision: 1,
    expiresAtMs: null,
  };
  const adapter = async (identity: unknown) =>
    createRemoteClient(
      new URL('http://example.test/x/colab/'),
      {
        operations: () => ({
          listAgents: async () => [],
          send: async (input) =>
            ({
              state: 'accepted',
              operationId: input.operationId,
              requestId: `req_${id(8)}`,
              ...(identity === undefined ? {} : { identity }),
            }) as never,
          operation: async (operationId) => ({ state: 'uncertain', operationId }),
          result: async (requestId) => ({ state: 'replied', requestId, message: '' }),
        }),
      },
      session,
      async (url) =>
        new Response(
          JSON.stringify(
            String(url).endsWith('/api/session')
              ? { deviceId: id(4), publicKey: vector.publicKey, name: 'F', grantRevision: '1' }
              : {
                  machineId: id(5),
                  windowId: id(7),
                  address: 'http://example.test',
                  extension: 'colab',
                  mount: '/x/colab/',
                },
          ),
        ),
    );
  const input = { operationId: id(9), agentId: id(6), message: 'hi' };
  for (const value of good) {
    const sent = await (await adapter(value)).send(input);
    expect(sent, JSON.stringify(value)).toMatchObject({ state: 'accepted', identity: value });
  }
  expect(await (await adapter(undefined)).send(input)).not.toHaveProperty('identity');
  for (const value of bad) {
    const sent = await (await adapter(value)).send(input);
    // Unverifiable: the notice never reaches the page, and nothing is presented as accepted.
    expect(sent.state, JSON.stringify(value)).toBe('uncertain');
    expect(sent, JSON.stringify(value)).not.toHaveProperty('identity');
  }
});
it('same-operation concurrent controllers cannot dispatch twice and conflicts preserve original intent', async () => {
  const { controller, remote, store, key } = await setup();
  const second = new AskController({ store, remote, key, selection });
  await controller.destinations();
  await second.destinations();
  const frozen = controller.prepare(destination());
  const results = await Promise.all([controller.send(frozen), second.send(frozen)]);
  expect(results.map((r) => r.state)).toEqual(['accepted', 'accepted']);
  expect(remote.sends).toHaveLength(1);
  const changed = FrozenAsk.capture({ ...selection(), comment: 'changed' }, destination(), {
    operationId: frozen.view.operationId,
  });
  await expect(second.send(changed)).rejects.toThrow('INTENT_CONFLICT');
  const third = new AskController({ store, remote, key, selection });
  await expect(third.send(changed)).rejects.toThrow('INTENT_CONFLICT');
  expect((await store.view(frozen.view.operationId)).intent.message).toBe(frozen.view.message);
  expect(remote.sends).toHaveLength(1);
});
it('a lost effect response stays uncertain through absent recovery and abandon never cancels or retries', async () => {
  const { controller, remote } = await setup();
  remote.mode = 'throw';
  await controller.destinations();
  const frozen = controller.prepare(destination());
  expect((await controller.send(frozen)).state).toBe('uncertain');
  expect((await controller.recover(frozen.view.operationId)).state).toBe('uncertain');
  expect((await controller.abandon(frozen.view.operationId)).reason).toBe(
    'MAY_HAVE_BEEN_DELIVERED',
  );
  expect((await controller.recover(frozen.view.operationId)).state).toBe('abandoned');
  expect(remote.sends).toHaveLength(1);
});
it('an unconfirmed ask goes out again under its own ID, and the ledger says what came back (#9404)', async () => {
  const { controller, remote } = await setup();
  await controller.destinations();
  const again = async (mode: RemoteDouble['mode']) => {
    remote.mode = 'throw';
    const frozen = controller.prepare(destination());
    expect((await controller.send(frozen)).state).toBe('uncertain');
    remote.mode = mode;
    return frozen.view.operationId;
  };
  for (const mode of ['accepted', 'held'] as const) {
    remote.sends = [];
    const operationId = await again(mode);
    expect((await controller.resend(operationId)).state).toBe(mode);
    expect(remote.sends).toHaveLength(2);
    expect(remote.sends[1]).toEqual(remote.sends[0]);
    // Confirmed: nothing more goes out.
    expect((await controller.resend(operationId)).state).toBe(mode);
    expect(remote.sends).toHaveLength(2);
  }
  // Remote's own refusal does not prove that the first try never arrived.
  const refused = await again('refused');
  await expect(controller.resend(refused)).rejects.toMatchObject({ code: 'REMOTE_SCOPE_DENIED' });
  expect((await controller.recover(refused)).state).toBe('uncertain');
  const lost = await again('throw');
  await expect(controller.resend(lost)).rejects.toThrow();
  expect((await controller.recover(lost)).state).toBe('uncertain');
});
it('an unconfirmed ask older than seven days or of another machine is not sent again (#9404)', async () => {
  const { controller, remote } = await setup();
  await controller.destinations();
  remote.mode = 'throw';
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  remote.mode = 'accepted';
  const context = await remote.context();
  remote.context = async () => ({ ...context, machineId: id(77) });
  await expect(controller.resend(frozen.view.operationId)).rejects.toThrow();
  remote.context = async () => context;
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 7 * 86_400_000 + 1000);
  await expect(controller.resend(frozen.view.operationId)).rejects.toThrow();
  now.mockRestore();
  expect(remote.sends).toHaveLength(1);
  expect((await controller.resend(frozen.view.operationId)).state).toBe('accepted');
});
it('a record another tab of the device already wrote with a different value ends the recovery pass without a write or a failure; the next pass records it', async () => {
  // The device's leader refused the write: the own stream keeps the first value (#3083).
  let refuse = true;
  const { controller, own } = await setup((root) => {
    if (refuse && root === 'replies') throw new OwnRecordConflict();
  });
  await controller.destinations();
  const sent = await controller.send(controller.prepare(destination()));
  expect(sent.state).toBe('accepted');
  const operationId = sent.intent.operationId;
  const quiet = await controller.recover(operationId);
  expect(quiet.state).toBe('accepted');
  expect(quiet.reply).toBeNull();
  expect(own[id(4)].replies[operationId]).toBeUndefined();
  refuse = false;
  expect((await controller.recover(operationId)).reply?.body).toBe('');
  expect(own[id(4)].replies[operationId]).toBeDefined();
});
it('a rename or changed grant revision before publication refuses without sending', async () => {
  const { controller, remote, store } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  const context = await remote.context();
  remote.context = async () => ({ ...context, deviceName: 'Renamed', grantRevision: '2' });
  await expect(controller.send(frozen)).rejects.toThrow();
  expect(remote.sends).toHaveLength(0);
  expect(await store.views()).toHaveLength(0);
});
it('all-stream views verify possession and same-stream agent/request attribution', async () => {
  const { controller, remote, own } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  const view = await controller.send(frozen);
  await controller.recover(view.intent.operationId);
  const signer = (writer: string) => (writer === id(4) ? hex(vector.publicKey) : undefined);
  expect(
    (await readAskViews(own, { space: selection().space, page: id(1) }, signer))[0].reply?.body,
  ).toBe('');
  const wrong = structuredClone(own);
  (wrong[id(4)].replies[view.intent.operationId] as unknown as AskLedgerView['reply'])!.agentId =
    id(99);
  expect(await readAskViews(wrong, { space: selection().space, page: id(1) }, signer)).toHaveLength(
    0,
  );
  const other = { [id(99)]: own[id(4)] };
  expect(
    await readAskViews(other, { space: selection().space, page: id(1) }, () =>
      hex(vector.publicKey),
    ),
  ).toHaveLength(0);
  const changed = structuredClone(own);
  const ask = changed[id(4)].intents[view.intent.operationId] as unknown as {
    signed: { finalBytes: string };
  };
  ask.signed.finalBytes = btoa('changed');
  expect(
    await readAskViews(changed, { space: selection().space, page: id(1) }, signer),
  ).toHaveLength(0);
  expect(remote.sends).toHaveLength(1);
});
it('a verified-ask cache reads the same views and still refuses a changed record or key', async () => {
  const { controller, remote, own } = await setup();
  await controller.destinations();
  const view = await controller.send(controller.prepare(destination()));
  await controller.recover(view.intent.operationId);
  const scope = { space: selection().space, page: id(1) };
  const signer = (writer: string) => (writer === id(4) ? hex(vector.publicKey) : undefined);
  const plain = await readAskViews(own, scope, signer);
  const verified = new VerifiedAsks();
  expect(await readAskViews(own, scope, signer, verified)).toEqual(plain);
  expect(await readAskViews(own, scope, signer, verified)).toEqual(plain);
  const changed = structuredClone(own);
  const ask = changed[id(4)].intents[view.intent.operationId] as unknown as {
    signed: { finalBytes: string; signature: string };
  };
  ask.signed.finalBytes = btoa('changed');
  expect(await readAskViews(changed, scope, signer, verified)).toHaveLength(0);
  const resigned = structuredClone(own);
  const other = resigned[id(4)].intents[view.intent.operationId] as unknown as {
    signed: { signature: string };
  };
  other.signed.signature = btoa('x'.repeat(64));
  expect(await readAskViews(own, scope, signer, verified)).toEqual(plain);
  expect(await readAskViews(resigned, scope, signer, verified)).toHaveLength(0);
  const otherKey = hex(vector.publicKey);
  otherKey[0] ^= 1;
  expect(await readAskViews(own, scope, signer, verified)).toEqual(plain);
  expect(await readAskViews(own, scope, () => otherKey, verified)).toHaveLength(0);
  expect(remote.sends).toHaveLength(1);
});
// #5872: the observation loop reads the store's views every few seconds while an ask is open, and
// each read used to decode and verify every signed ask again; on a page with many asks that was
// a quarter-second main-thread task per read. An unchanged record verifies once per store.
it('repeated store views verify each unchanged ask once and a changed record again', async () => {
  const { controller, store, own } = await setup();
  await controller.destinations();
  const first = await controller.send(controller.prepare(destination()));
  await controller.send(controller.prepare(destination()));
  const verify = vi.spyOn(crypto.subtle, 'verify');
  try {
    const plain = await store.views();
    expect(plain).toHaveLength(2);
    const once = verify.mock.calls.length;
    expect(once).toBeLessThanOrEqual(2);
    for (let i = 0; i < 5; i++) expect(await store.views()).toEqual(plain);
    expect(verify).toHaveBeenCalledTimes(once);
    // A changed signature is a changed record: it is checked again, and refused.
    const ask = own[id(4)].intents[first.intent.operationId] as unknown as {
      signed: { signature: string };
    };
    const signature = ask.signed.signature;
    ask.signed.signature = btoa('x'.repeat(64))
      .replaceAll('+', '-')
      .replaceAll('/', '_')
      .replace(/=+$/, '');
    expect(await store.views()).toHaveLength(1);
    // The refused read forgot the original, so the restored record verifies again, once.
    ask.signed.signature = signature;
    expect(await store.views()).toEqual(plain);
    expect(await store.views()).toEqual(plain);
    expect(verify).toHaveBeenCalledTimes(once + 1);
    // A record that gains a key no longer matches its verified shape.
    (own[id(4)].intents[first.intent.operationId] as unknown as Record<string, unknown>).extra = 1;
    expect(await store.views()).toHaveLength(1);
  } finally {
    verify.mockRestore();
  }
});
it('SDK adapter keeps the shared session and observes the original ID and ignores unknown delivery values', async () => {
  let wrappers = 0;
  const sends: unknown[] = [],
    observations: string[] = [];
  const session = {
    sessionId: id(7),
    serverTimeMs: Date.now(),
    grantRevision: 1,
    expiresAtMs: null,
  };
  const adapter = await createRemoteClient(
    new URL('http://example.test/x/colab/'),
    {
      operations: (shared) => {
        expect(shared).toBe(session);
        wrappers++;
        return {
          listAgents: async () => [
            {
              id: id(6),
              name: 'Agent',
              presence: 'active',
              delivery: { future: 'unknown' },
              runningDriver: 'claude',
              activity: { state: 'working', sinceMs: 123 },
              observedAtMs: 200,
            },
            {
              id: id(60),
              name: 'Agent',
              presence: 'active',
              runningDriver: 'codex',
              activity: { state: 'idle', sinceMs: null },
            },
            { id: id(61), name: 'claude', presence: 'active', driver: 'claude' },
            {
              id: id(62),
              name: 'codex',
              presence: 'active',
              runningDriver: 'driver',
              activity: { state: 'working', sinceMs: '123' },
            },
            { id: id(63), name: 'Agent', presence: 'active', runningDriver: null },
          ],
          send: async (input) => {
            sends.push(input);
            throw new Error('timeout');
          },
          operation: async (operationId) => {
            observations.push(operationId);
            return { state: 'uncertain', operationId };
          },
          result: async (requestId) => ({ state: 'replied', requestId, message: '' }),
        };
      },
    },
    session,
    async (url) =>
      new Response(
        JSON.stringify(
          String(url).endsWith('/api/session')
            ? {
                deviceId: id(4),
                publicKey: vector.publicKey,
                name: 'Fixture browser',
                grantRevision: '1',
              }
            : {
                machineId: id(5),
                windowId: id(7),
                address: 'http://example.test',
                extension: 'colab',
                mount: '/x/colab/',
              },
        ),
      ),
  );
  expect(await adapter.listAgents()).toEqual([
    {
      id: id(6),
      name: 'Agent',
      presence: 'active',
      runningDriver: 'claude',
      activity: { state: 'working', sinceMs: 123 },
      observedAtMs: 200,
    },
    {
      id: id(60),
      name: 'Agent',
      presence: 'active',
      runningDriver: 'codex',
      activity: { state: 'idle', sinceMs: null },
    },
    { id: id(61), name: 'claude', presence: 'active' },
    { id: id(62), name: 'codex', presence: 'active' },
    { id: id(63), name: 'Agent', presence: 'active' },
  ]);
  expect((await adapter.context()).deviceName).toBe('Fixture browser');
  expect((await adapter.send({ operationId: id(9), agentId: id(6), message: 'exact' })).state).toBe(
    'uncertain',
  );
  expect((await adapter.operation(id(9))).state).toBe('uncertain');
  expect(sends).toHaveLength(1);
  expect(observations).toEqual([id(9)]);
  expect(wrappers).toBe(1);
  expect(await adapter.result(`req_${id(8)}`)).toEqual({
    state: 'replied',
    requestId: `req_${id(8)}`,
    message: '',
  });
  expect(binary(vector.finalBytes, 65536).length).toBeGreaterThan(0);
});

it('visible bounded observation publishes finals through reads only and abort stops further tracking', async () => {
  const { controller, remote } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  const stop = new AbortController();
  await controller.observe(stop.signal);
  expect((await controller.recover(frozen.view.operationId)).reply?.body).toBe('');
  expect(remote.sends).toHaveLength(1);
  stop.abort();
  await controller.observe(stop.signal);
  expect(remote.sends).toHaveLength(1);
});

it('activation reads an old annotation once while ordinary polling keeps its operation horizon', async () => {
  const { controller, remote, store, key } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  const before = await store.view(frozen.view.operationId);
  const result = vi.spyOn(remote, 'result');
  const clock = vi.spyOn(Date, 'now').mockReturnValue(before.intent.issuedAt + ASK_OBSERVATION_MS);
  try {
    const reloaded = new AskController({ store, remote, key, selection });
    await reloaded.observe(new AbortController().signal);
    expect(result).not.toHaveBeenCalled();
    expect(await store.view(frozen.view.operationId)).toEqual(before);
    await reloaded.observe(new AbortController().signal, true);
    const recovered = await store.view(frozen.view.operationId);
    expect(recovered.reply).toMatchObject({
      requestId: before.requestId,
      agentId: id(6),
      body: '',
    });
    expect(result).toHaveBeenCalledExactlyOnceWith(before.requestId);
    await reloaded.observe(new AbortController().signal, true);
    expect(result).toHaveBeenCalledOnce();
    expect(remote.sends).toHaveLength(1);
  } finally {
    clock.mockRestore();
    result.mockRestore();
  }
});

it('activation makes at most 256 sequential old-ask reads and does not retry failed older reads', async () => {
  const { controller, remote, store } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  const view = await store.view(frozen.view.operationId);
  const clock = vi
    .spyOn(Date, 'now')
    .mockReturnValue(view.intent.issuedAt + ASK_OBSERVATION_MS + 1000);
  const views = Array.from({ length: 257 }, (_, index) => ({
    ...view,
    intent: {
      ...view.intent,
      operationId: id(index + 100),
      issuedAt: view.intent.issuedAt - index,
    },
  }));
  const records = vi.spyOn(store, 'views').mockResolvedValue([...views].reverse());
  let active = 0,
    peak = 0;
  const recover = vi.spyOn(controller, 'recover').mockImplementation(async () => {
    peak = Math.max(peak, ++active);
    await Promise.resolve();
    active--;
    throw new ReadRefusedError('REMOTE_STATE_UNAVAILABLE');
  });
  try {
    await controller.observe(new AbortController().signal, true);
    expect(recover.mock.calls.map(([operationId]) => operationId)).toEqual(
      views.slice(0, 256).map((value) => value.intent.operationId),
    );
    expect(peak).toBe(1);
    await controller.observe(new AbortController().signal);
    expect(recover).toHaveBeenCalledTimes(256);
    expect(remote.sends).toHaveLength(1);
  } finally {
    recover.mockRestore();
    records.mockRestore();
    clock.mockRestore();
  }
});

it('preserves verified scope refusal and never dispatches again during recovery', async () => {
  const { controller, remote } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  remote.send = async (input) => {
    remote.sends.push(input);
    return { state: 'refused', operationId: input.operationId, reason: 'REMOTE_SCOPE_DENIED' };
  };
  expect((await controller.send(frozen)).reason).toBe('REMOTE_SCOPE_DENIED');
  expect((await controller.recover(frozen.view.operationId)).state).toBe('refused');
  expect(remote.sends).toHaveLength(1);
  expect(remote.reads).toEqual([]);
});

it('retains only the typed missing-talk refusal across reload and all-stream reads without resend', async () => {
  const { controller, remote, store, own, key } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  remote.send = async (input) => {
    remote.sends.push(input);
    return {
      state: 'refused',
      operationId: input.operationId,
      reason: 'REMOTE_SCOPE_DENIED',
      scope: 'talk',
    };
  };
  const refused = await controller.send(frozen);
  expect(refused).toMatchObject({ state: 'refused', reason: TALK_NOT_ENABLED, requestId: null });
  expect(provablyUnsent(refused)).toBe(true);
  const reloaded = new AskController({ store, remote, key, selection });
  expect((await reloaded.recover(frozen.view.operationId)).reason).toBe(TALK_NOT_ENABLED);
  const views = await readAskViews(own, { space: selection().space, page: id(1) }, (writer) =>
    writer === id(4) ? hex(vector.publicKey) : undefined,
  );
  expect(views[0].reason).toBe(TALK_NOT_ENABLED);
  expect(remote.sends).toHaveLength(1);
  expect(remote.reads).toEqual([]);
});

it('never infers missing talk from an untyped or differently scoped refusal', () => {
  expect(refusalReason('REMOTE_SCOPE_DENIED')).toBe('REMOTE_SCOPE_DENIED');
  expect(refusalReason('REMOTE_SCOPE_DENIED', 'talk')).toBe(TALK_NOT_ENABLED);
  expect(() => refusalReason('REMOTE_CLOSED', 'talk')).toThrow();
  expect(() => refusalReason('REMOTE_SCOPE_DENIED', 'agents' as 'talk')).toThrow();
  expect(provablyUnsent({ state: 'uncertain', reason: TALK_NOT_ENABLED, requestId: null })).toBe(
    false,
  );
  expect(
    provablyUnsent({ state: 'refused', reason: TALK_NOT_ENABLED, requestId: `req_${id(8)}` }),
  ).toBe(false);
});

it('publishes uncertainty before requesting Session replacement and never reuses its preview', async () => {
  const { store, key, remote, own } = await setup();
  const notifications: string[] = [];
  const controller = new AskController({
    store,
    key,
    remote,
    selection,
    sessionEnded: () => {
      const states = Object.values(own[id(4)].messages) as unknown as { state: string }[];
      notifications.push(states.at(-1)!.state);
    },
  });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  remote.send = async (input) => {
    remote.sends.push(input);
    return { state: 'uncertain', operationId: input.operationId, reason: 'REMOTE_SESSION_ENDED' };
  };
  expect((await controller.send(frozen)).reason).toBe('REMOTE_SESSION_ENDED');
  expect(notifications).toEqual(['uncertain']);
  await controller.observe(new AbortController().signal);
  expect(remote.reads).toEqual([]);
  expect(() => controller.prepare(destination())).toThrow();
  expect(remote.sends).toHaveLength(1);
});

it('a session-ending final read stops observation, preserves its accepted record, then a new controller recovers read-only', async () => {
  const { store, remote, key, own } = await setup();
  const ended = vi.fn();
  const controller = new AskController({ store, remote, key, selection, sessionEnded: ended });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  const before = structuredClone(own);
  const read = vi.fn(async () => {
    throw new SessionEndedError('REMOTE_SESSION_ENDED');
  });
  remote.result = read;
  await controller.observe(new AbortController().signal);
  await controller.observe(new AbortController().signal);
  expect(read).toHaveBeenCalledOnce();
  expect(ended).toHaveBeenCalledOnce();
  expect(own).toEqual(before);
  const next = new RemoteDouble();
  const reconnected = new AskController({ store, remote: next, key, selection });
  const reads: number[] = [];
  next.result = async (requestId) => {
    reads.push(performance.now());
    return reads.length === 3
      ? { state: 'replied', requestId, message: '' }
      : { state: 'pending', requestId };
  };
  vi.useFakeTimers({ toFake: ['performance', 'setTimeout', 'clearTimeout'] });
  const stop = new AbortController();
  const observing = reconnected.observe(stop.signal);
  try {
    await observationSleep();
    await vi.advanceTimersByTimeAsync(2000);
    await observationSleep();
    await vi.advanceTimersByTimeAsync(4000);
    await observing;
    expect(reads).toEqual([0, 2000, 6000]);
    expect((await store.view(frozen.view.operationId)).reply?.body).toBe('');
    expect(next.sends).toEqual([]);
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    stop.abort();
    await observing;
    vi.useRealTimers();
  }
});

it('an evicted Ask read passes the verified limit to the page without dispatching again', async () => {
  const { store, remote, key } = await setup();
  const ended = vi.fn();
  const controller = new AskController({ store, remote, key, selection, sessionEnded: ended });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  const eviction = new SessionEvictedError(8, 'https://example.test/remote/settings');
  remote.result = vi.fn(async () => {
    throw eviction;
  });
  await expect(controller.recover(frozen.view.operationId)).rejects.toBe(eviction);
  expect(ended).toHaveBeenCalledExactlyOnceWith(eviction);
  await controller.observe(new AbortController().signal);
  expect(remote.sends).toHaveLength(1);
});

it('an evicted send records uncertainty before stopping the page and never resends', async () => {
  const { store, remote, key, own } = await setup();
  const eviction = new SessionEvictedError(2);
  const observed = vi.fn(() => {
    const states = Object.values(own[id(4)].messages) as unknown as {
      state: string;
      reason: string;
    }[];
    expect(states.at(-1)?.state).toBe('uncertain');
    expect(states.at(-1)?.reason).toBe('REMOTE_SESSION_EVICTED');
  });
  const controller = new AskController({ store, remote, key, selection, sessionEnded: observed });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  remote.send = async (input) => {
    remote.sends.push(input);
    throw eviction;
  };
  expect((await controller.send(frozen)).state).toBe('uncertain');
  expect(observed).toHaveBeenCalledExactlyOnceWith(eviction);
  expect(remote.sends).toHaveLength(1);
  await controller.observe(new AbortController().signal);
  expect(remote.sends).toHaveLength(1);
});

it('SDK class and code identify session faults; error-shaped objects never cause replacement', async () => {
  class ClientError extends Error {
    constructor(readonly code: string) {
      super(code);
    }
  }
  class RefusalError extends Error {
    constructor(
      readonly code: string,
      readonly limit?: number,
      readonly settingsUrl?: string,
    ) {
      super(code);
    }
  }
  let fault: unknown;
  let refusal = false;
  const open = () =>
    createRemoteClient(
      new URL('http://example.test/x/colab/'),
      {
        ClientError,
        RefusalError,
        operations: () => ({
          listAgents: async () => {
            throw fault;
          },
          send: async ({ operationId }) => {
            if (refusal) return { state: 'refused', operationId, reason: 'REMOTE_SESSION_ENDED' };
            throw fault;
          },
          operation: async () => {
            throw fault;
          },
          result: async () => {
            throw fault;
          },
        }),
      },
      { sessionId: id(7), serverTimeMs: Date.now(), grantRevision: 1, expiresAtMs: null },
    );
  let adapter = await open();
  for (const [error, reason] of [
    [new ClientError('sequence_unavailable'), 'REMOTE_SEQUENCE_UNAVAILABLE'],
    [new RefusalError('REMOTE_SESSION_ENDED'), 'REMOTE_SESSION_ENDED'],
  ] as const) {
    fault = error;
    expect(await adapter.send({ operationId: id(9), agentId: id(6), message: 'exact' })).toEqual({
      state: 'uncertain',
      operationId: id(9),
      reason,
    });
    await expect(adapter.result(`req_${id(8)}`)).rejects.toBeInstanceOf(SessionEndedError);
    await expect(adapter.listAgents()).rejects.toBeInstanceOf(SessionEndedError);
  }
  for (const code of [
    'REMOTE_INPUT_TOO_LARGE',
    'REMOTE_STATE_UNAVAILABLE',
    'REMOTE_CORE_UNAVAILABLE',
  ]) {
    fault = new RefusalError(code);
    expect(
      (await adapter.send({ operationId: id(9), agentId: id(6), message: 'exact' })).state,
    ).toBe('uncertain');
    await expect(adapter.result(`req_${id(8)}`)).rejects.toBeInstanceOf(ReadRefusedError);
  }
  fault = new RefusalError('REMOTE_SESSION_EVICTED', 8, 'https://example.test/remote/settings');
  await expect(adapter.listAgents()).rejects.toMatchObject({
    limit: 8,
    settingsUrl: 'https://example.test/remote/settings',
  });
  await expect(adapter.result(`req_${id(8)}`)).rejects.toBeInstanceOf(SessionEvictedError);
  await expect(
    adapter.send({ operationId: id(9), agentId: id(6), message: 'exact' }),
  ).rejects.toBeInstanceOf(SessionEvictedError);
  // An evicted adapter keeps its verified terminal cause. Error-shaped negative
  // controls use a distinct Session/client, rather than reviving that channel.
  adapter = await open();
  fault = { code: 'sequence_unavailable' };
  expect((await adapter.operation(id(9))).state).toBe('uncertain');
  expect(((await adapter.operation(id(9))) as { reason?: string }).reason).toBeUndefined();
  await expect(adapter.result(`req_${id(8)}`)).rejects.toBe(fault);
  refusal = true;
  expect(await adapter.send({ operationId: id(9), agentId: id(6), message: 'exact' })).toEqual({
    state: 'refused',
    operationId: id(9),
    reason: 'REMOTE_SESSION_ENDED',
  });
});

it('failed own publication reserves the operation and a later adoption cannot dispatch', async () => {
  let fail = true;
  const { controller, remote, store, key } = await setup(() => {
    if (fail) throw new Error('disk full');
  });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await expect(controller.send(frozen)).rejects.toThrow('disk full');
  expect(remote.sends).toEqual([]);
  fail = false;
  const reloaded = new AskController({ store, remote, key, selection });
  expect((await reloaded.send(frozen)).state).toBe('uncertain');
  expect(remote.sends).toEqual([]);
});

it('expiry during durable publication refuses before the Remote effect', async () => {
  let expiry = 0;
  const { controller, remote } = await setup((root) => {
    if (root === 'messages') vi.spyOn(Date, 'now').mockReturnValue(expiry);
  });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  expiry = frozen.expiresAt;
  try {
    expect((await controller.send(frozen)).state).toBe('expired');
  } finally {
    vi.restoreAllMocks();
  }
  expect(remote.sends).toEqual([]);
});

it('mis-correlated effects stay uncertain; held reads do not grow the ledger or dispatch again', async () => {
  for (const mode of ['wrong_id', 'held'] as const) {
    const { controller, remote, own } = await setup();
    remote.mode = mode;
    await controller.destinations();
    const frozen = controller.prepare(destination());
    expect((await controller.send(frozen)).state).toBe(mode === 'held' ? 'held' : 'uncertain');
    if (mode === 'held') {
      remote.operation = async (operationId) => ({ state: 'held', operationId });
      const before = structuredClone(own);
      await controller.recover(frozen.view.operationId);
      await controller.recover(frozen.view.operationId);
      expect(own).toEqual(before);
    }
    expect(remote.sends).toHaveLength(1);
  }
});

it('interrupted sends become uncertain, then refused reads preserve that record and later reads can recover', async () => {
  for (const state of ['dispatching', 'uncertain'] as const) {
    const { store, remote, key, own } = await setup();
    const frozen = FrozenAsk.capture(selection(), destination());
    await store.adopt(await frozen.signed(key), frozen.view);
    await store.state(frozen.view.operationId, state);
    const controller = new AskController({ store, remote, key, selection });
    const before = structuredClone(own);
    remote.operation = async (operationId) => ({
      state: 'refused',
      operationId,
      reason: 'REMOTE_STATE_UNAVAILABLE',
    });
    await expect(controller.recover(frozen.view.operationId)).rejects.toBeInstanceOf(
      ReadRefusedError,
    );
    if (state === 'uncertain') expect(own).toEqual(before);
    else {
      expect((await store.view(frozen.view.operationId)).state).toBe('uncertain');
      expect((await store.view(frozen.view.operationId)).reason).toBe('OBSERVATION_INTERRUPTED');
    }
    const interrupted = structuredClone(own);
    await expect(controller.recover(frozen.view.operationId)).rejects.toBeInstanceOf(
      ReadRefusedError,
    );
    expect(own).toEqual(interrupted);
    remote.operation = async (operationId) => ({
      state: 'accepted',
      operationId,
      requestId: `req_${id(8)}`,
    });
    expect((await controller.recover(frozen.view.operationId)).reply?.body).toBe('');
    expect(remote.sends).toEqual([]);
  }
});

it('transient result refusals preserve accepted state and allow the next read to publish a final', async () => {
  const { controller, remote, own } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  const before = structuredClone(own);
  remote.result = async () => {
    throw new ReadRefusedError('REMOTE_CORE_UNAVAILABLE');
  };
  await expect(controller.recover(frozen.view.operationId)).rejects.toBeInstanceOf(
    ReadRefusedError,
  );
  expect(own).toEqual(before);
  remote.result = async (requestId) => ({ state: 'replied', requestId, message: '' });
  expect((await controller.recover(frozen.view.operationId)).reply?.body).toBe('');
  expect(remote.sends).toHaveLength(1);
});

it('a verified pre-admission Session refusal stays refused before reconnect notification and cannot resend', async () => {
  const { store, remote, key } = await setup();
  const notified = vi.fn();
  const controller = new AskController({ store, remote, key, selection, sessionEnded: notified });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  remote.send = async (input) => {
    remote.sends.push(input);
    return { state: 'refused', operationId: input.operationId, reason: 'REMOTE_SESSION_ENDED' };
  };
  const refused = await controller.send(frozen);
  expect(refused.state).toBe('refused');
  expect(refused.reason).toBe('REMOTE_SESSION_ENDED');
  expect(notified).toHaveBeenCalledOnce();
  expect((await store.view(frozen.view.operationId)).state).toBe('refused');
  await controller.send(frozen);
  const next = new AskController({ store, remote, key, selection });
  expect((await next.recover(frozen.view.operationId)).state).toBe('refused');
  expect(remote.sends).toHaveLength(1);
});

it('display labels remain bounded publisher claims outside the signed input and routing', async () => {
  const { controller, own } = await setup();
  await controller.destinations();
  const frozen = controller.prepare(destination());
  const sent = await controller.send(frozen);
  expect(sent.agentName).toBe('Deterministic agent');
  expect(sent.deviceName).toBe('Fixture browser');
  const changed = structuredClone(own);
  const intent = changed[id(4)].intents[sent.intent.operationId] as {
    agentName: string;
    deviceName: string;
  };
  intent.agentName = '😀'.repeat(32);
  intent.deviceName = 'Another label';
  const views = await readAskViews(changed, { space: selection().space, page: id(1) }, () =>
    hex(vector.publicKey),
  );
  expect(views[0].signed).toEqual(sent.signed);
  expect(views[0].intent.agent).toBe(sent.intent.agent);
  expect(views[0].agentName).toBe(intent.agentName);
  intent.agentName += 'x';
  expect(
    await readAskViews(changed, { space: selection().space, page: id(1) }, () =>
      hex(vector.publicKey),
    ),
  ).toEqual([]);
  expect(() =>
    FrozenAsk.capture(selection(), { ...destination(), deviceName: '😀'.repeat(33) }),
  ).toThrow();
});

it.each(['send', 'operation'] as const)(
  'SDK returned eviction from %s retains metadata before later ended-channel reads',
  async (method) => {
    class RefusalError extends Error {
      constructor(readonly code: string) {
        super(code);
      }
    }
    const sdk = {
      RefusalError,
      operations: () => ({
        listAgents: vi.fn(async () => {
          throw new RefusalError('REMOTE_SESSION_ENDED');
        }),
        send: vi.fn(async ({ operationId }: { operationId: string }) => ({
          state: 'refused' as const,
          operationId,
          reason: 'REMOTE_SESSION_EVICTED',
          limit: 8,
          settingsUrl: 'https://example.test/remote/settings',
        })),
        operation: vi.fn(async (operationId: string) => ({
          state: 'refused' as const,
          operationId,
          reason: 'REMOTE_SESSION_EVICTED',
          limit: 8,
          settingsUrl: 'https://example.test/remote/settings',
        })),
        result: vi.fn(async () => ({ state: 'pending' as const })),
      }),
    };
    const adapter = await createRemoteClient(new URL('https://example.test/x/colab/'), sdk, {
      sessionId: id(7),
      serverTimeMs: Date.now(),
      grantRevision: 1,
      expiresAtMs: null,
    });
    const value =
      method === 'send'
        ? await adapter.send({ operationId: id(9), agentId: id(6), message: 'exact' })
        : await adapter.operation(id(9));
    expect(value).toEqual({
      state: 'refused',
      operationId: id(9),
      reason: 'REMOTE_SESSION_EVICTED',
      limit: 8,
      settingsUrl: 'https://example.test/remote/settings',
    });
    await expect(adapter.listAgents()).rejects.toMatchObject({
      limit: 8,
      settingsUrl: 'https://example.test/remote/settings',
    });
  },
);

it('a returned pre-effect send eviction persists refused before notifying the page and never resends', async () => {
  const { store, remote, key } = await setup();
  const ended = vi.fn();
  const controller = new AskController({ store, remote, key, selection, sessionEnded: ended });
  await controller.destinations();
  const frozen = controller.prepare(destination());
  remote.send = async (input) => {
    remote.sends.push(input);
    return {
      state: 'refused',
      operationId: input.operationId,
      reason: 'REMOTE_SESSION_EVICTED',
      limit: 2,
      settingsUrl: 'https://example.test/remote/settings',
    };
  };
  const result = await controller.send(frozen);
  expect(result).toMatchObject({ state: 'refused', reason: 'REMOTE_SESSION_EVICTED' });
  expect((await store.view(frozen.view.operationId)).state).toBe('refused');
  expect(ended).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      limit: 2,
      settingsUrl: 'https://example.test/remote/settings',
    }),
  );
  await controller.observe(new AbortController().signal);
  expect(() => controller.prepare(destination())).toThrow();
  expect(remote.sends).toHaveLength(1);
  expect(remote.reads).toEqual([]);
});

it('a returned operation-read eviction preserves the held ledger and stops reads without another dispatch', async () => {
  const { store, remote, key, own } = await setup();
  const ended = vi.fn();
  const controller = new AskController({ store, remote, key, selection, sessionEnded: ended });
  remote.mode = 'held';
  await controller.destinations();
  const frozen = controller.prepare(destination());
  await controller.send(frozen);
  const before = structuredClone(own);
  remote.operation = async (operationId) => {
    remote.reads.push(operationId);
    return { state: 'refused', operationId, reason: 'REMOTE_SESSION_EVICTED', limit: 8 };
  };
  await expect(controller.recover(frozen.view.operationId)).rejects.toMatchObject({ limit: 8 });
  expect(ended).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ limit: 8 }));
  expect(own).toEqual(before);
  await controller.observe(new AbortController().signal);
  expect(remote.reads).toEqual([frozen.view.operationId]);
  expect(remote.sends).toHaveLength(1);
});

it.each(['send', 'operation'] as const)(
  'an already pending ENDED probe cannot overwrite the returned %s eviction',
  async (method) => {
    class RefusalError extends Error {
      constructor(readonly code: string) {
        super(code);
      }
    }
    let finish!: (error: Error) => void;
    const started = vi.fn();
    const ops = {
      listAgents: () =>
        new Promise<never>((_, reject) => {
          finish = reject;
          started();
        }),
      send: async ({ operationId }: { operationId: string }) => ({
        state: 'refused' as const,
        operationId,
        reason: 'REMOTE_SESSION_EVICTED',
        limit: 2,
      }),
      operation: async (operationId: string) => ({
        state: 'refused' as const,
        operationId,
        reason: 'REMOTE_SESSION_EVICTED',
        limit: 2,
      }),
      result: async () => ({ state: 'pending' as const }),
    };
    const adapter = await createRemoteClient(
      new URL('https://example.test/colab/'),
      { RefusalError, operations: () => ops },
      { sessionId: id(7), serverTimeMs: Date.now(), grantRevision: 1, expiresAtMs: null },
    );
    const probe = adapter.listAgents();
    const observed = expect(probe).rejects.toMatchObject({ limit: 2 });
    expect(started).toHaveBeenCalledOnce();
    if (method === 'send')
      await adapter.send({ operationId: id(9), agentId: id(6), message: 'exact' });
    else await adapter.operation(id(9));
    finish(new RefusalError('REMOTE_SESSION_ENDED'));
    await observed;
  },
);

it.each(['read', 'publish'])('a failed %s recovers without redispatch', async (failure) => {
  let unavailable = true;
  const { store, remote, key } = await setup((root, record) => {
    if (
      failure === 'publish' &&
      root === 'replies' &&
      record === first.view.operationId &&
      unavailable
    )
      throw new Error('Transient publication failure');
  });
  const health: boolean[] = [];
  let firstCycle!: () => void;
  const failedCycle = new Promise<void>((resolve) => {
    firstCycle = resolve;
  });
  const controller = new AskController({
    store,
    remote,
    key,
    selection,
    observationUnavailable: (unavailable) => {
      health.push(unavailable);
      if (unavailable) firstCycle();
    },
  });
  const send = remote.send.bind(remote);
  remote.send = async (input) => {
    const state = await send(input);
    return state.state === 'accepted' ? { ...state, requestId: `req_${input.operationId}` } : state;
  };
  await controller.destinations();
  const first = controller.prepare(destination());
  const second = controller.prepare(destination());
  const accepted = await controller.send(first);
  await controller.send(second);
  const before = await store.view(first.view.operationId);
  const result = vi.fn(async (requestId: string) => {
    if (failure === 'read' && requestId === accepted.requestId && unavailable)
      throw new Error('Transient read failure');
    return {
      state: 'replied' as const,
      requestId,
      message: requestId === accepted.requestId ? 'Exact recovered reply' : '',
    };
  });
  remote.result = result;
  const stop = new AbortController();
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  try {
    const observing = controller.observe(stop.signal);
    await failedCycle;
    // The directory can offer the same recipient while the page warns about the first ask (#8094).
    const directory = await controller.destinations();
    expect(directory.machines[0]!.agents).toMatchObject([{ id: destination().agent }]);
    expect(health).toEqual([true]);
    expect(await store.view(first.view.operationId)).toEqual(before);
    expect((await store.view(second.view.operationId)).reply?.body).toBe('');
    unavailable = false;
    await vi.advanceTimersByTimeAsync(2000);
    await observing;
    expect(health).toEqual([true, false]);
    expect((await store.view(first.view.operationId)).reply).toMatchObject({
      requestId: accepted.requestId,
      body: 'Exact recovered reply',
    });
    expect(
      result.mock.calls.filter(([requestId]) => requestId === accepted.requestId),
    ).toHaveLength(2);
    expect(remote.sends).toHaveLength(2);
    stop.abort();
    await controller.observe(stop.signal);
    expect(health).toEqual([true, false]);
  } finally {
    stop.abort();
    vi.useRealTimers();
  }
});

it('Ask again keeps the old refusal and original message, dispatching only its recipient with a fresh operation', async () => {
  const f = await setup();
  await f.controller.destinations();
  const original = f.controller.prepare(destination());
  const send = f.remote.send.bind(f.remote);
  let first = true;
  f.remote.send = async (input) => {
    if (first) {
      first = false;
      f.remote.sends.push(input);
      return { state: 'refused', operationId: input.operationId, reason: 'REMOTE_RATE_LIMITED' };
    }
    return send(input);
  };
  const refused = await f.controller.send(original);
  const oldIntent = structuredClone(f.own[id(4)].intents[original.view.operationId]);
  const oldState = structuredClone(f.own[id(4)].messages[`${original.view.operationId}:2`]);
  const sibling = FrozenAsk.capture(selection(), { ...destination(), agent: id(9) });
  await f.controller.send(sibling);
  const retry = f.controller.prepare(destination());
  const accepted = await f.controller.send(retry, refused.intent.operationId);
  expect(accepted.intent).toMatchObject({
    thread: refused.intent.thread,
    messageIds: refused.intent.messageIds,
    machine: refused.intent.machine,
    agent: refused.intent.agent,
  });
  expect(accepted.intent.operationId).not.toBe(refused.intent.operationId);
  expect(f.remote.sends.map((value) => value.agentId)).toEqual([id(6), id(9), id(6)]);
  expect(f.own[id(4)].intents[original.view.operationId]).toEqual(oldIntent);
  expect(f.own[id(4)].messages[`${original.view.operationId}:2`]).toEqual(oldState);
  expect((await f.store.view(original.view.operationId)).state).toBe('refused');
  const reloaded = new AskController({ ...f, selection });
  const third = FrozenAsk.capture(selection(), destination());
  await expect(reloaded.send(third, original.view.operationId)).rejects.toThrow();
  expect(f.remote.sends).toHaveLength(3);
  expect(f.own[id(4)].intents[third.view.operationId]).toBeUndefined();
});

it('the recipient lock checks the own store before adopting either of two fresh retry IDs', async () => {
  const f = await setup();
  const original = FrozenAsk.capture(selection(), destination());
  await f.store.adopt(await original.signed(f.key), original.view);
  await f.store.state(original.view.operationId, 'refused', null, 'REMOTE_CORE_UNAVAILABLE');
  const secondStore = new AskRecordStore({
    ...f.store.scope,
    publicKey: hex(vector.publicKey),
    readOwn: () => f.own,
    publish: async (root, key, value) => {
      f.own[id(4)][root][key] = structuredClone(value);
    },
  });
  const second = new AskController({ store: secondStore, remote: f.remote, key: f.key, selection });
  const one = FrozenAsk.capture(selection(), destination());
  const two = FrozenAsk.capture(selection(), destination());
  const results = await Promise.allSettled([
    f.controller.send(one, original.view.operationId),
    second.send(two, original.view.operationId),
  ]);
  expect(results.filter((result) => result.status === 'fulfilled')).toHaveLength(1);
  expect(results.filter((result) => result.status === 'rejected')).toHaveLength(1);
  expect(f.remote.sends).toHaveLength(1);
  expect(await f.store.views()).toHaveLength(2);
});

it('every reviewed terminal Send refusal qualifies; unknown, replied and request-bearing refusals do not', () => {
  for (const reason of REMOTE_REFUSAL_CODES)
    expect(provablyUnsent({ state: 'refused', requestId: null, reason, reply: null })).toBe(true);
  for (const value of [
    { state: 'uncertain', requestId: null, reason: 'REMOTE_STATE_UNAVAILABLE' },
    { state: 'refused', requestId: null, reason: 'REMOTE_REFUSED' },
    { state: 'refused', requestId: `req_${id(8)}`, reason: 'REMOTE_RATE_LIMITED' },
    { state: 'refused', requestId: null, reason: 'REMOTE_RATE_LIMITED', reply: '' },
    { state: 'refused', reason: 'REMOTE_RATE_LIMITED' },
  ])
    expect(provablyUnsent(value)).toBe(false);
});

for (const state of [
  'dispatching',
  'held',
  'accepted',
  'uncertain',
  'failed',
  'expired',
  'cancelled',
  'abandoned',
] as const)
  it(`an own ${state} attempt blocks Ask again before another adoption`, async () => {
    const f = await setup();
    const original = FrozenAsk.capture(selection(), destination());
    await f.store.adopt(await original.signed(f.key), original.view);
    await f.store.state(
      original.view.operationId,
      state,
      state === 'accepted' ? `req_${id(8)}` : null,
    );
    const retry = FrozenAsk.capture(selection(), destination());
    await expect(f.store.adopt(await retry.signed(f.key), retry.view, null)).rejects.toThrow();
    expect(f.own[id(4)].intents[retry.view.operationId]).toBeUndefined();
    expect(f.remote.sends).toHaveLength(0);
  });

it('retryOf must belong to the original message and exact recipient in the own store', async () => {
  const f = await setup();
  const original = FrozenAsk.capture(selection(), destination());
  await f.store.adopt(await original.signed(f.key), original.view);
  await f.store.state(original.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  for (const [input, target] of [
    [{ ...selection(), thread: id(77) }, destination()],
    [{ ...selection(), messageIds: [id(77)] }, destination()],
    [selection(), { ...destination(), agent: id(77) }],
    [selection(), { ...destination(), machine: id(77) }],
  ] as const) {
    const retry = FrozenAsk.capture(input, target);
    await expect(
      f.store.adopt(await retry.signed(f.key), retry.view, original.view.operationId),
    ).rejects.toThrow();
    expect(f.own[id(4)].intents[retry.view.operationId]).toBeUndefined();
  }
  expect(f.remote.sends).toHaveLength(0);
});

it('a durable pair marker blocks replacements from a delayed same-device tab projection', async () => {
  const f = await setup();
  const old = FrozenAsk.capture(selection(), destination());
  await f.store.adopt(await old.signed(f.key), old.view);
  await f.store.state(old.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  const tabs = [structuredClone(f.own), structuredClone(f.own)];
  const controllers = tabs.map((own) => {
    const store = new AskRecordStore({
      space: selection().space,
      page: id(1),
      deviceId: id(4),
      publicKey: hex(vector.publicKey),
      readOwn: () => own,
      // Each tab waits for its own append, as Writer.submitOwnRecords does; another
      // tab's earlier broadcast can still be delayed before its verified fold.
      publish: async (root, key, value) => {
        f.own[id(4)][root][key] = structuredClone(value);
        own[id(4)][root][key] = structuredClone(value);
      },
    });
    return new AskController({ store, remote: f.remote, key: f.key, selection });
  });
  await Promise.all(controllers.map((controller) => controller.destinations()));
  await Promise.allSettled(
    controllers.map((controller) =>
      controller.send(controller.prepare(destination()), old.view.operationId),
    ),
  );
  expect(f.remote.sends).toHaveLength(1);
});

it('a missing admitted replacement blocks after reload; only its later typed refusal permits replacement', async () => {
  const f = await setup();
  const original = FrozenAsk.capture(selection(), destination());
  await f.store.adopt(await original.signed(f.key), original.view);
  await f.store.state(original.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  const interrupted = FrozenAsk.capture(selection(), destination());
  const marker = `ask-recipient:${selection().space}:${id(1)}:${id(4)}:${selection().thread}:${selection().messageIds[0]}:${destination().machine}:${destination().agent}`;
  draft.set(marker, interrupted.view.operationId);
  const blocked = FrozenAsk.capture(selection(), destination());
  await expect(
    f.store.adopt(await blocked.signed(f.key), blocked.view, original.view.operationId),
  ).rejects.toThrow();
  expect(draft.get(marker)).toBe(interrupted.view.operationId);
  await f.store.adopt(await interrupted.signed(f.key), interrupted.view);
  await f.store.state(interrupted.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  const next = FrozenAsk.capture(selection(), destination());
  await expect(
    f.store.adopt(await next.signed(f.key), next.view, interrupted.view.operationId),
  ).resolves.toBe('created');
  expect(draft.get(marker)).toBe(next.view.operationId);
  expect([...draft.keys()].filter((key) => key.startsWith('ask-recipient:'))).toEqual([marker]);
});

it('pair marker read, write and release errors fail closed; release never clears another operation', async () => {
  for (const failure of ['read', 'write'] as const) {
    const f = await setup();
    const retry = FrozenAsk.capture(selection(), destination());
    storageFailure = failure;
    await expect(f.controller.send(retry, null)).rejects.toThrow('Storage unavailable');
    expect(f.remote.sends).toHaveLength(0);
    expect(f.own[id(4)].intents).toEqual({});
  }
  const f = await setup();
  const retry = FrozenAsk.capture(selection(), destination());
  const view = { ...retry.view, thread: selection().thread, messageIds: selection().messageIds };
  const marker = `ask-recipient:${selection().space}:${id(1)}:${id(4)}:${selection().thread}:${selection().messageIds[0]}:${destination().machine}:${destination().agent}`;
  draft.set(marker, retry.view.operationId);
  await f.store.releaseRetry({ ...view, operationId: id(91) });
  expect(draft.get(marker)).toBe(retry.view.operationId);
  storageFailure = 'delete';
  await expect(f.store.releaseRetry(view)).rejects.toThrow('Storage unavailable');
  expect(draft.get(marker)).toBe(retry.view.operationId);
  storageFailure = undefined;
  await f.store.releaseRetry(view);
  expect(draft.has(marker)).toBe(false);
  expect(f.remote.sends).toHaveLength(0);
});

it('an older multi-message intent cannot select one original comment for replacement', async () => {
  const f = await setup();
  const old = FrozenAsk.capture({ ...selection(), messageIds: [id(3), id(7)] }, destination());
  await f.store.adopt(await old.signed(f.key), old.view);
  await f.store.state(old.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  const retry = FrozenAsk.capture(selection(), destination());
  await expect(
    f.store.adopt(await retry.signed(f.key), retry.view, old.view.operationId),
  ).rejects.toThrow();
  expect(f.remote.sends).toHaveLength(0);
  expect(f.own[id(4)].intents[retry.view.operationId]).toBeUndefined();
});

const batch = () => ({ ...selection(), messageIds: [id(3), id(7)] });
const pairMarker = (messageIds: readonly string[]) =>
  `ask-recipient:${selection().space}:${id(1)}:${id(4)}:${selection().thread}:${messageIds.join(':')}:${destination().machine}:${destination().agent}`;

it('a refused batch Ask is retried as the same batch: the same sorted message IDs, one reservation', async () => {
  const f = await setup();
  const original = FrozenAsk.capture(batch(), destination());
  await f.store.adopt(await original.signed(f.key), original.view);
  await f.store.state(original.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  const retry = FrozenAsk.capture(batch(), destination());
  await expect(
    f.store.adopt(await retry.signed(f.key), retry.view, original.view.operationId),
  ).resolves.toBe('created');
  // The reservation is keyed by the whole set; a single-comment key is not involved.
  expect(draft.get(pairMarker([id(3), id(7)]))).toBe(retry.view.operationId);
  expect([...draft.keys()].filter((key) => key.startsWith('ask-recipient:'))).toEqual([
    pairMarker([id(3), id(7)]),
  ]);
  // The replacement is itself unresolved, so another replacement of the original is refused.
  const again = FrozenAsk.capture(batch(), destination());
  await expect(
    f.store.adopt(await again.signed(f.key), again.view, original.view.operationId),
  ).rejects.toThrow();
  expect(f.own[id(4)].intents[again.view.operationId]).toBeUndefined();
});

it('a batch retry never splits, widens or reorders the original comments', async () => {
  const f = await setup();
  const original = FrozenAsk.capture(batch(), destination());
  await f.store.adopt(await original.signed(f.key), original.view);
  await f.store.state(original.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  for (const messageIds of [[id(3)], [id(7)], [id(3), id(7), id(9)], [id(3), id(8)]]) {
    const retry = FrozenAsk.capture({ ...selection(), messageIds }, destination());
    await expect(
      f.store.adopt(await retry.signed(f.key), retry.view, original.view.operationId),
    ).rejects.toThrow();
    expect(f.own[id(4)].intents[retry.view.operationId]).toBeUndefined();
  }
  // Message IDs are signed sorted and unique; an unsorted or repeated list is never captured.
  for (const messageIds of [
    [id(7), id(3)],
    [id(3), id(3)],
  ])
    expect(() => FrozenAsk.capture({ ...selection(), messageIds }, destination())).toThrow();
  expect(f.remote.sends).toHaveLength(0);
});

it('a single-answer reservation keeps the key it had before batches', async () => {
  const f = await setup();
  const original = FrozenAsk.capture(selection(), destination());
  await f.store.adopt(await original.signed(f.key), original.view);
  await f.store.state(original.view.operationId, 'refused', null, 'REMOTE_RATE_LIMITED');
  const retry = FrozenAsk.capture(selection(), destination());
  await f.store.adopt(await retry.signed(f.key), retry.view, original.view.operationId);
  expect(pairMarker([id(3)])).toBe(
    `ask-recipient:${selection().space}:${id(1)}:${id(4)}:${selection().thread}:${id(3)}:${destination().machine}:${destination().agent}`,
  );
  expect(draft.get(pairMarker([id(3)]))).toBe(retry.view.operationId);
});

it('releasing a batch retry clears only its own set reservation', async () => {
  const f = await setup();
  const retry = FrozenAsk.capture(batch(), destination());
  const view = { ...retry.view, thread: selection().thread, messageIds: batch().messageIds };
  draft.set(pairMarker([id(3), id(7)]), retry.view.operationId);
  draft.set(pairMarker([id(3)]), id(92));
  await f.store.releaseRetry({ ...view, operationId: id(91) });
  expect(draft.get(pairMarker([id(3), id(7)]))).toBe(retry.view.operationId);
  await f.store.releaseRetry(view);
  expect(draft.has(pairMarker([id(3), id(7)]))).toBe(false);
  expect(draft.get(pairMarker([id(3)]))).toBe(id(92));
});

/** Crypto completion uses real worker turns even while the observer clock is fake. */
async function observationSleep(alive = () => true) {
  for (let turn = 0; turn < 100; turn++) {
    if (!alive()) throw new Error('Observation clock disposed');
    if (vi.getTimerCount() === 1) return;
    await realWait(10);
  }
  throw new Error('Observer did not reach its single sleep');
}
describe('active Ask observation', () => {
  let close: (() => Promise<void>) | undefined;
  afterEach(async () => {
    const owned = close;
    close = undefined;
    await owned?.();
  });
  async function advanceObservation(clock: { active: boolean; sleepAt: number }, ms: number) {
    const target = performance.now() + ms;
    while (performance.now() < target) {
      await observationSleep(() => clock.active);
      const step = Math.min(clock.sleepAt, target) - performance.now();
      expect(step).toBeGreaterThan(0);
      await vi.advanceTimersByTimeAsync(step);
      await observationSleep(() => clock.active);
    }
    expect(performance.now()).toBe(target);
  }
  async function pendingObservation(
    extra: Partial<AskControllerOptions> = {},
    agents?: RemoteAgent[],
  ) {
    let published!: () => void;
    const replied = new Promise<void>((resolve) => {
      published = resolve;
    });
    const { store, remote, key } = await setup((root) => {
      if (root === 'replies') published();
    });
    const reads: number[] = [];
    const replies = new Set<string>();
    remote.result = async (requestId) => {
      reads.push(performance.now());
      return replies.has(requestId)
        ? { state: 'replied', requestId, message: 'Prompt final' }
        : { state: 'pending', requestId };
    };
    const send = remote.send.bind(remote);
    remote.send = async (input) => {
      const result = await send(input);
      return result.state === 'accepted'
        ? { ...result, requestId: `req_${input.operationId}` }
        : result;
    };
    if (agents) remote.listAgents = async () => agents;
    const controller = new AskController({ store, remote, key, selection, ...extra });
    await controller.destinations();
    vi.useFakeTimers({ toFake: ['Date', 'performance', 'setTimeout', 'clearTimeout'] });
    const clock = { active: true, sleepAt: 0 };
    const timeout = globalThis.setTimeout;
    const timers = vi
      .spyOn(globalThis, 'setTimeout')
      .mockImplementation((callback, delay, ...args) => {
        clock.sleepAt = performance.now() + Number(delay ?? 0);
        return timeout(callback, delay, ...args);
      });
    const stop = new AbortController();
    let observing: Promise<void> | undefined;
    let releaseRead = () => {};
    close = async () => {
      clock.active = false;
      stop.abort();
      releaseRead();
      try {
        await observing;
      } finally {
        timers.mockRestore();
        vi.useRealTimers();
      }
    };
    const first = controller.prepare(destination());
    const accepted = await controller.send(first);
    observing = controller.observe(stop.signal);
    await observationSleep(() => clock.active);
    return {
      store,
      remote,
      controller,
      reads,
      replies,
      first,
      accepted,
      stop,
      observing,
      replied,
      clock,
      releaseReadOnClose: (release: () => void) => {
        releaseRead = release;
      },
    };
  }
  it('spaces optional directory reads throughout two hours without consuming explicit Send admission reads', async () => {
    const inventoryReads: number[] = [];
    const activityRead = vi.fn(async () => {
      inventoryReads.push(performance.now());
      return {
        kind: 'unavailable' as const,
        phase: 'directory' as const,
        failure: 'unavailable' as const,
      };
    });
    const f = await pendingObservation({ activityRead });
    await advanceObservation(f.clock, ASK_OBSERVATION_MS - 1);
    expect(activityRead.mock.calls.length).toBeGreaterThan(12);
    expect(activityRead.mock.calls.length).toBeLessThanOrEqual(120);
    expect(inventoryReads.at(-1)).toBeGreaterThan(ASK_OBSERVATION_MS - 90_000);
    expect(
      inventoryReads.slice(1).every((at, index) => at - inventoryReads[index]! >= 60_000),
    ).toBe(true);
    const directory = vi.spyOn(f.remote, 'listAgents');
    await expect(f.controller.destinations()).resolves.toMatchObject({
      machines: expect.any(Array),
    });
    expect(directory).toHaveBeenCalledTimes(1);
    expect(f.remote.sends).toHaveLength(1);
    f.stop.abort();
    await f.observing;
    expect(vi.getTimerCount()).toBe(0);
  }, 15_000);
  it('keeps minute spacing across Send wakes and observer replacement without a lifetime cap', async () => {
    const inventoryReads: number[] = [];
    const activityRead = vi.fn(async () => {
      inventoryReads.push(performance.now());
      return {
        kind: 'unavailable' as const,
        phase: 'directory' as const,
        failure: 'unavailable' as const,
      };
    });
    const f = await pendingObservation({ activityRead });
    await advanceObservation(f.clock, 13 * 60_000);
    const before = activityRead.mock.calls.length;
    expect(before).toBeGreaterThan(12);
    const nextReadAt = inventoryReads.at(-1)! + 60_000;
    await f.controller.send(f.controller.prepare(destination()));
    await observationSleep();
    expect(activityRead).toHaveBeenCalledTimes(before);
    expect(f.remote.sends).toHaveLength(2);
    f.stop.abort();
    await f.observing;
    const replacement = new AbortController();
    const observing = f.controller.observe(replacement.signal);
    try {
      await observationSleep();
      await advanceObservation(f.clock, nextReadAt - performance.now() - 1);
      expect(activityRead).toHaveBeenCalledTimes(before);
      await advanceObservation(f.clock, 5_000);
      expect(activityRead).toHaveBeenCalledTimes(before + 1);
      expect(
        inventoryReads.slice(1).every((at, index) => at - inventoryReads[index]! >= 60_000),
      ).toBe(true);
    } finally {
      replacement.abort();
      await observing;
    }
    expect(vi.getTimerCount()).toBe(0);
  }, 15_000);
  it('shares minute-bounded inventory reads across Ask ticks and makes an aborted generation static', async () => {
    const activityRead = vi.fn(async () => ({
      kind: 'unavailable' as const,
      phase: 'directory' as const,
      failure: 'unavailable' as const,
    }));
    const activityObserved = vi.fn();
    const f = await pendingObservation({ activityRead, activityObserved });
    expect(activityRead).toHaveBeenCalledTimes(1);
    expect(activityObserved.mock.calls.at(-1)![0]).toMatchObject({
      active: true,
      intervalMs: 60_000,
      entries: [{ kind: 'unknown' }],
    });
    expect(f.controller.observe(f.stop.signal)).toBe(f.observing);
    await advanceObservation(f.clock, 59_000);
    expect(activityRead).toHaveBeenCalledTimes(1);
    await advanceObservation(f.clock, 4_000);
    expect(activityRead).toHaveBeenCalledTimes(2);
    f.stop.abort();
    await f.observing;
    expect(activityObserved.mock.calls.at(-1)![0].active).toBe(false);
    expect(f.remote.sends).toHaveLength(1);
    expect(vi.getTimerCount()).toBe(0);
  });
  it('discards an inventory read settling after the observer is aborted', async () => {
    let release!: () => void;
    let entered!: () => void;
    const reading = new Promise<void>((resolve) => {
      entered = resolve;
    });
    const blocked = new Promise<void>((resolve) => {
      release = resolve;
    });
    const activityRead = vi.fn(async () => ({
      kind: 'unavailable' as const,
      phase: 'directory' as const,
      failure: 'unavailable' as const,
    }));
    const activityObserved = vi.fn();
    const f = await pendingObservation({ activityRead, activityObserved });
    activityRead.mockImplementationOnce(async () => {
      entered();
      await blocked;
      return { kind: 'unavailable', phase: 'directory', failure: 'unavailable' };
    });
    f.releaseReadOnClose(release);
    await advanceObservation(f.clock, 59_000);
    await vi.advanceTimersByTimeAsync(4_000);
    await reading;
    expect(f.controller.observe(f.stop.signal)).toBe(f.observing);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(activityRead).toHaveBeenCalledTimes(2);
    const before = activityObserved.mock.calls.length;
    f.stop.abort();
    release();
    await f.observing;
    expect(activityObserved.mock.calls.slice(before).every(([value]) => !value.active)).toBe(true);
    expect(activityRead).toHaveBeenCalledTimes(2);
  });
  it('classifies an anchored turn using only owner clocks and stops at the original horizon', async () => {
    const remote = new RemoteDouble();
    const context = await remote.context();
    const activityObserved = vi.fn();
    const snapshot = {
      context,
      machines: [
        {
          id: context.machineId,
          name: 'Owner',
          online: 'online' as const,
          agents: [
            {
              id: id(6),
              name: 'Agent',
              activity: { state: 'working' as const, sinceMs: 1000 },
              observedAtMs: 2000,
            },
            {
              id: id(7),
              name: 'Another agent',
              activity: { state: 'working' as const, sinceMs: 500 },
              observedAtMs: 2000,
            },
            {
              id: id(8),
              name: 'Future clock',
              activity: { state: 'working' as const, sinceMs: 3000 },
              observedAtMs: 2000,
            },
            {
              id: id(9),
              name: 'Unknown phase time',
              activity: { state: 'working' as const, sinceMs: null },
              observedAtMs: 2000,
            },
            {
              id: id(10),
              name: 'Older owner',
              activity: { state: 'working' as const, sinceMs: 1000 },
            },
            { id: id(11), name: 'Missing activity' },
          ],
        },
      ],
    };
    const activityRead = vi.fn(async () => ({
      kind: 'ready' as const,
      checkedAt: Date.now(),
      snapshot,
    }));
    const f = await pendingObservation(
      {
        activityRead,
        activityObserved,
      },
      [{ id: id(6), name: 'Agent', observedAtMs: 1000 }],
    );
    expect(activityObserved.mock.calls.at(-1)![0].entries[0]).toMatchObject({
      kind: 'working',
      elapsedMs: 1000,
    });
    expect(activityObserved.mock.calls.at(-1)![0].agents).toEqual([
      {
        machine: context.machineId,
        machineName: 'Owner',
        agent: id(6),
        name: 'Agent',
        state: 'working',
      },
      {
        machine: context.machineId,
        machineName: 'Owner',
        agent: id(7),
        name: 'Another agent',
        state: 'working',
      },
      {
        machine: context.machineId,
        machineName: 'Owner',
        agent: id(8),
        name: 'Future clock',
        state: 'working',
      },
      {
        machine: context.machineId,
        machineName: 'Owner',
        agent: id(9),
        name: 'Unknown phase time',
        state: 'working',
      },
      {
        machine: context.machineId,
        machineName: 'Owner',
        agent: id(10),
        name: 'Older owner',
        state: 'working',
      },
      {
        machine: context.machineId,
        machineName: 'Owner',
        agent: id(11),
        name: 'Missing activity',
        state: 'unknown',
      },
    ]);
    expect(activityRead).toHaveBeenCalledTimes(1);
    vi.setSystemTime(Date.now() + ASK_OBSERVATION_MS);
    await vi.advanceTimersToNextTimerAsync();
    await f.observing;
    expect(activityObserved.mock.calls.at(-1)![0].active).toBe(false);
    expect(f.remote.sends).toHaveLength(1);
    expect(vi.getTimerCount()).toBe(0);
  });
  it('an accepted ask gets a prompt final at sixty seconds without extending its active window on reads', async () => {
    const f = await pendingObservation();
    try {
      await advanceObservation(f.clock, 60001);
      await observationSleep();
      f.replies.add(f.accepted.requestId!);
      await vi.advanceTimersByTimeAsync(3000);
      await Promise.race([f.replied, realWait(1000)]);
      expect((await f.store.view(f.first.view.operationId)).reply?.body).toBe('Prompt final');
      await f.observing;
      expect(f.reads.at(-1)).toBeLessThanOrEqual(63001);
      expect(f.remote.sends).toHaveLength(1);
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      f.stop.abort();
      await f.observing;
    }
  });
  it('idle observation resumes the ordinary backoff after ten minutes and stops at the original horizon', async () => {
    const f = await pendingObservation();
    try {
      await advanceObservation(f.clock, 63000);
      await observationSleep();
      expect(f.reads.slice(0, 5)).toEqual([0, 2000, 5000, 8000, 11000]);
      // Stepping waits on the actual scheduled sleep, rather than outrunning crypto.
      await advanceObservation(f.clock, 538000);
      expect(performance.now()).toBe(601000);
      const tail = f.reads.slice(-4);
      expect(tail).toEqual([590000, 593000, 596000, 599000]);
      await advanceObservation(f.clock, 29000);
      await observationSleep();
      expect(f.reads.at(-1)).toBe(602000);
      await vi.advanceTimersByTimeAsync(2000);
      await observationSleep();
      expect(f.reads.at(-1)).toBe(632000);
      // Advancing beyond two hours retires observation; reads never extend the horizon.
      vi.setSystemTime(Date.now() + ASK_OBSERVATION_MS);
      await vi.advanceTimersToNextTimerAsync();
      await f.observing;
      expect(f.remote.sends).toHaveLength(1);
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      f.stop.abort();
      await f.observing;
    }
  });
  it('a new accepted send wakes an older idle sleep without another dispatch', async () => {
    const f = await pendingObservation();
    try {
      // Age the first wait past the active window, then let it reach its idle sleep.
      await advanceObservation(f.clock, 601000);
      expect(performance.now()).toBe(601000);
      await observationSleep();
      await vi.advanceTimersByTimeAsync(1001);
      await observationSleep();
      const second = f.controller.prepare(destination());
      const accepted = await f.controller.send(second);
      f.replies.add(accepted.requestId!);
      expect(f.controller.observe(f.stop.signal)).toBe(f.observing);
      await vi.advanceTimersByTimeAsync(2000);
      await observationSleep();
      expect((await f.store.view(second.view.operationId)).reply?.body).toBe('Prompt final');
      expect(f.remote.sends).toHaveLength(2);
      f.stop.abort();
      await f.observing;
      expect(vi.getTimerCount()).toBe(0);
      const reads = f.reads.length;
      await vi.advanceTimersByTimeAsync(30000);
      expect(f.reads).toHaveLength(reads);
    } finally {
      f.stop.abort();
      await f.observing;
    }
  });

  it('an accepted send during a result read wakes before the old cycle can install a sleep', async () => {
    const f = await pendingObservation();
    let entered!: () => void;
    const reading = new Promise<void>((resolve) => {
      entered = resolve;
    });
    let finish!: () => void;
    const blocked = new Promise<void>((resolve) => {
      finish = resolve;
    });
    f.releaseReadOnClose(finish);
    const original = f.remote.result.bind(f.remote);
    let firstRead = true;
    f.remote.result = async (requestId) => {
      if (firstRead) {
        firstRead = false;
        entered();
        await blocked;
      }
      return original(requestId);
    };
    try {
      await vi.advanceTimersToNextTimerAsync();
      await reading;
      const second = f.controller.prepare(destination());
      const accepted = await f.controller.send(second);
      f.replies.add(accepted.requestId!);
      finish();
      await Promise.race([f.replied, realWait(1000)]);
      expect((await f.store.view(second.view.operationId)).reply?.body).toBe('Prompt final');
      expect(f.remote.sends).toHaveLength(2);
      f.stop.abort();
      await f.observing;
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      finish();
      f.stop.abort();
      await f.observing;
    }
  });
});

// Core's message state (#4317): a live observation of an accepted ask, read with its result and
// never written to the signed ledger (the remainder changes every second).
const batched = (remainingMs = 151_000) => ({
  state: 'batched' as const,
  reason: {
    code: 'held_to_save_usage',
    text: 'batched to save usage, sends when the agent finishes this turn',
  },
  latestMs: 1_700_000_150_000,
  remainingMs,
  canSendNow: true,
});
async function observedAsk() {
  const seen: [string, unknown][] = [];
  const parts = await setup(undefined, {
    messageStateObserved: (operationId, observed) => seen.push([operationId, observed]),
  });
  await parts.controller.destinations();
  const frozen = parts.controller.prepare(destination());
  await parts.controller.send(frozen);
  return { ...parts, seen, operationId: frozen.view.operationId };
}

it('an accepted ask reports the state Core gave with its result, and writes nothing to the ledger', async () => {
  const { controller, remote, own, seen, operationId } = await observedAsk();
  const before = structuredClone(own);
  remote.result = async (requestId) => ({
    state: 'pending',
    requestId,
    messageState: batched(),
  });
  await controller.recover(operationId);
  expect(seen).toEqual([[operationId, { ...batched(), receivedAt: expect.any(Number) }]]);
  expect(own).toEqual(before);
});

it('a read that shows nothing new reports nothing, and one that moved reports it', async () => {
  const { controller, remote, seen, operationId } = await observedAsk();
  let state: MessageState = batched();
  remote.result = async (requestId) => ({ state: 'pending', requestId, messageState: state });
  await controller.recover(operationId);
  await controller.recover(operationId);
  expect(seen).toHaveLength(1);
  // Core's remainder agrees with the page's own countdown within a couple of seconds: still nothing.
  state = batched(150_000);
  await controller.recover(operationId);
  expect(seen).toHaveLength(1);
  // The message moved on, or Core's clock disagrees by more than the page's: report it.
  state = {
    ...batched(),
    state: 'delivered',
    reason: { code: 'reached_the_agent', text: 'delivered' },
    latestMs: null,
    remainingMs: null,
    canSendNow: false,
  };
  await controller.recover(operationId);
  expect(seen).toHaveLength(2);
  expect(seen[1][1]).toMatchObject({ state: 'delivered', canSendNow: false });
});

it('takes the state away when the ask has its reply, the result is unavailable or the read fails', async () => {
  const { controller, remote, seen, operationId } = await observedAsk();
  const show = () => {
    remote.result = async (requestId) => ({ state: 'pending', requestId, messageState: batched() });
  };
  show();
  await controller.recover(operationId);
  remote.result = async (requestId) => ({ state: 'unavailable', requestId, reason: 'gone' });
  await controller.recover(operationId);
  expect(seen.at(-1)).toEqual([operationId, undefined]);
  expect(seen).toHaveLength(2);
  // A read that fails cannot vouch for what was shown.
  const failing = await observedAsk();
  failing.remote.result = async (requestId) => ({
    state: 'pending',
    requestId,
    messageState: batched(),
  });
  await failing.controller.recover(failing.operationId);
  failing.remote.result = async () => {
    throw new ReadRefusedError('REMOTE_CORE_UNAVAILABLE');
  };
  await expect(failing.controller.recover(failing.operationId)).rejects.toBeInstanceOf(
    ReadRefusedError,
  );
  expect(failing.seen.at(-1)).toEqual([failing.operationId, undefined]);
  // A reply ends it too.
  const replied = await observedAsk();
  replied.remote.result = async (requestId) => ({
    state: 'pending',
    requestId,
    messageState: batched(),
  });
  await replied.controller.recover(replied.operationId);
  replied.remote.result = async (requestId) => ({ state: 'replied', requestId, message: 'done' });
  await replied.controller.recover(replied.operationId);
  expect(replied.seen.at(-1)).toEqual([replied.operationId, undefined]);
});

it('takes a shown state away when a later pending read carries none', async () => {
  // The adapter has already dropped a field that did not parse, so the controller sees none.
  const { controller, remote, seen, operationId } = await observedAsk();
  remote.result = async (requestId) => ({ state: 'pending', requestId });
  await controller.recover(operationId);
  expect(seen).toEqual([]);
  remote.result = async (requestId) => ({ state: 'pending', requestId, messageState: batched() });
  await controller.recover(operationId);
  remote.result = async (requestId) => ({ state: 'pending', requestId });
  await controller.recover(operationId);
  expect(seen.map(([, observed]) => observed === undefined)).toEqual([false, true]);
});

it('stopping the observation takes every shown state away', async () => {
  const { controller, remote, seen, operationId } = await observedAsk();
  remote.result = async (requestId) => ({ state: 'pending', requestId, messageState: batched() });
  await controller.recover(operationId);
  const stop = new AbortController();
  const done = controller.observe(stop.signal);
  stop.abort();
  await done;
  expect(seen.at(-1)).toEqual([operationId, undefined]);
});

it('the SDK adapter parses the state a pending result carries and leaves any other result alone', async () => {
  const valid = batched();
  const results: Record<string, unknown> = {};
  const adapter = await createRemoteClient(
    new URL('http://example.test/x/colab/'),
    {
      operations: () => ({
        listAgents: async () => [],
        send: async () => ({ state: 'held' as const, operationId: id(9) }),
        operation: async () => ({ state: 'held' as const, operationId: id(9) }),
        result: async (requestId: string) => results[requestId] as never,
      }),
    },
    { sessionId: id(7), serverTimeMs: Date.now(), grantRevision: 1, expiresAtMs: null },
  );
  const a = `req_${id(8)}`;
  const b = `req_${id(10)}`;
  results[a] = { state: 'pending', requestId: a, messageState: valid };
  expect(await adapter.result(a)).toEqual({ state: 'pending', requestId: a, messageState: valid });
  // A pending result from a Remote that has no state, or one that does not parse, is a plain pending.
  results[a] = { state: 'pending', requestId: a };
  expect(await adapter.result(a)).toEqual({ state: 'pending', requestId: a });
  results[a] = { state: 'pending', requestId: a, messageState: { ...valid, state: 'queued' } };
  expect(await adapter.result(a)).toEqual({ state: 'pending', requestId: a });
  // After a reply or when unavailable there is no state, and nothing smuggled with it survives.
  results[b] = { state: 'replied', requestId: b, message: 'done', messageState: valid };
  expect(await adapter.result(b)).toEqual({ state: 'replied', requestId: b, message: 'done' });
  results[b] = { state: 'unavailable', requestId: b, reason: 'gone', messageState: valid };
  expect(await adapter.result(b)).toEqual({ state: 'unavailable', requestId: b, reason: 'gone' });
});

// Send now (#4136): one ask to Remote per press, never repeated by Colab, the line moving on from a
// read of Core's state and not from the reply alone. Nothing of it is written to the signed ledger.
const delivered = (): MessageState => ({
  state: 'delivered',
  reason: { code: 'reached_the_agent', text: 'delivered' },
  latestMs: null,
  remainingMs: null,
  canSendNow: false,
});
async function sendableAsk() {
  const parts = await observedAsk();
  let shown: MessageState = batched();
  const reads: string[] = [];
  parts.remote.result = async (requestId) => {
    reads.push(requestId);
    return { state: 'pending', requestId, messageState: shown };
  };
  await parts.controller.recover(parts.operationId);
  reads.length = 0;
  return { ...parts, reads, show: (state: MessageState) => (shown = state) };
}
const latest = (seen: [string, unknown][]) => seen.at(-1)![1] as Record<string, unknown>;

it('Send now asks Remote once however often it is pressed, shows it is sending, then reads the state again', async () => {
  const { controller, remote, seen, own, reads, show, operationId } = await sendableAsk();
  const before = structuredClone(own);
  let release!: (reply: SendNowReply) => void;
  remote.sendNowAnswer = () => new Promise((resolve) => (release = resolve));
  const first = controller.sendNow(operationId);
  const second = controller.sendNow(operationId);
  await vi.waitFor(() => expect(remote.sendNows).toHaveLength(1));
  expect(latest(seen)).toMatchObject({ state: 'batched', sendNow: { phase: 'sending' } });
  show(delivered());
  release({ state: 'sent', messageState: delivered() });
  expect(await first).toEqual(await second);
  expect(remote.sendNows).toEqual([`req_${id(8)}`]);
  // The line moved on from a read of Core's state, and the press is over.
  expect(reads).toEqual([`req_${id(8)}`]);
  expect(latest(seen)).toMatchObject({ state: 'delivered' });
  expect(latest(seen)).not.toHaveProperty('sendNow');
  expect(own).toEqual(before);
  // Core said it is delivered: nothing to send now, so no ask, however the page got here.
  await expect(controller.sendNow(operationId)).rejects.toThrow();
  expect(remote.sendNows).toHaveLength(1);
  // A press after the first has finished is a new ask, once Core says the message may be sent.
  show(batched());
  await controller.recover(operationId);
  remote.sendNowAnswer = async () => ({ state: 'already' });
  await controller.sendNow(operationId);
  expect(remote.sendNows).toHaveLength(2);
});

it('a send-now that did not type keeps the state and says why; one that may have typed asks for no second press', async () => {
  for (const [reply, outcome] of [
    [
      { state: 'refused', reason: 'SEND_NOW_UNREACHABLE' },
      { outcome: 'refused', reason: 'SEND_NOW_UNREACHABLE' },
    ],
    [{ state: 'unconfirmed', reason: 'DELIVERY_UNCERTAIN' }, { outcome: 'unconfirmed' }],
    [{ state: 'unavailable' }, { outcome: 'unavailable' }],
  ] as const) {
    const { controller, remote, seen, operationId } = await sendableAsk();
    remote.sendNowAnswer = async () => reply;
    await controller.sendNow(operationId);
    expect(latest(seen)).toMatchObject({
      state: 'batched',
      sendNow: { phase: 'outcome', ...outcome },
    });
    // Colab never asks again by itself, however often it reads the message.
    await controller.recover(operationId);
    await controller.recover(operationId);
    expect(remote.sendNows).toHaveLength(1);
    expect(latest(seen)).toMatchObject({ sendNow: { phase: 'outcome', ...outcome } });
  }
});

it('the sentence Core gave for a refusal reaches the page with its code', async () => {
  const { controller, remote, seen, operationId } = await sendableAsk();
  remote.sendNowAnswer = async () => ({
    state: 'refused',
    reason: 'SEND_NOW_UNREACHABLE',
    reasonText: 'Could not send now: the agent could not be reached',
  });
  await controller.sendNow(operationId);
  expect(latest(seen)).toMatchObject({
    sendNow: {
      phase: 'outcome',
      outcome: 'refused',
      reason: 'SEND_NOW_UNREACHABLE',
      reasonText: 'Could not send now: the agent could not be reached',
    },
  });
});

it('an outcome stays only while the message is in the state it was reported for', async () => {
  const { controller, remote, seen, show, operationId } = await sendableAsk();
  remote.sendNowAnswer = async () => ({ state: 'refused', reason: 'SEND_NOW_NOT_AVAILABLE' });
  await controller.sendNow(operationId);
  expect(latest(seen)).toHaveProperty('sendNow');
  show(delivered());
  await controller.recover(operationId);
  expect(latest(seen)).toMatchObject({ state: 'delivered' });
  expect(latest(seen)).not.toHaveProperty('sendNow');
});

it('a send-now for an ask that is not waiting on Core asks nobody', async () => {
  const { controller, remote, operationId } = await sendableAsk();
  await expect(controller.sendNow(id(77))).rejects.toThrow();
  remote.result = async (requestId) => ({ state: 'replied', requestId, message: 'done' });
  await controller.recover(operationId);
  await expect(controller.sendNow(operationId)).rejects.toThrow();
  expect(remote.sendNows).toEqual([]);
});

it('a send-now that throws ends the press and shows nothing it cannot vouch for', async () => {
  const { controller, remote, seen, operationId } = await sendableAsk();
  remote.sendNowAnswer = async () => {
    throw new SessionEndedError('REMOTE_SESSION_ENDED');
  };
  await expect(controller.sendNow(operationId)).rejects.toBeInstanceOf(SessionEndedError);
  expect(seen.at(-1)).toEqual([operationId, undefined]);
  expect(remote.sendNows).toHaveLength(1);
});

it('a send-now that fails for any other reason leaves the state as it was, not sending', async () => {
  const { controller, remote, seen, operationId } = await sendableAsk();
  remote.sendNowAnswer = async () => {
    throw new Error('Lost transport response with secret diagnostics');
  };
  await expect(controller.sendNow(operationId)).rejects.toThrow();
  expect(latest(seen)).toMatchObject({ state: 'batched' });
  expect(latest(seen)).not.toHaveProperty('sendNow');
  // The press is over: a later one is a new ask.
  remote.sendNowAnswer = async () => ({ state: 'refused', reason: 'SEND_NOW_CLOSED' });
  await controller.sendNow(operationId);
  expect(remote.sendNows).toHaveLength(2);
});

it('the SDK adapter answers a send-now with a verified reply, and a failure that may have reached Core is unconfirmed', async () => {
  class RefusalError extends Error {
    constructor(readonly code: string) {
      super(code);
    }
  }
  const calls: string[] = [];
  let answer: () => Promise<unknown> = async () => ({});
  const adapter = await createRemoteClient(
    new URL('http://example.test/x/colab/'),
    {
      RefusalError,
      operations: () => ({
        listAgents: async () => [],
        send: async () => ({ state: 'held' as const, operationId: id(9) }),
        operation: async () => ({ state: 'held' as const, operationId: id(9) }),
        result: async () => ({ state: 'pending' as const }),
        sendNow: async (requestId: string) => {
          calls.push(requestId);
          return answer() as never;
        },
      }),
    },
    { sessionId: id(7), serverTimeMs: Date.now(), grantRevision: 1, expiresAtMs: null },
  );
  const a = `req_${id(8)}`;
  for (const state of ['sent', 'already', 'refused', 'unconfirmed', 'unavailable'] as const) {
    answer = async () => ({ state, requestId: a });
    expect(await adapter.sendNow(a)).toEqual({ state });
  }
  // The reason is Core's code; anything that is not one is not shown.
  answer = async () => ({ state: 'refused', requestId: a, reason: 'SEND_NOW_UNREACHABLE' });
  expect(await adapter.sendNow(a)).toEqual({ state: 'refused', reason: 'SEND_NOW_UNREACHABLE' });
  answer = async () => ({ state: 'refused', requestId: a, reason: 'not a <b>code</b>' });
  expect(await adapter.sendNow(a)).toEqual({ state: 'refused' });
  // Core's own sentence for the code rides with it, as one plain line; any other value is not shown.
  const sentence = 'Could not send now: the agent could not be reached';
  answer = async () => ({
    state: 'refused',
    requestId: a,
    reason: 'SEND_NOW_UNREACHABLE',
    reasonText: sentence,
  });
  expect(await adapter.sendNow(a)).toEqual({
    state: 'refused',
    reason: 'SEND_NOW_UNREACHABLE',
    reasonText: sentence,
  });
  for (const reasonText of [
    '',
    'two\nlines',
    'x'.repeat(257),
    '火'.repeat(86),
    7,
    null,
    { text: sentence },
  ]) {
    answer = async () => ({
      state: 'refused',
      requestId: a,
      reason: 'SEND_NOW_UNREACHABLE',
      reasonText,
    });
    expect(await adapter.sendNow(a)).toEqual({ state: 'refused', reason: 'SEND_NOW_UNREACHABLE' });
  }
  // A sentence needs the code it is for.
  answer = async () => ({ state: 'refused', requestId: a, reasonText: sentence });
  expect(await adapter.sendNow(a)).toEqual({ state: 'refused' });
  // The state read back after it is parsed like any other, and dropped whole when it is not.
  answer = async () => ({ state: 'sent', requestId: a, messageState: delivered() });
  expect(await adapter.sendNow(a)).toEqual({ state: 'sent', messageState: delivered() });
  answer = async () => ({
    state: 'sent',
    requestId: a,
    messageState: { ...delivered(), state: 'queued' },
  });
  expect(await adapter.sendNow(a)).toEqual({ state: 'sent' });
  // A state it does not know may have typed: never "sent", never "refused".
  answer = async () => ({ state: 'a_new_state', requestId: a });
  expect(await adapter.sendNow(a)).toEqual({ state: 'unconfirmed' });
  // A call that failed on the way may have reached Core.
  answer = async () => {
    throw new Error('socket closed with secret diagnostics');
  };
  expect(await adapter.sendNow(a)).toEqual({ state: 'unconfirmed' });
  // A refusal Remote signed typed nothing.
  answer = async () => {
    throw new RefusalError('REMOTE_SCOPE_DENIED');
  };
  expect(await adapter.sendNow(a)).toEqual({ state: 'refused', reason: 'REMOTE_SCOPE_DENIED' });
  // The session itself ending is the session's to handle.
  answer = async () => {
    throw new RefusalError('REMOTE_SESSION_ENDED');
  };
  await expect(adapter.sendNow(a)).rejects.toBeInstanceOf(SessionEndedError);
  // One ask each: the adapter never repeats a call that failed.
  expect(calls).toHaveLength(22);
});
