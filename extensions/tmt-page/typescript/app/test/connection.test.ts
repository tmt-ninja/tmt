import { readFileSync } from 'node:fs';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { binary, concat, digest, encodeBinary, text } from '@tmt/colab-client';
import { classify, OBJECT_TIMED_OUT } from '../src/connection-state.js';
import type { TitleReadBudget } from '../src/transport.js';
import type { Admission } from '../src/admission.js';
import { AskController } from '../src/ask-attempt.js';
import type { AskRecordStore } from '../src/ask-record-store.js';
import { Connection, type RetainedFold } from '../src/connection.js';
import { ResumeRejected, SYNC_DISCONNECTED } from '../src/connection-state.js';
import { PageChannel } from '../src/page-channel.js';
import { recoveryDiagnostics } from '../src/recovery-diagnostics.js';
import type { ReceivedEntry } from '../src/objects.js';
import type { OwnState } from '../src/fold-protocol.js';
import { SAVE_SOURCE_BYTES, SaveNotApplied, SaveTooLarge } from '../src/save.js';
import { RemoteDouble, id, selection } from './ask-fixtures.js';

const calls = vi.hoisted(() => [] as string[]);
const closedFolds = vi.hoisted(() => vi.fn());
const projection = vi.hoisted(() => ({ own: undefined as OwnState | undefined }));
const provenance = vi.hoisted(() => ({
  baseline: false,
  ownerOnly: true,
  priorOwnerOnly: false,
  cursors: [] as unknown[],
  refusal: undefined as Error | undefined,
  /** A catch-up whose plaintext opens later. */
  held: undefined as { opened: Promise<Uint8Array>; more?: boolean; fails?: boolean } | undefined,
}));
vi.mock('../src/fold.js', () => ({
  Fold: class {
    idle = true;
    async run({ updates }: { updates?: Uint8Array[] }) {
      calls.push('fold');
      return {
        source: updates?.length ? 'updated' : 'initial',
        title: 'Title',
        ...(projection.own ? { own: projection.own } : {}),
      };
    }
    close = closedFolds;
  },
}));
vi.mock('../src/catchup.js', () => ({
  Catchup: class {
    baselineIdentity = null;
    updates: { update: Uint8Array }[] = [];
    checkpoints = [];
    baseline = provenance.baseline
      ? {
          update: new Uint8Array([1]),
          title: 'Title',
          source: 'initial',
          sourceDigest: new Uint8Array(32),
          commitment: new Uint8Array(32),
        }
      : null;
    async admitValue() {
      if (provenance.refusal) throw provenance.refusal;
      if (!provenance.held) return true;
      const { opened, more, fails } = provenance.held;
      const update = await opened;
      this.updates.push({ update });
      if (fails) throw new Error('Invalid sync value');
      return !more;
    }
    close() {
      for (const { update } of this.updates) update.fill(0);
      this.updates = [];
    }
  },
}));
vi.mock('../src/objects.js', async (original) => ({
  ...(await original<typeof import('../src/objects.js')>()),
  Objects: class {
    constructor(readonly admission: Admission) {}
    ownData = false;
    get ownerOnlyContent() {
      return provenance.ownerOnly;
    }
    head() {
      return { seq: 4n };
    }
    cursors() {
      return provenance.cursors;
    }
    continueWith() {
      return this;
    }
    async prepareBroadcast(stream: string, entry: ReceivedEntry, _signal: AbortSignal) {
      return () => this.admit(stream, entry);
    }
    async admit(_stream: string, _entry: ReceivedEntry) {
      calls.push('admit');
      return { namespace: 'content', writer: author, update: new Uint8Array([1]) };
    }
    noteCut(stream: string, namespace: string, entry: { seq: string; envelopeHash: string }) {
      calls.push(`notice ${stream} ${namespace} ${entry.seq}`);
    }
  },
}));
class Socket extends EventTarget {
  static OPEN = 1;
  static CLOSED = 3;
  static current: Socket;
  readyState = 1;
  bufferedAmount = 0;
  protocol = 'colab-sync-v2';
  onopen: (() => void) | null = null;
  onmessage: ((event: { data: string }) => void) | null = null;
  onerror = null;
  onclose = null;
  send = vi.fn();
  close = vi.fn(() => {
    this.readyState = Socket.CLOSED;
    this.dispatchEvent(new Event('close'));
  });
  constructor(
    readonly url: string | URL,
    readonly offered: readonly string[] = [],
  ) {
    super();
    Socket.current = this;
  }
  receive(frame: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(frame) });
  }
}
const page = '10000000-0000-4000-8000-000000000001';
const author = '30000000-0000-4000-8000-000000000001';
const scope = { version: 1, space: 'a'.repeat(32), page, epoch: '1' };
afterEach(() => {
  provenance.baseline = false;
  provenance.ownerOnly = true;
  provenance.priorOwnerOnly = false;
  provenance.cursors = [];
  provenance.refusal = undefined;
  provenance.held = undefined;
  closedFolds.mockClear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
it('bounds a work request even when connection readiness never arrives', async () => {
  vi.useFakeTimers();
  vi.stubGlobal('WebSocket', Socket);
  const admission = {
    ...scope,
    root: new Uint8Array(32),
    closeKeys() {},
    validatePage: vi.fn(),
    registration: { deviceId: author, syncUrl: 'wss://example.test/colab/sync' },
  } as unknown as Admission;
  const connection = new Connection(
    admission,
    new URL('https://example.test/page/'),
    'private',
    vi.fn(),
    vi.fn(),
  );
  const work = connection
    .work('operation', 'subpage.create', { title: 'Page' }, 10)
    .catch((error: Error) => error);
  await vi.advanceTimersByTimeAsync(10);
  expect(await work).toBeInstanceOf(SaveNotApplied);
  expect(Socket.current.send).not.toHaveBeenCalled();
  expect(Socket.current.close).toHaveBeenCalledOnce();
});
it('fails closed for an epoch baseline without prior-writer proof', async () => {
  provenance.baseline = true;
  const { connection, publish } = await open();
  expect(connection.ownerOnlyContent).toBe(false);
  expect(connection.ownerOnlyWorkBundle).toBe(false);
  expect(publish).toHaveBeenLastCalledWith(expect.objectContaining({ ownerOnlyContent: false }));
  connection.close();
});
it('opens only the work-bundle gate for a proven owner-only baseline', async () => {
  provenance.baseline = true;
  provenance.priorOwnerOnly = true;
  const { connection, publish } = await open();
  expect(connection.ownerOnlyContent).toBe(false);
  expect(connection.ownerOnlyWorkBundle).toBe(true);
  expect(publish).toHaveBeenLastCalledWith(
    expect.objectContaining({ ownerOnlyContent: false, ownerOnlyWorkBundle: true }),
  );
  provenance.ownerOnly = false;
  expect(connection.ownerOnlyWorkBundle).toBe(false);
  connection.close();
  expect(connection.ownerOnlyWorkBundle).toBe(false);
});
async function open(
  rejectChain = false,
  budget?: TitleReadBudget,
  reconnect?: ConstructorParameters<typeof Connection>[9],
  diagnostics = false,
  channel?: PageChannel,
) {
  calls.length = 0;
  projection.own = undefined;
  vi.stubGlobal('WebSocket', Socket);
  const admission = {
    ...scope,
    root: new Uint8Array(32),
    closeKeys() {},
    validatePage: vi.fn(),
    ownerOnlyPriorEpoch: () => provenance.priorOwnerOnly,
    registration: {
      deviceId: author,
      syncUrl: 'wss://example.test/colab/sync?tmt-session=fixture',
    },
    async chains(value: unknown) {
      calls.push('chain');
      expect(value).toEqual([{ deviceId: author, chain: 'fixture' }]);
      if (rejectChain) throw new Error('Forged chain');
    },
  } as unknown as Admission;
  const publish = vi.fn(),
    failed = vi.fn();
  const connection = new Connection(
    admission,
    new URL('https://example.test/page/'),
    'private',
    publish,
    failed,
    undefined,
    false,
    budget,
    diagnostics,
    reconnect,
    channel,
  );
  expect(Socket.current.url).toBe(admission.registration.syncUrl);
  Socket.current.receive({ ...scope, type: 'catchup', streams: [], more: false });
  await connection.ready;
  calls.length = 0;
  return { connection, socket: Socket.current, publish, failed };
}
it('records one client drop when the socket closes without a code', async () => {
  const drop = vi.spyOn(recoveryDiagnostics, 'drop');
  vi.stubGlobal('navigator', { onLine: false });
  try {
    const { connection } = await open(false, undefined, undefined, true);
    connection.closeForRecovery('resync');
    connection.closeForRecovery('resync');
    expect(drop).toHaveBeenCalledExactlyOnceWith('client', 'offline');
    expect(drop.mock.results[0]!.value.code).toBeUndefined();
  } finally {
    drop.mockRestore();
  }
});

it('adds the observed numeric code to the same socket drop', async () => {
  const drop = vi.spyOn(recoveryDiagnostics, 'drop');
  vi.stubGlobal('navigator', { onLine: true });
  try {
    const { connection, socket } = await open(false, undefined, undefined, true);
    socket.dispatchEvent(Object.assign(new Event('close'), { code: 1012 }));
    connection.close(new Error('Sync disconnected'));
    expect(drop).toHaveBeenCalledExactlyOnceWith('unknown', 'close-event');
    expect(drop.mock.results[0]!.value.code).toBe(1012);
  } finally {
    drop.mockRestore();
  }
});

it.each([
  ['DENIED', Error],
  ['RESYNC_REQUIRED', ResumeRejected],
] as const)('drops a retained fold when a replacement receives %s', async (code, failure) => {
  provenance.cursors = [
    {
      streamId: author,
      namespace: 'content',
      seq: '4',
      envelopeHash: encodeBinary(new Uint8Array(32)),
    },
  ];
  let retained: RetainedFold | undefined;
  const retain = (state: RetainedFold) => {
    retained = state;
  };
  const first = await open(false, undefined, { retain });
  await first.connection.run(async () => {});
  first.connection.close(new Error(SYNC_DISCONNECTED));
  expect(retained?.fold).toBe(first.connection.fold);
  expect(closedFolds).not.toHaveBeenCalled();

  const publish = vi.fn();
  const replacement = new Connection(
    first.connection.admission,
    new URL('https://example.test/page/'),
    'private',
    publish,
    vi.fn(),
    undefined,
    false,
    undefined,
    undefined,
    { resume: retained, retain },
  );
  const rejected = expect(replacement.ready).rejects.toBeInstanceOf(failure);
  Socket.current.onopen?.();
  expect(JSON.parse(Socket.current.send.mock.lastCall![0])).toMatchObject({
    type: 'hello',
    cursors: provenance.cursors,
  });
  Socket.current.receive({ ...scope, type: 'error', code });
  await rejected;
  expect(closedFolds).toHaveBeenCalledOnce();
  expect(publish).not.toHaveBeenCalled();
});

it('reuses an admitted zero-entry fold without worker apply or publication', async () => {
  let retained: RetainedFold | undefined;
  const retain = (state: RetainedFold) => {
    retained = state;
  };
  const first = await open(false, undefined, { retain });
  Object.assign(first.connection.admission, {
    head: { revision: 3n, hash: new Uint8Array(32) },
    pageHead: { revision: 3n, hash: new Uint8Array(32) },
  });
  provenance.cursors = [
    {
      streamId: author,
      namespace: 'content',
      seq: '4',
      envelopeHash: encodeBinary(new Uint8Array(32)),
    },
  ];
  await first.connection.run(async () => {});
  first.connection.close(new Error(SYNC_DISCONNECTED));
  expect(retained).toBeDefined();
  const publish = vi.fn();
  const reuseView = vi.fn(() => true);
  const replacement = new Connection(
    first.connection.admission,
    new URL('https://example.test/page/'),
    'private',
    publish,
    vi.fn(),
    undefined,
    false,
    undefined,
    undefined,
    { resume: retained, retain, reuseView },
  );
  try {
    Socket.current.receive({ ...scope, type: 'catchup', streams: [], more: false });
    expect(await replacement.ready).toMatchObject({ source: 'initial', title: 'Title' });
    expect(reuseView).toHaveBeenCalledExactlyOnceWith(first.connection.admission);
    expect(calls).toEqual([]);
    expect(publish).not.toHaveBeenCalled();
  } finally {
    replacement.close();
  }
});

it.each(['whole', 'still working', 'never complete', 'already lost'] as const)(
  'hands over its state when the reader leaves a page that is %s only if nothing is missing (#8815)',
  async (when) => {
    const retain = vi.fn((state: RetainedFold) => state.fold.close());
    const { connection } =
      when === 'never complete'
        ? {
            connection: new Connection(
              {
                ...scope,
                root: new Uint8Array(32),
                closeKeys() {},
                validatePage: vi.fn(),
                registration: { deviceId: author, syncUrl: 'wss://example.test/colab/sync' },
              } as unknown as Admission,
              new URL('https://example.test/page/'),
              'private',
              vi.fn(),
              vi.fn(),
              undefined,
              false,
              undefined,
              false,
              { retain },
            ),
          }
        : await open(false, undefined, { retain });
    connection.ready.catch(() => {});
    provenance.cursors = [
      {
        streamId: author,
        namespace: 'content',
        seq: '4',
        envelopeHash: encodeBinary(new Uint8Array(32)),
      },
    ];
    let finish = () => {};
    if (when === 'whole') await connection.run(async () => {});
    if (when === 'still working')
      connection.run(() => new Promise<void>((resolve) => (finish = resolve))).catch(() => {});
    if (when === 'already lost') connection.close(new Error('Decoder unavailable: closed'));
    closedFolds.mockClear();
    const state = connection.leave();
    finish();
    if (when === 'whole') expect(state?.fold).toBe(connection.fold);
    else expect(state).toBeNull();
    // Whoever takes the state closes its decoder; otherwise the connection does, once.
    expect(closedFolds).toHaveBeenCalledTimes(when === 'whole' || when === 'already lost' ? 0 : 1);
    expect(retain).not.toHaveBeenCalled();
    expect(connection.active).toBe(false);
  },
);

it('hands on the kept state of a return that is left again before it began (#9038)', async () => {
  const { connection: first } = await open(false, undefined, { retain: vi.fn() });
  provenance.cursors = [
    {
      streamId: author,
      namespace: 'content',
      seq: '4',
      envelopeHash: encodeBinary(new Uint8Array(32)),
    },
  ];
  await first.run(async () => {});
  const state = first.leave()!;
  const again = new Connection(
    first.admission,
    new URL('https://example.test/page/'),
    'private',
    vi.fn(),
    vi.fn(),
    undefined,
    false,
    undefined,
    false,
    { resume: state, retain: vi.fn() },
  );
  again.ready.catch(() => {});
  closedFolds.mockClear();
  expect(again.leave()).toBe(state);
  expect(closedFolds).not.toHaveBeenCalled();
});

it.each([
  ['INVALID', true],
  ['GAP', true],
  ['RESYNC_REQUIRED', true],
  ['STALE_EPOCH', false],
  ['CAPACITY', false],
  ['DENIED', false],
] as const)(
  'a kept state that ends in %s before its first view is read from the start: %s (#9038)',
  async (code, fresh) => {
    const { connection: first } = await open(false, undefined, { retain: vi.fn() });
    provenance.cursors = [
      {
        streamId: author,
        namespace: 'content',
        seq: '4',
        envelopeHash: encodeBinary(new Uint8Array(32)),
      },
    ];
    await first.run(async () => {});
    const again = new Connection(
      first.admission,
      new URL('https://example.test/page/'),
      'private',
      vi.fn(),
      vi.fn(),
      undefined,
      false,
      undefined,
      false,
      { resume: first.leave()!, retain: vi.fn() },
    );
    expect(closedFolds).not.toHaveBeenCalled();
    Socket.current.receive({ ...scope, type: 'error', code });
    const error = await again.ready.catch((reason: unknown) => reason);
    if (!fresh) expect(error).toMatchObject({ message: code });
    expect(error instanceof ResumeRejected).toBe(fresh);
    // Whatever ended it, the connection closes the decoder it was given.
    expect(closedFolds).toHaveBeenCalledOnce();
  },
);

it.each(['REMOTE_RATE_LIMITED', 'REMOTE_REPLAY', 'Decoder failed or exceeded its time budget'])(
  'a return that fails with %s is not read again from the start (#9038)',
  async (message) => {
    const { connection: first } = await open(false, undefined, { retain: vi.fn() });
    provenance.cursors = [
      {
        streamId: author,
        namespace: 'content',
        seq: '4',
        envelopeHash: encodeBinary(new Uint8Array(32)),
      },
    ];
    await first.run(async () => {});
    const again = new Connection(
      first.admission,
      new URL('https://example.test/page/'),
      'private',
      vi.fn(),
      vi.fn(),
      undefined,
      false,
      undefined,
      false,
      { resume: first.leave()!, retain: vi.fn() },
    );
    expect(closedFolds).not.toHaveBeenCalled();
    again.close(new Error(message));
    const error = await again.ready.catch((reason: unknown) => reason);
    expect(error).toMatchObject({ message });
    expect(error).not.toBeInstanceOf(ResumeRejected);
  },
);

it.each([
  ['Page unavailable', false],
  ['Access ended', false],
  ['Invalid sync value', true],
] as const)(
  'a catch-up of a kept state that throws "%s" is read from the start: %s (#9038)',
  async (message, fresh) => {
    const { connection: first } = await open(false, undefined, { retain: vi.fn() });
    provenance.cursors = [
      {
        streamId: author,
        namespace: 'content',
        seq: '4',
        envelopeHash: encodeBinary(new Uint8Array(32)),
      },
    ];
    await first.run(async () => {});
    const again = new Connection(
      first.admission,
      new URL('https://example.test/page/'),
      'private',
      vi.fn(),
      vi.fn(),
      undefined,
      false,
      undefined,
      false,
      { resume: first.leave()!, retain: vi.fn() },
    );
    expect(closedFolds).not.toHaveBeenCalled();
    const refusal = new Error(message);
    provenance.refusal = refusal;
    Socket.current.receive({ ...scope, type: 'catchup', streams: [], more: false });
    const error = await again.ready.catch((reason: unknown) => reason);
    if (fresh) expect(error).toMatchObject({ cause: refusal });
    else expect(error).toBe(refusal);
    expect(error instanceof ResumeRejected).toBe(fresh);
    // Whatever ended it, the connection closes the decoder it was given.
    expect(closedFolds).toHaveBeenCalledOnce();
  },
);

it.each([
  ['with more to come', { more: true }],
  ['as the last one', {}],
  ['and fails', { fails: true }],
])('wipes what a catch-up frame opens after the page was left, %s (#9038)', async (_name, how) => {
  const { connection: first } = await open(false, undefined, { retain: vi.fn() });
  const opening = Promise.withResolvers<Uint8Array>();
  provenance.held = { opened: opening.promise, ...how };
  const connection = new Connection(
    first.admission,
    new URL('https://example.test/page/'),
    'private',
    vi.fn(),
    vi.fn(),
  );
  connection.ready.catch(() => {});
  calls.length = 0;
  Socket.current.receive({ ...scope, type: 'catchup', streams: [], more: false });
  await new Promise((resolve) => setTimeout(resolve));
  connection.close();
  const late = new Uint8Array([7, 7]);
  opening.resolve(late);
  await vi.waitFor(() => expect([...late]).toEqual([0, 0]));
  expect(calls).not.toContain('fold');
  first.close();
});

it('is busy until its last work is done, and no longer than it lives (#9038)', async () => {
  const { connection } = await open(false, undefined, { retain: vi.fn() });
  await connection.settled();
  expect(connection.busy).toBe(false);
  const work = Promise.withResolvers<void>();
  const running = connection.run(() => work.promise);
  expect(connection.busy).toBe(true);
  let settled = false;
  const waited = connection.settled().then(() => (settled = true));
  await new Promise((resolve) => setTimeout(resolve));
  expect(settled).toBe(false);
  work.resolve();
  await running;
  await waited;
  expect(connection.busy).toBe(false);
  // Work that never ends does not outlive the connection.
  connection.run(() => new Promise<void>(() => {})).catch(() => {});
  const ended = connection.settled();
  connection.close(new Error(SYNC_DISCONNECTED));
  await ended;
});

it('leaves a page that others keep changing: it takes in no more than what is here (#9038)', async () => {
  const { connection, socket } = await open(false, undefined, { retain: vi.fn() });
  provenance.cursors = [
    {
      streamId: author,
      namespace: 'content',
      seq: '4',
      envelopeHash: encodeBinary(new Uint8Array(32)),
    },
  ];
  const mine = Promise.withResolvers<void>();
  const work = connection.run(() => mine.promise);
  // Changes of others arrive all the time, before and after this tab's own work is answered.
  socket.receive(broadcast());
  socket.receive(broadcast());
  const settled = connection.settled();
  mine.resolve();
  await work;
  await settled;
  expect(socket.onmessage).toBeNull();
  expect(connection.busy).toBe(false);
  expect(calls.filter((call) => call === 'fold').length).toBeGreaterThanOrEqual(2);
  // What was applied is whole, so it can be gone on from.
  expect(connection.leave()?.fold).toBe(connection.fold);
});

function broadcast(chains = true) {
  return {
    ...scope,
    type: 'broadcast',
    streamId: author,
    seq: '1',
    envelopeHash: encodeBinary(new Uint8Array(32)),
    envelope: 'AA',
    ...(chains ? { chains: [{ deviceId: author, chain: 'fixture' }] } : {}),
  };
}
function notice(change: Record<string, unknown> = {}) {
  return {
    ...scope,
    type: 'checkpoint',
    streamId: author,
    namespace: 'content',
    seq: '3',
    envelopeHash: encodeBinary(new Uint8Array(32).fill(5)),
    ...change,
  };
}
it('takes a checkpoint notice as an unseen cut: nothing is admitted, folded or published', async () => {
  const { connection, socket, publish, failed } = await open();
  publish.mockClear();
  socket.send.mockClear();
  try {
    socket.receive(notice());
    socket.receive(notice({ namespace: 'own', seq: '4' }));
    await connection.run(async () => {});
    expect(calls).toEqual([`notice ${author} content 3`, `notice ${author} own 4`]);
    expect(publish).not.toHaveBeenCalled();
    expect(failed).not.toHaveBeenCalled();
    // Each frame is acknowledged as a frame, with no position the notice would have advanced.
    expect(socket.send.mock.calls.filter(([raw]) => JSON.parse(raw).type === 'ack')).toHaveLength(
      2,
    );
  } finally {
    connection.close();
  }
});
it('closes on a checkpoint notice that is not exactly a notice', async () => {
  for (const bad of [
    notice({ namespace: 'other' }),
    notice({ seq: '03' }),
    notice({ streamId: 'not-an-id' }),
    notice({ envelopeHash: 'AA' }),
    notice({ envelope: 'AA' }),
  ]) {
    const { connection, socket, publish, failed } = await open();
    publish.mockClear();
    socket.receive(bad);
    await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
    expect(calls.some((call) => call.startsWith('notice'))).toBe(false);
    expect(publish).not.toHaveBeenCalled();
    connection.close();
  }
});
it('verifies live author chains before envelope admission and Worker publication', async () => {
  const { connection, socket, publish, failed } = await open();
  try {
    socket.receive(broadcast());
    await connection.run(async () => {});
    expect(calls).toEqual(['chain', 'admit', 'fold']);
    expect(publish).toHaveBeenLastCalledWith({
      source: 'updated',
      title: 'Title',
      state: 'todo',
      ownData: false,
      ownerOnlyContent: true,
      ownerOnlyWorkBundle: true,
      archived: undefined,
    });
    expect(failed).not.toHaveBeenCalled();
    calls.length = 0;
    socket.receive(broadcast(false));
    await connection.run(async () => {});
    expect(calls).toEqual(['admit', 'fold']);
  } finally {
    connection.close();
  }
});
it('prepares the next broadcast while the first is held and ACKs only applied cursors', async () => {
  const { connection, socket, publish, failed } = await open();
  const admit = connection.objects.admit.bind(connection.objects);
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const prepare = vi
    .spyOn(connection.objects, 'prepareBroadcast')
    .mockImplementation(async (_stream, entry) => async () => {
      if (entry.seq === '1') await held;
      const update = await admit(author, entry);
      provenance.cursors = [
        {
          streamId: author,
          namespace: 'content',
          seq: entry.seq,
          envelopeHash: entry.envelopeHash,
        },
      ];
      return update!;
    });
  socket.send.mockClear();
  publish.mockClear();
  try {
    socket.receive(broadcast());
    socket.receive({ ...broadcast(), seq: '2' });
    await vi.waitFor(() => expect(prepare).toHaveBeenCalledTimes(2));
    expect(publish).not.toHaveBeenCalled();
    expect(socket.send).not.toHaveBeenCalled();
    release();
    await connection.run(async () => {});
    expect(publish).toHaveBeenCalledTimes(2);
    const acks = socket.send.mock.calls.map(([raw]) => JSON.parse(raw));
    expect(acks).toMatchObject([
      { type: 'ack', cursors: [{ seq: '1' }] },
      { type: 'ack', cursors: [{ seq: '2' }] },
    ]);
    expect(failed).not.toHaveBeenCalled();
  } finally {
    release();
    prepare.mockRestore();
    connection.close();
  }
});

it('closes a forged live-chain broadcast before decoding or publishing its envelope', async () => {
  const { connection, socket, publish, failed } = await open(true);
  try {
    socket.receive(broadcast());
    await vi.waitFor(() => expect(failed).toHaveBeenCalledWith(new Error('Forged chain')));
    expect(calls).toEqual(['chain']);
    expect(publish).toHaveBeenCalledTimes(1);
    expect(socket.close).toHaveBeenCalledOnce();
  } finally {
    connection.close();
  }
});

it('waits for the exact records in the local writer projection before dependent reads', async () => {
  const { connection, socket, publish } = await open();
  const records = [
    { root: 'messages' as const, key: 'comment', value: { text: 'Hello', revision: 1 } },
  ];
  let completed = false;
  const pending = connection.waitForOwnRecords(records).then(() => {
    completed = true;
  });
  const own = (value: { text: string; revision: number }) => ({
    threads: {},
    intents: {},
    replies: {},
    messages: { comment: value },
  });
  try {
    projection.own = { foreign: own(records[0].value) };
    socket.receive(broadcast());
    await connection.run(async () => {});
    expect(completed).toBe(false);
    projection.own = { [author]: own({ text: 'Different', revision: 1 }) };
    socket.receive(broadcast());
    await connection.run(async () => {});
    expect(completed).toBe(false);
    // JSON object field order is cosmetic. Admission/fold and publication must precede resolution.
    projection.own = { [author]: own({ revision: 1, text: 'Hello' }) };
    socket.receive(broadcast());
    await pending;
    expect(publish).toHaveBeenLastCalledWith(expect.objectContaining({ own: projection.own }));
    await expect(connection.waitForOwnRecords(records)).resolves.toBeUndefined();
  } finally {
    connection.close();
  }
});

it('rejects an unobserved own publication on close without publishing it', async () => {
  const { connection, publish } = await open();
  const pending = connection.waitForOwnRecords([{ root: 'messages', key: 'missing', value: null }]);
  const rejected = expect(pending).rejects.toThrow('Disconnected');
  connection.close(new Error('Disconnected'));
  await rejected;
  expect(publish).toHaveBeenCalledTimes(1);
});

it('bounds own publication catchup and closes the unavailable connection', async () => {
  vi.useFakeTimers();
  const { connection, failed, socket, publish } = await open();
  const pending = connection.waitForOwnRecords([{ root: 'messages', key: 'missing', value: null }]);
  const rejected = expect(pending).rejects.toThrow('Own publication catchup timed out');
  await vi.advanceTimersByTimeAsync(10_000);
  await rejected;
  expect(connection.active).toBe(false);
  expect(failed).toHaveBeenCalledWith(
    expect.objectContaining({
      message: 'Own publication catchup timed out',
      diagnostic: {
        root: 'messages',
        kind: 'unknown',
        streamId: author,
        submittedSeq: null,
        admittedSeq: '4',
        leaderReceipt: false,
      },
    }),
  );
  expect(socket.close).toHaveBeenCalledOnce();
  expect(publish).toHaveBeenCalledTimes(1);
});

it('names an unadmitted own publication without retaining its key or plaintext', async () => {
  vi.useFakeTimers();
  const { connection, failed } = await open();
  const secret = 'PRIVATE_RECORD_SENTINEL';
  const pending = connection.waitForOwnRecords(
    [{ root: 'messages', key: secret, value: { kind: 'comment', body: secret } }],
    { seq: '7' },
  );
  const rejected = expect(pending).rejects.toThrow('Own publication catchup timed out');
  await vi.advanceTimersByTimeAsync(10_000);
  await rejected;
  const error = failed.mock.calls[0][0];
  expect(error).toMatchObject({
    message: 'Own publication catchup timed out',
    diagnostic: {
      root: 'messages',
      kind: 'comment',
      streamId: author,
      submittedSeq: '7',
      admittedSeq: '4',
      leaderReceipt: true,
    },
  });
  expect(JSON.stringify(error)).not.toContain(secret);
});

const operation = '40000000-0000-4000-8000-000000000001';
/** Frames the page asked for; acknowledgements of what it received are not requests. */
const sent = (socket: Socket) =>
  socket.send.mock.calls
    .map(([raw]) => JSON.parse(raw as string) as Record<string, unknown>)
    .filter((frame) => frame.type !== 'ack');
const savedFrame = (state: Record<string, unknown>) => ({
  ...scope,
  type: 'saveresult',
  operationId: operation,
  ...state,
});
const awaitSent = (socket: Socket, count: number) =>
  vi.waitFor(() => expect(sent(socket).length).toBeGreaterThanOrEqual(count));

it('saves a small source inline, bound to the base and source digests, and resolves on the reply', async () => {
  const { connection, socket, failed } = await open();
  try {
    const pending = connection.save(operation, '<p>old</p>', '<p>new</p>');
    await awaitSent(socket, 1);
    expect(sent(socket)).toEqual([
      {
        ...scope,
        type: 'save',
        operationId: operation,
        baseSha256: encodeBinary(await digest(text('<p>old</p>'))),
        sourceSha256: encodeBinary(await digest(text('<p>new</p>'))),
        source: encodeBinary(text('<p>new</p>')),
      },
    ]);
    socket.receive(savedFrame({ state: 'committed', revision: 'v1:00ff' }));
    await expect(pending).resolves.toEqual({
      operationId: operation,
      state: 'committed',
      revision: 'v1:00ff',
    });
    expect(failed).not.toHaveBeenCalled();
  } finally {
    connection.close();
  }
});

it('sends a typed attachment change with the save, omits an empty one and refuses free-form metadata', async () => {
  const oracle = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/attachment-change-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const { connection, socket } = await open();
  try {
    const change = { set: [oracle.descriptors.a], remove: [oracle.descriptors.b.attachmentId] };
    const pending = connection.save(operation, '<p>old</p>', oracle.source, change);
    await awaitSent(socket, 1);
    expect(sent(socket)[0]).toMatchObject({ type: 'save', attachments: change });
    socket.receive(savedFrame({ state: 'committed', revision: 'v1:00ff' }));
    await pending;
    const plain = connection.save(operation, '<p>old</p>', '<p>new</p>', {});
    await awaitSent(socket, 2);
    expect(sent(socket)[1]).not.toHaveProperty('attachments');
    socket.receive(savedFrame({ state: 'committed', revision: 'v1:00ff' }));
    await plain;
    await expect(
      connection.save(operation, 'old', 'new', { meta: { title: 'x' } } as never),
    ).rejects.toThrow();
    expect(sent(socket)).toHaveLength(2);
  } finally {
    connection.close();
  }
});

it('uploads a large source as a reference and ordered 32 KiB chunks that rebuild it exactly', async () => {
  const { connection, socket } = await open();
  try {
    const source = 'é'.repeat(100_000) + '<p>end</p>';
    const bytes = text(source);
    const pending = connection.save(operation, 'old', source);
    const count = Math.ceil(bytes.length / (32 * 1024));
    await awaitSent(socket, 1 + count);
    const [save, ...chunks] = sent(socket);
    const hash = encodeBinary(await digest(bytes));
    expect(save).toMatchObject({ type: 'save', sourceSha256: hash });
    const objectId = (save.source as { objectId: string }).objectId;
    expect(objectId).toMatch(/^[0-9a-f]{64}$/);
    expect(chunks).toHaveLength(count);
    chunks.forEach((chunk, index) =>
      expect(chunk).toMatchObject({ type: 'chunk', objectId, envelopeHash: hash, index, count }),
    );
    expect(concat(...chunks.map((chunk) => binary(chunk.bytes as string, 32 * 1024)))).toEqual(
      bytes,
    );
    socket.receive(savedFrame({ state: 'unchanged', revision: 'v1:3a3a' }));
    await expect(pending).resolves.toMatchObject({ state: 'unchanged', revision: 'v1:3a3a' });
  } finally {
    connection.close();
  }
});

it('refuses a source over the page limit before sending anything, naming both numbers', async () => {
  const { connection, socket } = await open();
  try {
    const rejected = await connection
      .save(operation, 'old', 'x'.repeat(SAVE_SOURCE_BYTES + 1))
      .catch((error) => error);
    expect(rejected).toBeInstanceOf(SaveTooLarge);
    expect(rejected).toMatchObject({ size: SAVE_SOURCE_BYTES + 1, limit: SAVE_SOURCE_BYTES });
    expect(sent(socket)).toEqual([]);
  } finally {
    connection.close();
  }
});

it('carries every refusal reply with its stable code and message', async () => {
  const { connection, socket } = await open();
  try {
    const pending = connection.save(operation, 'old', 'new');
    await awaitSent(socket, 1);
    socket.receive(savedFrame({ state: 'rejected', code: 'COLAB_STALE_BASE', message: 'Moved.' }));
    await expect(pending).resolves.toEqual({
      operationId: operation,
      state: 'rejected',
      code: 'COLAB_STALE_BASE',
      message: 'Moved.',
    });
  } finally {
    connection.close();
  }
});

it('sends a work action with its closed body and resolves on the work reply', async () => {
  const { connection, socket } = await open();
  try {
    const pending = connection.work(operation, 'subpage.attach', {
      pageId: '20000000-0000-4000-8000-000000000003',
    });
    await awaitSent(socket, 1);
    expect(sent(socket).at(-1)).toEqual({
      ...scope,
      type: 'work',
      operationId: operation,
      action: 'subpage.attach',
      body: { pageId: '20000000-0000-4000-8000-000000000003' },
    });
    socket.receive({
      ...savedFrame({ state: 'committed', revision: 'v1:abc' }),
      type: 'workresult',
    });
    await expect(pending).resolves.toEqual({
      operationId: operation,
      state: 'committed',
      revision: 'v1:abc',
    });
    // A work action shares the one-request slot, and a lost reply is asked about as a save is.
    const status = connection.saveStatus(operation);
    await awaitSent(socket, 2);
    socket.receive(savedFrame({ state: 'committed', revision: 'v1:abc' }));
    await expect(status).resolves.toMatchObject({ state: 'committed', revision: 'v1:abc' });
  } finally {
    connection.close();
  }
});

it('sends a sub-page batch and accepts bounded running status without replay', async () => {
  const { connection, socket } = await open();
  try {
    const body = { titles: ['One', 'Two'], format: 'html' as const };
    const pending = connection.subpageBatch(operation, body);
    await awaitSent(socket, 1);
    expect(sent(socket).at(-1)).toEqual({
      ...scope,
      type: 'work',
      operationId: operation,
      action: 'subpage.createBatch',
      body,
    });
    socket.receive({
      ...savedFrame({ state: 'running', entries: [], nextIndex: 0 }),
      type: 'workresult',
    });
    await expect(pending).resolves.toMatchObject({ state: 'running', entries: [], nextIndex: 0 });
    const status = connection.subpageBatchStatus(operation);
    await awaitSent(socket, 2);
    expect(sent(socket).at(-1)).toMatchObject({ type: 'savestatus', operationId: operation });
    socket.receive(savedFrame({ state: 'running', entries: [], nextIndex: 0 }));
    await expect(status).resolves.toMatchObject({ state: 'running', nextIndex: 0 });
    expect(sent(socket).filter((frame) => frame.type === 'work')).toHaveLength(1);
  } finally {
    connection.close();
  }
});

it('closes on a work reply that nobody asked for', async () => {
  const { connection, socket, failed } = await open();
  socket.receive({ ...savedFrame({ state: 'committed', revision: 'v1:abc' }), type: 'workresult' });
  await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
  expect(connection.active).toBe(false);
});

it('queues status behind a save and keeps its original operation ID', async () => {
  const { connection, socket } = await open();
  try {
    const save = connection.save(operation, 'old', 'new');
    await awaitSent(socket, 1);
    const status = connection.saveStatus(operation);
    const outcome = status.catch((error: unknown) => error);
    await Promise.resolve();
    expect(sent(socket)).toHaveLength(1);
    socket.receive(savedFrame({ state: 'committed', revision: '1' }));
    await expect(save).resolves.toMatchObject({ state: 'committed', revision: '1' });
    expect(await Promise.race([outcome, awaitSent(socket, 2).then(() => 'sent')])).toBe('sent');
    expect(sent(socket).at(-1)).toEqual({ ...scope, type: 'savestatus', operationId: operation });
    socket.receive(savedFrame({ state: 'absent' }));
    await expect(status).resolves.toEqual({ operationId: operation, state: 'absent' });
  } finally {
    connection.close();
  }
});

it('expires a queued request without closing the socket or sending its frame later', async () => {
  vi.useFakeTimers();
  const { connection, socket } = await open();
  try {
    const active = connection.metadata(operation, 'question.agent', { id: 'question' }, 'v1:base');
    await awaitSent(socket, 1);
    const waitingId = '40000000-0000-4000-8000-000000000002';
    const waiting = connection.work(waitingId, 'subpage.create', { title: 'Page' }, 10);
    const expired = expect(waiting).rejects.toMatchObject({ operationId: waitingId });
    await vi.advanceTimersByTimeAsync(10);
    await expired;
    expect(connection.active).toBe(true);
    socket.receive({
      ...savedFrame({ state: 'committed', revision: 'v1:new' }),
      type: 'metadataresult',
    });
    await expect(active).resolves.toMatchObject({ operationId: operation, revision: 'v1:new' });
    expect(sent(socket)).toHaveLength(1);
  } finally {
    connection.close();
  }
});

it('distinguishes an unfinished sent request from an unsent waiter when the socket closes', async () => {
  const { connection, socket } = await open();
  const active = connection.metadata(operation, 'question.agent', { id: 'question' }, 'v1:base');
  await awaitSent(socket, 1);
  const waitingId = '40000000-0000-4000-8000-000000000002';
  const waiting = connection.saveStatus(waitingId);
  const dropped = new Error('Connection dropped');
  const sentOutcome = expect(active).rejects.toBe(dropped);
  const waitingOutcome = expect(waiting).rejects.toEqual(new SaveNotApplied(waitingId));
  // Let saveStatus enter the waiting queue after its readiness await.
  await Promise.resolve();
  connection.close(dropped);
  await Promise.all([sentOutcome, waitingOutcome]);
  expect(sent(socket)).toHaveLength(1);
});

it('closes on a reply for another operation or one nobody asked for', async () => {
  for (const reply of [
    savedFrame({
      state: 'committed',
      revision: '1',
      operationId: '40000000-0000-4000-8000-000000000002',
    }),
    savedFrame({ state: 'committed' }),
    savedFrame({ state: 'rejected', code: 'lowercase' }),
  ]) {
    const { connection, socket, failed } = await open();
    const pending = connection.save(operation, 'old', 'new');
    const rejected = expect(pending).rejects.toThrow();
    await awaitSent(socket, 1);
    socket.receive(reply);
    await rejected;
    expect(failed).toHaveBeenCalledOnce();
    expect(connection.active).toBe(false);
  }
  const { connection, socket, failed } = await open();
  socket.receive(savedFrame({ state: 'committed', revision: '1' }));
  await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
  connection.close();
});

it('rejects an unanswered save when the connection closes and when the reply budget runs out', async () => {
  const lost = await open();
  const pending = lost.connection.save(operation, 'old', 'new');
  const rejected = expect(pending).rejects.toThrow('Sync disconnected');
  await awaitSent(lost.socket, 1);
  lost.connection.close(new Error('Sync disconnected'));
  await rejected;

  vi.useFakeTimers();
  const slow = await open();
  const waiting = slow.connection.save(operation, 'old', 'new');
  const timedOut = expect(waiting).rejects.toThrow('Save reply timed out');
  await awaitSent(slow.socket, 1);
  await vi.advanceTimersByTimeAsync(30_000);
  await timedOut;
  expect(slow.connection.active).toBe(false);
});

it('correlates object replies without blocking the inbound executor and keeps bare refusal usable', async () => {
  const { connection, socket, failed } = await open();
  try {
    const result = connection.attachmentObjects.config(performance.now() + 15_000);
    await awaitSent(socket, 1);
    const request = JSON.parse(socket.send.mock.calls.at(-1)![0]);
    expect(request).toMatchObject({ ...scope, type: 'object', request: { method: 'config' } });
    socket.receive({
      ...scope,
      type: 'object-result',
      requestId: request.requestId,
      result: { error: { code: 'unavailable' } },
    });
    expect(await result).toEqual({ error: { code: 'unavailable' } });
    expect(connection.active).toBe(true);
    expect(failed).not.toHaveBeenCalled();
    const next = connection.attachmentObjects.config(performance.now() + 15_000);
    const refused = expect(next).rejects.toThrow('Sync disconnected');
    await awaitSent(socket, 2);
    connection.close(new Error('Sync disconnected'));
    await refused;
    expect(sent(socket).filter((frame) => frame.type === 'object')).toHaveLength(2);
  } finally {
    connection.close();
  }
});

it('keeps seven object requests out at once and sends the others in the order they were asked (#9339)', async () => {
  const { connection, socket, failed } = await open();
  const requests = () => sent(socket).filter((frame) => frame.type === 'object');
  const answer = (index: number) =>
    socket.receive({
      ...scope,
      type: 'object-result',
      requestId: requests()[index]!.requestId,
      result: { error: { code: 'unavailable' } },
    });
  const epochs = Array.from({ length: 12 }, (_, index) => String(index + 1));
  const asked = epochs.map(async (epoch) => {
    for await (const _ of connection.attachmentObjects.historySource().frames(epoch, Infinity));
  });
  const settled = Promise.allSettled(asked);
  await vi.waitFor(() => expect(requests()).toHaveLength(7), { timeout: 4_000 });
  // The first ones ask to end their history when refused; those wait behind all twelve.
  for (let index = 0; index < 12; index++) {
    await vi.waitFor(() => expect(requests().length).toBeGreaterThan(index), { timeout: 4_000 });
    answer(index);
  }
  await vi.waitFor(() => expect(requests().length).toBeGreaterThanOrEqual(12), { timeout: 4_000 });
  expect(
    requests()
      .slice(0, 12)
      .map((frame) => (frame.request as { epoch: string }).epoch),
  ).toEqual(epochs);
  expect(failed).not.toHaveBeenCalled();
  // A close ends the ones that wait too.
  connection.close();
  await settled;
});

it('object method confusion ends the peer and outstanding requests cannot move to a successor', async () => {
  const first = await open();
  const result = first.connection.attachmentObjects.config(performance.now() + 15_000);
  const rejected = expect(result).rejects.toThrow();
  await awaitSent(first.socket, 1);
  const request = JSON.parse(first.socket.send.mock.calls.at(-1)![0]);
  first.socket.receive({
    ...scope,
    type: 'object-result',
    requestId: request.requestId,
    result: { ok: { result: 'read', offset: 0, totalBytes: 1, bytes: 'AA' } },
  });
  await rejected;
  expect(first.connection.active).toBe(false);
  const next = await open();
  next.socket.receive({
    ...scope,
    type: 'object-result',
    requestId: request.requestId,
    result: { error: { code: 'unavailable' } },
  });
  await vi.waitFor(() => expect(next.failed).toHaveBeenCalledOnce());
  expect(next.connection.active).toBe(false);
  next.connection.close();
});

it('an unanswered object request ends its connection within its original budget, and the page opens another (#7613)', async () => {
  vi.useFakeTimers();
  const { connection, socket, failed } = await open();
  const waiting = connection.attachmentObjects.config(performance.now() + 15_000);
  const refused = expect(waiting).rejects.toThrow(OBJECT_TIMED_OUT);
  await awaitSent(socket, 1);
  await vi.advanceTimersByTimeAsync(15_000);
  await refused;
  expect(failed).toHaveBeenCalledOnce();
  expect(classify(failed.mock.calls[0]![0] as Error).recovery).toBe('resync');
  expect(connection.active).toBe(false);
  expect(sent(socket).filter((frame) => frame.type === 'object')).toHaveLength(1);
});

it('an object request that its caller allows longer than 15 s is answered after 15 s, and a close still fails it', async () => {
  vi.useFakeTimers();
  const { connection, socket, failed } = await open();
  const slow = connection.attachmentObjects.config(performance.now() + 60_000);
  await awaitSent(socket, 1);
  const request = JSON.parse(socket.send.mock.calls.at(-1)![0]);
  await vi.advanceTimersByTimeAsync(20_000);
  expect(connection.active).toBe(true);
  socket.receive({
    ...scope,
    type: 'object-result',
    requestId: request.requestId,
    result: { error: { code: 'unavailable' } },
  });
  await expect(slow).resolves.toBeDefined();
  expect(failed).not.toHaveBeenCalled();
  // No cap outlives the connection: closing while a long request waits rejects it.
  const pending = connection.attachmentObjects.config(performance.now() + 60_000);
  const rejected = expect(pending).rejects.toThrow('Page closed');
  await awaitSent(socket, 2);
  await vi.advanceTimersByTimeAsync(30_000);
  expect(connection.active).toBe(true);
  connection.close();
  await rejected;
});

it('a read with no deadline waits through any silence, is answered late, and a close still fails it', async () => {
  vi.useFakeTimers();
  const { connection, socket, failed } = await open();
  const slow = connection.attachmentObjects.config(Number.POSITIVE_INFINITY);
  await awaitSent(socket, 1);
  const request = JSON.parse(socket.send.mock.calls.at(-1)![0]);
  await vi.advanceTimersByTimeAsync(10 * 60_000);
  expect(connection.active).toBe(true);
  socket.receive({
    ...scope,
    type: 'object-result',
    requestId: request.requestId,
    result: { error: { code: 'unavailable' } },
  });
  await expect(slow).resolves.toBeDefined();
  expect(failed).not.toHaveBeenCalled();
  const pending = connection.attachmentObjects.config(Number.POSITIVE_INFINITY);
  const rejected = expect(pending).rejects.toThrow('Page closed');
  await awaitSent(socket, 2);
  await vi.advanceTimersByTimeAsync(60 * 60_000);
  expect(connection.active).toBe(true);
  connection.close();
  await rejected;
});

const fullUsage = {
  updates: 124,
  updateLimit: 200,
  tailBytes: 1_258_291,
  tailBytesLimit: 4_194_304,
  checkpointBytes: 4000,
  otherDeviceUpdates: 4,
  stateBytes: 1_262_291,
  gzipLimit: 5_000_000,
  percent: 62,
  limiting: 'changes',
};
const reportOf = (extra: Record<string, unknown> = {}) => ({
  pageId: '10000000-0000-4000-8000-000000000001',
  compacted: true,
  by: '30000000-0000-4000-8000-000000000001',
  through: 120,
  mergedObjects: 120,
  sourceSha256: 'a'.repeat(64),
  before: fullUsage,
  after: { ...fullUsage, updates: 5, percent: 3 },
  ...extra,
});

it('asks for usage with an empty frame and resolves to exactly what the serve answered', async () => {
  const { connection, socket, failed } = await open();
  try {
    const pending = connection.usage();
    await awaitSent(socket, 1);
    expect(sent(socket)).toEqual([{ ...scope, type: 'usage' }]);
    socket.receive({ ...scope, type: 'usageresult', usage: fullUsage });
    await expect(pending).resolves.toEqual(fullUsage);
    expect(failed).not.toHaveBeenCalled();
    expect(connection.active).toBe(true);
  } finally {
    connection.close();
  }
});

it('asks to compact with an empty frame and resolves to the report', async () => {
  const { connection, socket } = await open();
  try {
    const pending = connection.compact();
    await awaitSent(socket, 1);
    expect(sent(socket)).toEqual([{ ...scope, type: 'compact' }]);
    socket.receive({ ...scope, type: 'compactresult', report: reportOf() });
    await expect(pending).resolves.toEqual(reportOf());
  } finally {
    connection.close();
  }
});

it('a refusal rejects the request with its code and keeps the connection', async () => {
  const { connection, socket, failed } = await open();
  try {
    const pending = connection.compact();
    await awaitSent(socket, 1);
    socket.receive({
      ...scope,
      type: 'compactresult',
      error: { code: 'COLAB_PAGE_INACTIVE', message: 'Archived.' },
    });
    await expect(pending).rejects.toMatchObject({ code: 'COLAB_PAGE_INACTIVE' });
    expect(failed).not.toHaveBeenCalled();
    expect(connection.active).toBe(true);
    // The slot is free again: a second request goes out.
    const next = connection.usage();
    await awaitSent(socket, 2);
    socket.receive({ ...scope, type: 'usageresult', usage: fullUsage });
    await expect(next).resolves.toEqual(fullUsage);
  } finally {
    connection.close();
  }
});

it('closes the connection for a reply nobody asked for, of the wrong kind or malformed', async () => {
  for (const [ask, reply] of [
    [null, { type: 'usageresult', usage: fullUsage }],
    ['usage', { type: 'compactresult', report: reportOf() }],
    ['usage', { type: 'usageresult', usage: { ...fullUsage, extra: 1 } }],
    ['compact', { type: 'compactresult', report: reportOf({ compacted: false }) }],
  ] as const) {
    const { connection, socket, failed } = await open();
    const pending = ask ? connection[ask]() : null;
    const rejected = pending ? expect(pending).rejects.toThrow() : null;
    if (ask) await awaitSent(socket, 1);
    socket.receive({ ...scope, ...reply });
    await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
    expect(connection.active).toBe(false);
    await rejected;
  }
});

it('keeps one usage or compact request in flight, and closes when the reply never comes', async () => {
  vi.useFakeTimers();
  const { connection, socket, failed } = await open();
  const pending = connection.compact();
  const rejected = expect(pending).rejects.toThrow('Page reply timed out');
  await awaitSent(socket, 1);
  await expect(connection.usage()).rejects.toThrow();
  expect(sent(socket)).toHaveLength(1);
  await vi.advanceTimersByTimeAsync(20_000);
  await rejected;
  expect(failed).toHaveBeenCalledWith(new Error('Page reply timed out'));
  expect(connection.active).toBe(false);
});

it('a title fold never subscribes and charges received frames before admitting their bytes', async () => {
  const budget = { remainingBytes: 1000 };
  const { connection, socket, failed, publish } = await open(false, budget);
  try {
    const initial = { ...scope, type: 'catchup', streams: [], more: false };
    expect(budget.remainingBytes).toBe(1000 - text(JSON.stringify(initial)).length);
    expect(socket.send.mock.calls.map(([raw]) => JSON.parse(raw).type)).not.toContain('subscribe');
    publish.mockClear();
    budget.remainingBytes = 1;
    socket.receive(broadcast());
    expect(failed).toHaveBeenCalledWith(
      expect.objectContaining({ message: 'Title read byte budget exhausted' }),
    );
    expect(publish).not.toHaveBeenCalled();
    expect(socket.close).toHaveBeenCalledOnce();
  } finally {
    await connection.closeAndJoin();
  }
});

it('close-and-join waits for in-flight admission work before another title reader may start', async () => {
  const { connection } = await open();
  let release!: () => void,
    started = false;
  const gate = new Promise<void>((done) => {
    release = done;
  });
  const task = connection.run(async () => {
    started = true;
    await gate;
  });
  await vi.waitFor(() => expect(started).toBe(true));
  let joined = false;
  const closing = connection.closeAndJoin().then(() => {
    joined = true;
  });
  await Promise.resolve();
  expect(joined).toBe(false);
  release();
  await Promise.all([closing, task]);
  expect(joined).toBe(true);
});

it('a title read joins the socket close handshake and reports an unconfirmed cleanup deadline', async () => {
  const { connection, socket } = await open();
  socket.close.mockImplementation(() => {
    socket.readyState = 2;
  });
  let joined = false;
  const closing = connection.closeAndJoin().then(() => {
    joined = true;
  });
  await Promise.resolve();
  expect(joined).toBe(false);
  socket.readyState = Socket.CLOSED;
  socket.dispatchEvent(new Event('close'));
  await closing;
  expect(joined).toBe(true);

  vi.useFakeTimers();
  const pending = await open();
  pending.socket.close.mockImplementation(() => {
    pending.socket.readyState = 2;
  });
  const deadline = expect(pending.connection.closeAndJoin()).rejects.toThrow('cleanup unconfirmed');
  await vi.advanceTimersByTimeAsync(2000);
  await deadline;
});

it('serializes a held local decoder command ahead of an arriving broadcast', async () => {
  const { connection, socket, publish, failed } = await open();
  let finish!: (value: Awaited<ReturnType<typeof connection.fold.run>>) => void;
  const decode = vi
    .spyOn(connection.fold, 'run')
    .mockImplementationOnce(() => new Promise((resolve) => (finish = resolve)));
  const local = connection.run(() => connection.fold.run({ type: 'apply', updates: [] }));
  try {
    await vi.waitFor(() => expect(decode).toHaveBeenCalledTimes(1));
    socket.receive(broadcast(false));
    await Promise.resolve();
    expect(decode).toHaveBeenCalledTimes(1);
    finish({ source: 'initial', title: 'Title', own: {}, update: new Uint8Array() });
    await local;
    await connection.run(async () => {});
    expect(decode).toHaveBeenCalledTimes(2);
    expect(publish).toHaveBeenLastCalledWith({
      source: 'updated',
      title: 'Title',
      state: 'todo',
      ownData: false,
      ownerOnlyContent: true,
      ownerOnlyWorkBundle: true,
      archived: undefined,
    });
    expect(failed).not.toHaveBeenCalled();
  } finally {
    connection.close();
  }
});

it('an update that a cut kept from the binding does not count as applied', async () => {
  const { connection, socket, publish } = await open();
  expect(await connection.applied()).toBe(true);
  const folding = Promise.withResolvers<Awaited<ReturnType<typeof connection.fold.run>>>();
  const decode = vi.spyOn(connection.fold, 'run').mockImplementationOnce(() => folding.promise);
  try {
    publish.mockClear();
    socket.receive(broadcast(false));
    await vi.waitFor(() => expect(decode).toHaveBeenCalledTimes(1));
    const applied = connection.applied();
    connection.close(new Error('Sync disconnected'));
    folding.resolve({ source: 'updated', title: 'Title', own: {}, update: new Uint8Array() });
    expect(await applied).toBe(false);
    expect(publish).not.toHaveBeenCalled();
  } finally {
    connection.close();
  }
});

it('sends a question recipient clear after an outstanding save without replacing its base', async () => {
  const { connection, socket } = await open();
  const remote = new RemoteDouble();
  const reading = Promise.withResolvers<void>();
  const agents = Promise.withResolvers<Awaited<ReturnType<typeof remote.listAgents>>>();
  vi.spyOn(remote, 'listAgents').mockImplementation(async () => {
    reading.resolve();
    return agents.promise;
  });
  const ask = new AskController({
    remote,
    store: { scope: { deviceId: id(4) } } as AskRecordStore,
    key: {} as CryptoKey,
    selection,
  });
  const directory = ask.destinations();
  try {
    await reading.promise;
    const save = connection.save(operation, 'old', 'new');
    await awaitSent(socket, 1);
    const clearId = '40000000-0000-4000-8000-000000000002';
    const body = { id: 'question' };
    const clear = connection.metadata(clearId, 'question.agent', body, 'v1:base');
    const outcome = clear.catch((error: unknown) => error);
    await Promise.resolve();
    expect(sent(socket)).toHaveLength(1);
    socket.receive(savedFrame({ state: 'committed', revision: 'v1:new' }));
    await expect(save).resolves.toMatchObject({ operationId: operation, revision: 'v1:new' });
    const next = await Promise.race([outcome, awaitSent(socket, 2).then(() => 'sent')]);
    expect(next).toBe('sent');
    expect(sent(socket).at(-1)).toEqual({
      ...scope,
      type: 'metadata',
      operationId: clearId,
      action: 'question.agent',
      body,
      expectedRevision: 'v1:base',
    });
    socket.receive({
      ...savedFrame({ state: 'rejected', code: 'COLAB_STALE_BASE', message: 'Page moved.' }),
      type: 'metadataresult',
      operationId: clearId,
    });
    await expect(clear).resolves.toMatchObject({
      operationId: clearId,
      state: 'rejected',
      code: 'COLAB_STALE_BASE',
    });
    expect(connection.active).toBe(true);
    expect(sent(socket)).toHaveLength(2);
  } finally {
    agents.resolve([]);
    await directory;
    connection.close();
  }
});

const block = '40000000-0000-4000-8000-000000000001';
const stored = (s: string) => ({
  html: '',
  meta: { pageType: 'blocks', title: 'Stored' },
  blocks: {
    [block]: { type: 'paragraph', parent: 'root', pos: 'V', props: {}, text: { s, marks: [] } },
  },
});
/** One message of the page store in one frame, as the serve sends it. */
const pageFrame = (type: string, value: object) => ({
  ...scope,
  type,
  index: 0,
  count: 1,
  bytes: encodeBinary(text(JSON.stringify(value))),
});
const sentFrames = (socket: Socket, type: string) =>
  socket.send.mock.calls.map(([raw]) => JSON.parse(raw)).filter((frame) => frame.type === type);

it('shows a page of the page store instead of the signed content, and sends its changes', async () => {
  const channel = new PageChannel();
  const first = await open(false, undefined, undefined, false, channel);
  expect(first.socket.offered).toContain('colab-page-store-v1');
  first.socket.receive({ ...scope, type: 'page-ready', on: true });
  await vi.waitFor(() => expect(sentFrames(first.socket, 'page-join')).toHaveLength(1));
  const [join] = sentFrames(first.socket, 'page-join');
  expect(join).toMatchObject({ ...scope, fresh: true, from: '0' });
  first.socket.receive(
    pageFrame('page-joined', { stored: true, revision: 7, known: true, page: stored('one') }),
  );
  await vi.waitFor(() =>
    expect(first.publish).toHaveBeenLastCalledWith(
      expect.objectContaining({
        title: 'Stored',
        pageType: 'blocks',
        blocks: stored('one').blocks,
      }),
    ),
  );
  const op = { op: 'text', id: block, set: 'one!', base: 'one' } as const;
  const landed = channel.change([op]);
  const [{ change }] = sentFrames(first.socket, 'page-change');
  // A new text goes out as exactly what it changes (#9260).
  const text8 = { id: block, text: [{ k: 3 }, { i: '!' }] };
  expect(change).toEqual({ number: 1, base: 7, ops: [text8] });

  // The connection ends before the answer. On the next one the page goes on from where it was, and
  // the serve already has the change.
  first.connection.close(new Error(SYNC_DISCONNECTED));
  const second = await open(false, undefined, undefined, false, channel);
  // What is signed may be newer than the page this tab still has, so nothing is drawn in between.
  expect(second.publish).not.toHaveBeenCalled();
  second.socket.receive({ ...scope, type: 'page-ready', on: true });
  await vi.waitFor(() => expect(sentFrames(second.socket, 'page-join')).toHaveLength(1));
  expect(sentFrames(second.socket, 'page-join')[0]).toMatchObject({
    writer: join.writer,
    fresh: false,
    from: '7',
  });
  second.socket.receive(
    pageFrame('page-joined', {
      stored: true,
      revision: 8,
      last: 1,
      known: true,
      missed: [{ revision: 8, writer: join.writer, number: 1, ops: [text8] }],
    }),
  );
  await landed;
  expect(second.publish).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      title: 'Stored',
      blocks: { [block]: expect.objectContaining({ text: { s: 'one!', marks: [] } }) },
    }),
  );
  expect(sentFrames(second.socket, 'page-change')).toEqual([]);
  expect(channel.text(block)).toBe('one!');
  second.connection.close();
});

