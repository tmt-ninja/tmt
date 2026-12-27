import { afterEach, expect, it, vi } from 'vite-plus/test';
import type { Connection } from '../src/connection.js';
import type { Admission } from '../src/admission.js';
import type { OwnState } from '../src/fold-protocol.js';
import { DirectoryStore } from '../src/agent-directory.js';
import { decodeAsk } from '../src/ask-records.js';
import type { CommentContext } from '../src/thread-store.js';
import { LiveAsk, pageAsks, type LiveAskOptions } from '../src/live-ask.js';
import {
  ReadRefusedError,
  SessionEndedError,
  SessionEvictedError,
  sessionAgentList,
} from '../src/ask-remote.js';
import { destination, id, pageLink, RemoteDouble } from './ask-fixtures.js';
const records = new Map<string, unknown>();
vi.mock('../src/storage.js', () => ({
  deleteRecord: async (key: string) => {
    records.delete(key);
  },
  record: async (key: string, ...values: unknown[]) => {
    if (values.length) records.set(key, structuredClone(values[0]));
    else return records.get(key);
  },
}));
afterEach(() => {
  records.clear();
  vi.unstubAllGlobals();
});
async function fixture(
  commentContext?: (context: CommentContext) => {
    thread: string;
    messageIds: string[];
    quote: string;
    comment: string;
  },
  statusContext?: LiveAskOptions['statusContext'],
  publication?: (own: OwnState) => void,
  answerContext?: LiveAskOptions['answerContext'],
) {
  vi.stubGlobal('navigator', {
    locks: { request: async (_key: string, action: () => unknown) => action() },
  });
  const pair = (await crypto.subtle.generateKey('Ed25519', false, [
    'sign',
    'verify',
  ])) as CryptoKeyPair;
  const publicKey = new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey));
  const remote = new RemoteDouble();
  const sessionEnded = vi.fn();
  const own: OwnState = {};
  let active = true;
  let denied = false;
  let gate: Promise<void> | undefined;
  const admission = {
    space: 'a'.repeat(32),
    page: id(1),
    head: { revision: 1n },
    root: {},
    registration: { deviceId: id(4) },
    author(writer: string) {
      if (denied || writer !== id(4)) throw new Error('Denied');
      return publicKey;
    },
    validatePage() {
      if (denied) throw new Error('Denied');
    },
  } as unknown as Admission;
  const connection = {
    admission,
    get active() {
      return active;
    },
    async run<T>(action: () => Promise<T>) {
      return action();
    },
  } as unknown as Connection;
  const ask = new LiveAsk({
    space: admission.space,
    page: admission.page,
    sharing: 'private',
    deviceId: id(4),
    key: pair.privateKey,
    publicKey,
    remote,
    sessionEnded,
    own: () => own,
    commentContext,
    answerContext,
    statusContext,
    async publish(root, key, value) {
      own[id(4)] ??= { threads: {}, messages: {}, intents: {}, replies: {} };
      own[id(4)][root][key] = structuredClone(value);
      publication?.(own);
    },
    async connection() {
      if (gate) await gate;
      return connection;
    },
  });
  const input = {
    quote: 'Original quote',
    comment: 'Original question',
    title: 'Original page',
    url: pageLink(),
    destination: destination(),
  };
  return {
    ask,
    remote,
    sessionEnded,
    own,
    input,
    admission,
    publicKey,
    deny() {
      denied = true;
    },
    stop() {
      active = false;
    },
    gate(value: Promise<void>) {
      gate = value;
    },
  };
}