it('goes back to the signed content when the page leaves the page store', async () => {
  const channel = new PageChannel();
  const { connection, socket, publish } = await open(false, undefined, undefined, false, channel);
  socket.receive({ ...scope, type: 'page-ready', on: true });
  socket.receive(
    pageFrame('page-joined', { stored: true, revision: 1, known: true, page: stored('one') }),
  );
  await vi.waitFor(() => expect(channel.page).toBeDefined());
  socket.receive({ ...scope, type: 'page-ready', on: true });
  socket.receive(pageFrame('page-joined', { stored: false }));
  await vi.waitFor(() => expect(channel.page).toBeUndefined());
  const last = publish.mock.lastCall![0];
  expect([last.title, last.source, last.blocks]).toEqual(['Title', 'initial', undefined]);
  await expect(channel.change([])).rejects.toBeInstanceOf(SaveNotApplied);
  connection.close();
});

it('goes back to the signed content when a new serve has no page store', async () => {
  const channel = new PageChannel();
  const first = await open(false, undefined, undefined, false, channel);
  first.socket.receive({ ...scope, type: 'page-ready', on: true });
  first.socket.receive(
    pageFrame('page-joined', { stored: true, revision: 1, known: true, page: stored('one') }),
  );
  await vi.waitFor(() => expect(channel.page).toBeDefined());
  first.connection.close(new Error(SYNC_DISCONNECTED));
  const second = await open(false, undefined, undefined, false, channel);
  second.socket.receive({ ...scope, type: 'page-ready', on: false });
  await vi.waitFor(() =>
    expect(second.publish).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ title: 'Title', source: 'initial' }),
    ),
  );
  expect(sentFrames(second.socket, 'page-join')).toEqual([]);
  second.connection.close();
});