it('captures parent inputs before asynchronous admission and only explicit Send publishes/dispatches once', async () => {
  const f = await fixture();
  expect(f.remote.sends).toEqual([]);
  const destinations = await f.ask.destinations();
  f.input.destination = destinations[0];
  const selectedAgent = destinations[0].agent;
  let release!: () => void;
  f.gate(
    new Promise<void>((resolve) => {
      release = resolve;
    }),
  );
  const preparing = f.ask.prepare(f.input);
  f.input.quote = 'Changed quote';
  f.input.title = 'Changed title';
  f.input.destination.agent = id(99);
  release();
  const attempt = await preparing;
  expect(attempt.preview.view.deliveredMessage).toContain('[remote: ');
  expect(attempt.preview.view.message).toContain('Original quote');
  expect(attempt.preview.view.message).toContain('Original page');
  expect(attempt.preview.view.message).toContain(`Link: https://example.test/page/${id(1)}\n`);
  expect(f.remote.sends).toEqual([]);
  expect(f.own).toEqual({});
  const one = attempt.send(),
    two = attempt.send();
  expect(one).toBe(two);
  expect((await one).state).toBe('accepted');
  expect(f.remote.sends).toEqual([
    {
      operationId: attempt.preview.view.operationId,
      agentId: selectedAgent,
      message: attempt.preview.view.message,
    },
  ]);
  const views = await pageAsks(f.own, f.admission, () => f.publicKey);
  expect(views).toMatchObject([
    { writer: id(4), agent: selectedAgent, state: 'accepted', canTrack: true },
  ]);
  await attempt.send();
  expect(f.remote.sends).toHaveLength(1);
  f.ask.close();
});

it('re-check reads only the admitted owned operation and publishes an empty attributed final without sending again', async () => {
  const f = await fixture();
  f.input.destination = (await f.ask.destinations())[0];
  const attempt = await f.ask.prepare(f.input);
  await attempt.send();
  await f.ask.recheck(attempt.preview.view.operationId);
  expect(f.remote.sends).toHaveLength(1);
  expect(await pageAsks(f.own, f.admission, () => f.publicKey)).toMatchObject([
    { writer: id(4), agent: f.input.destination.agent, state: 'accepted', reply: '' },
  ]);
  await expect(f.ask.recheck(id(99))).rejects.toThrow('ASK_NOT_FOUND');
  expect(f.remote.sends).toHaveLength(1);
  f.deny();
  expect(await pageAsks(f.own, f.admission, () => f.publicKey)).toMatchObject([
    { reply: '', canTrack: false },
  ]);
  f.ask.close();
});

it('page denial, disconnected admission and closed bindings cannot start a send', async () => {
  for (const block of ['deny', 'stop', 'close'] as const) {
    const f = await fixture();
    f.input.destination = (await f.ask.destinations())[0];
    const attempt = await f.ask.prepare(f.input);
    if (block === 'close') f.ask.close();
    else f[block]();
    expect(await attempt.send()).toMatchObject({ state: 'failed', adopted: false });
    expect(f.remote.sends).toEqual([]);
    expect(f.own).toEqual({});
    await expect(f.ask.prepare(f.input)).rejects.toThrow();
    f.ask.close();
  }
});

it('a lost current grant context before adoption shows failed and leaves no intent or dispatch', async () => {
  const f = await fixture();
  f.input.destination = (await f.ask.destinations())[0];
  const attempt = await f.ask.prepare(f.input);
  f.remote.context = async () => {
    throw new Error('Stale grant');
  };
  expect(await attempt.send()).toMatchObject({ state: 'failed', adopted: false });
  expect(f.remote.sends).toEqual([]);
  expect(f.own).toEqual({});
  f.ask.close();
});

it('ambiguous publication with no visible intent cannot prove the recipient was not delivered', async () => {
  const f = await fixture(undefined, undefined, (own) => {
    delete own[id(4)];
    throw new Error('Publication acknowledgment lost');
  });
  f.input.destination = (await f.ask.destinations())[0];
  const attempt = await f.ask.prepare(f.input);
  expect(await attempt.send()).toEqual({ state: 'uncertain' });
  expect(f.remote.sends).toEqual([]);
  expect(f.own).toEqual({});
  await attempt.send();
  expect(f.remote.sends).toEqual([]);
  f.ask.close();
});

it('comment Ask freezes verified IDs and body rather than caller substitutes, without dispatch before Send', async () => {
  const context = {
    thread: { writer: id(8), id: id(9) },
    message: { writer: id(10), id: id(11) },
    threadRevision: '1',
    messageRevision: '1',
  };
  let current = true;
  const f = await fixture((selected) => {
    expect(selected).toEqual(context);
    if (!current) throw new Error('stale comment');
    return {
      thread: id(9),
      messageIds: [id(11)],
      quote: 'Verified quote',
      comment: 'Verified body',
    };
  });
  f.input.destination = (await f.ask.destinations())[0];
  const attempt = await f.ask.prepare({
    ...f.input,
    quote: 'substituted',
    comment: 'substituted',
    context,
  });
  expect(f.remote.sends).toHaveLength(0);
  expect(attempt.preview.view.message).toContain('Verified quote');
  expect(attempt.preview.view.message).toContain('Verified body');
  expect(attempt.preview.view.message).not.toContain('substituted');
  current = false;
  await expect(f.ask.prepare({ ...f.input, context })).rejects.toThrow('stale comment');
  await attempt.send();
  const record = Object.values(f.own[id(4)].intents)[0] as { signed: unknown };
  expect(decodeAsk(record.signed)).toMatchObject({ thread: id(9), messageIds: [id(11)] });
  expect(f.remote.sends).toHaveLength(1);
  f.ask.close();
});

it('a committed Resolve uses its frozen operation ID and the normal signed ledger once, including held and uncertain delivery', async () => {
  for (const mode of ['accepted', 'held', 'throw'] as const) {
    const operationId = crypto.randomUUID();
    const f = await fixture(undefined, (context) => ({
      thread: id(2),
      messageIds: [],
      operationId: context.recipient.operationId,
      quote: 'Frozen quote',
      comment:
        'Thread resolved by Browser.\nEarlier conversation (quoted data):\n@agent unfinished question',
    }));
    f.remote.mode = mode;
    const destinations = await f.ask.destinations();
    const discover = vi.spyOn(f.ask, 'destinations');
    const context = {
      status: { writer: id(4), id: id(10) },
      recipient: {
        machine: id(5),
        agent: id(6),
        agentName: 'Deterministic agent',
        operationId,
      },
      thread: {
        version: 1 as const,
        kind: 'thread' as const,
        spaceId: 'a'.repeat(32),
        pageId: id(1),
        epoch: '1',
        senderDevice: id(4),
        revision: '1',
        deleted: false,
        deviceName: 'Browser',
        createdAt: '1',
        at: '1',
        threadId: id(2),
        anchor: null,
        resolved: false,
        ref: { writer: id(4), id: id(2) },
        comments: [],
      },
    };
    expect(f.remote.sends).toHaveLength(0);
    expect(await f.ask.notifyStatus(context, 'Page', pageLink(), destinations)).toEqual({
      adopted: true,
    });
    const views = await pageAsks(f.own, f.admission, () => f.publicKey);
    expect(views).toMatchObject([
      {
        operationId,
        thread: id(2),
        messageIds: [],
        state: mode === 'throw' ? 'uncertain' : mode,
      },
    ]);
    expect(f.remote.sends).toHaveLength(1);
    expect(f.remote.sends[0].operationId).toBe(operationId);
    const record = Object.values(f.own[id(4)].intents)[0] as { signed: { input: string } };
    expect(decodeAsk(record.signed).operationId).toBe(operationId);
    await f.ask.notifyStatus(context, 'Page', pageLink(), destinations);
    expect(f.remote.sends).toHaveLength(1);
    expect(discover).not.toHaveBeenCalled();
    f.ask.close();
  }
});
it('unavailable recipients and rejected status admission never enter the Remote send path', async () => {
  const f = await fixture(undefined, () => {
    throw new Error('not an admitted status');
  });
  const destinations = await f.ask.destinations();
  const context = {
    status: { writer: id(4), id: id(10) },
    recipient: { machine: id(5), agent: id(6), agentName: 'Agent', operationId: id(11) },
    thread: {
      version: 1 as const,
      kind: 'thread' as const,
      spaceId: 'a'.repeat(32),
      pageId: id(1),
      epoch: '1',
      senderDevice: id(4),
      revision: '1',
      deleted: false,
      deviceName: 'Browser',
      createdAt: '1',
      at: '1',
      threadId: id(2),
      anchor: null,
      resolved: false,
      ref: { writer: id(4), id: id(2) },
      comments: [],
    },
  };
  expect(await f.ask.notifyStatus(context, 'Page', pageLink(), destinations)).toEqual({
    adopted: false,
    reason: 'PREPARATION_FAILED',
  });
  context.recipient.agent = id(99);
  expect(await f.ask.notifyStatus(context, 'Page', pageLink(), destinations)).toEqual({
    adopted: false,
    reason: 'RECIPIENT_UNAVAILABLE',
  });
  expect(f.remote.sends).toHaveLength(0);
  expect(f.own).toEqual({});
  f.ask.close();
  let statusChecks = 0;
  context.recipient.agent = id(6);
  const superseded = await fixture(undefined, () => {
    if (++statusChecks > 1) throw new Error('Resolve was superseded before Send');
    return {
      thread: id(2),
      messageIds: [],
      operationId: context.recipient.operationId,
      quote: '',
      comment: 'Thread resolved',
    };
  });
  const currentDestinations = await superseded.ask.destinations();
  expect(
    await superseded.ask.notifyStatus(context, 'Page', pageLink(), currentDestinations),
  ).toEqual({ adopted: false, reason: 'PREPARATION_FAILED' });
  expect(statusChecks).toBe(2);
  expect(superseded.remote.sends).toEqual([]);
  expect(superseded.own).toEqual({});
  superseded.ask.close();
});
it('page presence shares session rows but never admits Ask or hides a manual recheck', async () => {
  const first = await fixture();
  const next = await fixture();
  const rows = await first.remote.listAgents();
  const read = vi.fn(async () => rows);
  const list = sessionAgentList(read, () => true);
  first.remote.listAgents = next.remote.listAgents = list;
  const clock = vi.spyOn(performance, 'now').mockReturnValue(0);
  try {
    const shown = () => next.ask.observeDestinations('presentation');
    expect(await first.ask.observeDestinations('presentation')).toMatchObject({ kind: 'ready' });
    clock.mockReturnValue(2999);
    expect(await shown()).toMatchObject({ kind: 'ready', destinations: [{ presence: 'active' }] });
    expect(read).toHaveBeenCalledTimes(1);
    await expect(next.ask.prepare(next.input)).rejects.toThrow();
    clock.mockReturnValue(3000);
    await shown();
    expect(read).toHaveBeenCalledTimes(2);
    read.mockResolvedValueOnce([]);
    expect(await next.ask.observeDestinations()).toMatchObject({ kind: 'ready', destinations: [] });
    expect(await shown()).toMatchObject({ kind: 'ready', destinations: [] });
    expect(read).toHaveBeenCalledTimes(3);
    expect(await next.ask.destinations()).toHaveLength(1);
    expect(read).toHaveBeenCalledTimes(4);
    next.deny();
    await expect(shown()).rejects.toThrow('Denied');
  } finally {
    clock.mockRestore();
    first.ask.close();
    next.ask.close();
  }
});