it('ends a connection on which a change gets no answer', async () => {
  const channel = new PageChannel();
  const { socket, failed } = await open(false, undefined, undefined, false, channel);
  socket.receive({ ...scope, type: 'page-ready', on: true });
  socket.receive(
    pageFrame('page-joined', { stored: true, revision: 1, known: true, page: stored('one') }),
  );
  await vi.waitFor(() => expect(channel.page).toBeDefined());
  vi.useFakeTimers();
  let settled = false;
  const change = channel
    .change([{ op: 'text', id: block, set: 'two', base: 'one' }])
    .finally(() => {
      settled = true;
    });
  await vi.advanceTimersByTimeAsync(29_999);
  expect(failed).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(1);
  expect(failed).toHaveBeenCalledOnce();
  // Whether it was stored is for the next connection to say.
  expect(settled).toBe(false);
  channel.close();
  await expect(change).rejects.toThrow();
});

it.each([
  ['a change that skips one', 'page-changed', { revision: 3, ops: [] }],
  [
    'a page that is not a page of blocks',
    'page-joined',
    { stored: true, revision: 1, known: true, page: {} },
  ],
])('ends the connection on %s', async (_, type, value) => {
  const channel = new PageChannel();
  const { socket, failed } = await open(false, undefined, undefined, false, channel);
  socket.receive({ ...scope, type: 'page-ready', on: true });
  if (type === 'page-changed')
    socket.receive(
      pageFrame('page-joined', { stored: true, revision: 1, known: true, page: stored('one') }),
    );
  socket.receive(pageFrame(type, value));
  await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
});