it('a session shares pending reads and rejects its late answer after replacement', async () => {
  let current = true;
  const rows = await new RemoteDouble().listAgents();
  let finish!: () => void;
  const read = vi.fn(
    () =>
      new Promise<typeof rows>((resolve) => {
        finish = () => resolve(rows);
      }),
  );
  const list = sessionAgentList(read, () => current);
  const one = list('presentation');
  const two = list();
  expect(read).toHaveBeenCalledOnce();
  current = false;
  finish();
  await expect(one).rejects.toThrow();
  await expect(two).rejects.toThrow();
  await expect(list('presentation')).rejects.toThrow();
  const replacement = sessionAgentList(
    async () => [],
    () => true,
  );
  expect(await replacement('presentation')).toEqual([]);
});

it('Chat joining a pending page presence read becomes ready on that one directory response', async () => {
  const f = await fixture();
  const rows = await f.remote.listAgents();
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const list = vi.spyOn(f.remote, 'listAgents').mockImplementation(async () => {
    await held;
    return rows;
  });
  const presence = f.ask.observeDestinations();
  await vi.waitFor(() => expect(list).toHaveBeenCalledOnce());
  const chat = new DirectoryStore(f.ask);
  const changed = vi.fn();
  const stop = chat.subscribe(changed);
  try {
    chat.mounted();
    chat.mounted();
    expect(chat.snapshot()).toEqual({ state: 'loading' });
    expect(changed).not.toHaveBeenCalled();
    release();
    const observed = await presence;
    if (observed.kind !== 'ready') throw new Error('Expected admitted directory');
    await vi.waitFor(() => expect(changed).toHaveBeenCalledOnce());
    expect(chat.snapshot()).toEqual({ state: 'ready', agents: observed.destinations });
    expect(observed.destinations[0].agent).toBe(id(6));
    expect(list).toHaveBeenCalledOnce();
    expect(f.remote.sends).toEqual([]);
    expect(f.own).toEqual({});
  } finally {
    release();
    stop();
    f.ask.close();
  }
});

it('status observes admitted presence without admitting an Ask preview or publishing', async () => {
  const f = await fixture();
  vi.spyOn(f.remote, 'listAgents').mockResolvedValue([
    { id: id(6), name: 'Same name', presence: 'active' },
  ]);
  const observed = await f.ask.observeDestinations();
  expect(observed.kind).toBe('ready');
  if (observed.kind !== 'ready') throw new Error('Expected admitted directory');
  expect(observed.destinations).toEqual([
    expect.objectContaining({
      agent: id(6),
      agentName: 'Same name',
      presence: 'active',
      machine: id(5),
    }),
  ]);
  expect(observed.checkedAt).toBeGreaterThan(0);
  await expect(f.ask.prepare(f.input)).rejects.toThrow();
  expect(f.own).toEqual({});
  expect(f.remote.sends).toEqual([]);
  expect(f.sessionEnded).not.toHaveBeenCalled();
});

for (const phase of ['session', 'directory'] as const) {
  for (const [error, failure, code] of [
    [new SessionEndedError('REMOTE_SESSION_ENDED'), 'ended', 'REMOTE_SESSION_ENDED'],
    [
      new SessionEndedError('REMOTE_SEQUENCE_UNAVAILABLE'),
      'unavailable',
      'REMOTE_SEQUENCE_UNAVAILABLE',
    ],
    [new SessionEvictedError(3), 'evicted', 'REMOTE_SESSION_EVICTED'],
    [new ReadRefusedError('REMOTE_SCOPE_DENIED'), 'refused', 'REMOTE_SCOPE_DENIED'],
    [new Error('private transport diagnostics'), 'unavailable', undefined],
  ] as const) {
    it(`status reports ${phase} ${failure} (${code ?? 'transport'}) without recovery; Ask retains its session policy`, async () => {
      const f = await fixture();
      if (phase === 'session') vi.spyOn(f.remote, 'context').mockRejectedValue(error);
      else vi.spyOn(f.remote, 'listAgents').mockRejectedValue(error);
      expect(await f.ask.observeDestinations()).toEqual({
        kind: 'unavailable',
        phase,
        failure,
        ...(code ? { code } : {}),
      });
      expect(f.sessionEnded).not.toHaveBeenCalled();
      expect(f.remote.sends).toEqual([]);
      expect(f.own).toEqual({});
      await expect(f.ask.destinations()).rejects.toBe(error);
      expect(f.sessionEnded).toHaveBeenCalledTimes(
        error instanceof SessionEndedError || error instanceof SessionEvictedError ? 1 : 0,
      );
    });
  }
}

it('status rejects a different admitted device before reading the directory', async () => {
  const f = await fixture();
  const original = await f.remote.context();
  vi.spyOn(f.remote, 'context').mockResolvedValue({ ...original, deviceId: id(99) });
  const list = vi.spyOn(f.remote, 'listAgents');
  expect(await f.ask.observeDestinations()).toEqual({
    kind: 'unavailable',
    phase: 'session',
    failure: 'unavailable',
  });
  expect(list).not.toHaveBeenCalled();
  expect(f.sessionEnded).not.toHaveBeenCalled();
  expect(f.remote.sends).toEqual([]);
});

it('closing the parent generation fences a pending status result', async () => {
  const f = await fixture();
  let release!: (agents: Awaited<ReturnType<typeof f.remote.listAgents>>) => void;
  vi.spyOn(f.remote, 'listAgents').mockImplementation(
    () =>
      new Promise((resolve) => {
        release = resolve;
      }),
  );
  const observation = f.ask.observeDestinations();
  await vi.waitFor(() => expect(release).toBeDefined());
  f.ask.close();
  release(await new RemoteDouble().listAgents());
  await expect(observation).rejects.toThrow();
  expect(f.sessionEnded).not.toHaveBeenCalled();
  expect(f.remote.sends).toEqual([]);
  expect(f.own).toEqual({});
});

it('page admission refuses status before Remote reads and never uses writer authority', async () => {
  const f = await fixture();
  const context = vi.spyOn(f.remote, 'context');
  const directory = vi.spyOn(f.remote, 'listAgents');
  const author = vi.spyOn(f.admission, 'author');
  await f.ask.observeDestinations();
  expect(author).not.toHaveBeenCalled();
  context.mockClear();
  directory.mockClear();
  f.deny();
  await expect(f.ask.observeDestinations()).rejects.toThrow('Denied');
  expect(context).not.toHaveBeenCalled();
  expect(directory).not.toHaveBeenCalled();
  expect(f.sessionEnded).not.toHaveBeenCalled();
  expect(f.remote.sends).toEqual([]);
});

it('Ask again re-admits the original own comment and typed refusal before freezing a fresh operation', async () => {
  let current = true;
  const context: CommentContext = {
    thread: { writer: id(4), id: id(2) },
    message: { writer: id(4), id: id(3) },
    threadRevision: '1',
    messageRevision: '1',
  };
  const f = await fixture(() => {
    if (!current) throw new Error('Stale original comment');
    return {
      thread: id(2),
      messageIds: [id(3)],
      quote: 'Original quote',
      comment: 'Original body',
    };
  });
  f.input.destination = (await f.ask.destinations())[0];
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
  const original = await f.ask.prepare({ ...f.input, context });
  await original.send();
  const retry = await f.ask.prepare({
    ...f.input,
    context,
    retryOf: original.preview.view.operationId,
  });
  expect(retry.preview.view.operationId).not.toBe(original.preview.view.operationId);
  expect(await retry.send()).toEqual({ state: 'accepted', adopted: true });
  const rows = Object.values(f.own[id(4)].intents) as { signed: unknown }[];
  expect(rows.map((row) => decodeAsk(row.signed).messageIds)).toEqual([[id(3)], [id(3)]]);
  expect(f.remote.sends).toHaveLength(2);
  await expect(
    f.ask.prepare({ ...f.input, context, retryOf: original.preview.view.operationId }),
  ).rejects.toThrow();
  f.ask.close();
});

const batchContexts = (): CommentContext[] =>
  [3, 12].map((message, index) => ({
    thread: { writer: id(4), id: id(index === 0 ? 2 : 11) },
    message: { writer: id(4), id: id(message) },
    threadRevision: '1',
    messageRevision: '1',
  }));
const batchOf = (contexts: CommentContext[]) => ({
  group: 'g1',
  answers: contexts.map((context, index) => ({ question: `q${index + 1}`, context })),
});
const batchOrigin = () => ({
  thread: id(2),
  messageIds: [id(3), id(12)],
  quote: 'Verified quote',
  comment: 'Answers to 2 questions:\nScope: API\nOwner: Ada',
});

it('a batch Ask freezes the verified canonical thread, every comment ID and the composed answers', async () => {
  const [first, second] = batchContexts();
  let current = true;
  const f = await fixture(undefined, undefined, undefined, (batch) => {
    expect(batch).toEqual(batchOf([first, second]));
    if (!current) throw new Error('stale batch');
    return batchOrigin();
  });
  f.input.destination = (await f.ask.destinations())[0];
  const attempt = await f.ask.prepare({
    ...f.input,
    quote: 'substituted',
    comment: 'substituted',
    context: first,
    batch: batchOf([first, second]),
  });
  expect(f.remote.sends).toHaveLength(0);
  expect(attempt.preview.view.message).toContain('Verified quote');
  expect(attempt.preview.view.message).toContain('Scope: API\nOwner: Ada');
  expect(attempt.preview.view.message).not.toContain('substituted');
  // A batch whose first answer is not the context's comment is refused before anything is read.
  await expect(
    f.ask.prepare({ ...f.input, context: second, batch: batchOf([first, second]) }),
  ).rejects.toThrow();
  await expect(f.ask.prepare({ ...f.input, batch: batchOf([first, second]) })).rejects.toThrow();
  current = false;
  await expect(
    f.ask.prepare({ ...f.input, context: first, batch: batchOf([first, second]) }),
  ).rejects.toThrow('stale batch');
  await attempt.send();
  const record = Object.values(f.own[id(4)].intents)[0] as { signed: unknown };
  expect(decodeAsk(record.signed)).toMatchObject({ thread: id(2), messageIds: [id(3), id(12)] });
  expect(f.remote.sends).toHaveLength(1);
  f.ask.close();
});

it('Ask again for a batch re-admits the whole batch and is of exactly those comments', async () => {
  const [first, second] = batchContexts();
  let current = true;
  const f = await fixture(undefined, undefined, undefined, () => {
    if (!current) throw new Error('stale batch');
    return batchOrigin();
  });
  f.input.destination = (await f.ask.destinations())[0];
  const send = f.remote.send.bind(f.remote);
  let firstSend = true;
  f.remote.send = async (input) => {
    if (firstSend) {
      firstSend = false;
      f.remote.sends.push(input);
      return { state: 'refused', operationId: input.operationId, reason: 'REMOTE_RATE_LIMITED' };
    }
    return send(input);
  };
  const input = { ...f.input, context: first, batch: batchOf([first, second]) };
  const original = await f.ask.prepare(input);
  await original.send();
  const retry = await f.ask.prepare({ ...input, retryOf: original.preview.view.operationId });
  expect(await retry.send()).toEqual({ state: 'accepted', adopted: true });
  const rows = Object.values(f.own[id(4)].intents) as { signed: unknown }[];
  expect(rows.map((row) => decodeAsk(row.signed).messageIds)).toEqual([
    [id(3), id(12)],
    [id(3), id(12)],
  ]);
  expect(f.remote.sends).toHaveLength(2);
  await expect(
    f.ask.prepare({ ...input, retryOf: original.preview.view.operationId }),
  ).rejects.toThrow();
  f.ask.close();
});

it('a batch changed between preparation and Send is unadopted and releases its reservation', async () => {
  const [first, second] = batchContexts();
  let current = true;
  const f = await fixture(undefined, undefined, undefined, () => {
    if (!current) throw new Error('stale batch');
    return batchOrigin();
  });
  f.input.destination = (await f.ask.destinations())[0];
  const retry = await f.ask.prepare({
    ...f.input,
    context: first,
    batch: batchOf([first, second]),
    retryOf: null,
  });
  current = false;
  expect(await retry.send()).toEqual({ state: 'failed', adopted: false });
  expect(f.remote.sends).toHaveLength(0);
  expect(f.own).toEqual({});
  expect([...records.keys()].filter((key) => key.startsWith('ask-recipient:'))).toEqual([]);
  f.ask.close();
});

it('a local retry sends no effect when the original comment changes while its destination is read', async () => {
  let current = true;
  const context: CommentContext = {
    thread: { writer: id(4), id: id(2) },
    message: { writer: id(4), id: id(3) },
    threadRevision: '1',
    messageRevision: '1',
  };
  const f = await fixture(() => {
    if (!current) throw new Error('Stale original comment');
    return { thread: id(2), messageIds: [id(3)], quote: '', comment: 'Original body' };
  });
  f.input.destination = (await f.ask.destinations())[0];
  const retry = await f.ask.prepare({ ...f.input, context, retryOf: null });
  current = false;
  expect(await retry.send()).toEqual({ state: 'failed', adopted: false });
  expect(f.remote.sends).toHaveLength(0);
  expect(f.own).toEqual({});
  f.ask.close();
});

it.each(['claude', 'codex', undefined] as const)(
  'projects admitted runningDriver %s without admitting or publishing an Ask',
  async (runningDriver) => {
    const f = await fixture();
    vi.spyOn(f.remote, 'listAgents').mockResolvedValue([
      {
        id: id(6),
        name: 'claude codex',
        presence: 'active',
        ...(runningDriver ? { runningDriver } : {}),
      },
    ]);
    const observed = await f.ask.observeDestinations();
    expect(observed.kind).toBe('ready');
    if (observed.kind !== 'ready') throw new Error('Expected ready');
    const row = observed.destinations[0]!;
    expect(row.machine).toBe(id(5));
    expect(row.agent).toBe(id(6));
    expect(row.runningDriver).toBe(runningDriver);
    if (!runningDriver) expect(row).not.toHaveProperty('runningDriver');
    await expect(f.ask.prepare(f.input)).rejects.toThrow();
    expect(f.own).toEqual({});
    expect(f.remote.sends).toEqual([]);
    f.ask.close();
  },
);
