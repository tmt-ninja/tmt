import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import { setSuspended } from '../src/page-visibility.js';
import { AttachmentDraft } from '../src/attachment-draft.js';
import { uploadBlockFile } from '../src/block-uploads.js';
import type { Bootstrap, PageInfo } from '../src/bootstrap.js';
import type { LiveAskOptions } from '../src/live-ask.js';
import {
  createRemoteClient,
  SessionEndedError,
  SessionEvictedError,
  type RemoteClient,
} from '../src/ask-remote.js';
import type { PageView } from '../src/transport.js';
import {
  AdmissionRefusedError,
  ReopenFailedError,
  type Registration,
} from '../src/registration.js';
import { VerifiedAsks } from '../src/ask-records.js';
import { KeptPages } from '../src/kept-pages.js';
import { Live, sameDescriptors } from '../src/live.js';
import { PageChannel } from '../src/page-channel.js';
import { SourceDraft } from '../src/use-page-editor.js';
import { ResumeRejected, SYNC_DISCONNECTED } from '../src/connection-state.js';
import type { Connection, RetainedFold } from '../src/connection.js';
import * as discussionRecords from '../src/thread-records.js';
import { text } from '../src/strings.js';
import { RecoveryRequiredError } from '../src/session-recovery.js';
import {
  SaveConflict,
  SaveNotApplied,
  SaveOutcomeUnknown,
  SaveRefused,
  SaveTooLarge,
  type SaveResult,
} from '../src/save.js';
import { digest, encodeBinary, text as bytesOf } from '@tmt/colab-client';
// An export loads this late. Read here, its first compile does not count as the export's time.
import '../src/dialogs.js';

type ReconnectOptions = ConstructorParameters<typeof Connection>[9];

const connections = vi.hoisted(
  () =>
    [] as {
      failed(error: Error): void;
      reconnectOptions?: ReconnectOptions;
      publish(value: PageView): void;
      close: ReturnType<typeof vi.fn>;
      send: ReturnType<typeof vi.fn>;
      admission: {
        head: { revision: bigint; hash: Uint8Array } | null;
        root: object | null;
        validatePage: ReturnType<typeof vi.fn>;
        ownerDevice(device: string): boolean;
        registration: Registration;
      };
    }[],
);
const connectionPlans = vi.hoisted(
  () =>
    [] as {
      ready: Promise<PageView>;
      constructed(): void;
      closed(error?: Error): void;
    }[],
);
/** Connections the serve upgraded without an object channel; later ones start so too when set. */
const objectChannel = vi.hoisted(() => ({ missing: new Set<object>(), startMissing: false }));
const unseen = vi.hoisted(() => ({
  cuts: new Set<object>(),
  /** Connections that ended with an update that they hold and the page has not. */
  undrawn: new Set<object>(),
  startUnseen: false,
}));
/** Each connection's objects head of the serve's writer stream, and the head a new one catches up
 * to (#6735). */
const streams = vi.hoisted(() => ({ heads: new Map<object, bigint>(), next: 0n }));
const retryFixture = vi.hoisted(() => ({
  revision: 'v1:revision',
  witnessCuts: 'fixture-cuts',
  witnessNext: false,
  pageChanged: false,
}));
const saves = vi.hoisted(() => ({
  save: vi.fn(),
  status: vi.fn(),
  work: vi.fn(),
  batch: vi.fn(),
  batchStatus: vi.fn(),
  metadata: vi.fn(),
  blocks: vi.fn(),
}));
const mutations = vi.hoisted(() => ({
  submitOwn: vi.fn(),
  submitOwnRecords: vi.fn(),
  submitRecords: vi.fn(),
}));
const asks = vi.hoisted(() => ({
  project: vi.fn(async () => []),
  signals: [] as AbortSignal[],
  activation: [] as boolean[],
  instances: [] as { options: LiveAskOptions; close: ReturnType<typeof vi.fn> }[],
}));
// The standalone copy has its own tests (export-runtime.test.ts); every page now asks for one
// (#6077), which needs a browser location and the runtime's files.
vi.mock('../src/export-runtime.js', () => ({ standaloneRequest: async () => undefined }));
vi.mock('../src/live-ask.js', () => ({
  LiveAsk: class {
    close = vi.fn();
    constructor(readonly options: LiveAskOptions) {
      asks.instances.push(this);
    }
    async observe(signal: AbortSignal, refreshOlder = false) {
      asks.signals.push(signal);
      asks.activation.push(refreshOlder);
      await new Promise<void>((resolve) =>
        signal.addEventListener('abort', () => resolve(), { once: true }),
      );
    }
  },
  pageAsks: asks.project,
}));
vi.mock('../src/admission.js', () => ({
  Admission: class {
    witness = retryFixture.witnessNext;
    head = { revision: 2n, hash: new Uint8Array(32).fill(10) };
    root = {};
    validatePage = vi.fn();
    ownerDevice = () => true;
    author = vi.fn();
    constructor(
      readonly space: string,
      readonly page: string,
      readonly epoch: string,
      _owner: Uint8Array,
      readonly registration: Registration,
    ) {}
    async restore() {}
    retainAuthors() {
      return true;
    }
    statements() {
      return this.witness && retryFixture.pageChanged
        ? [{ payload: { value: { pageId: this.page } } }]
        : [];
    }
    async advanceFrom() {
      retryFixture.revision = 'v1:fresh';
    }
  },
}));
vi.mock('../src/connection.js', () => ({
  SAVE_REPLY_MS: 30_000,
  Connection: class {
    witness = retryFixture.witnessNext;
    objects = {
      ownSigningKey: () => undefined,
      statusWriter: () => false,
      revision: async () => retryFixture.revision,
      cuts: () => (this.witness ? retryFixture.witnessCuts : 'fixture-cuts'),
      hasUnseenCut: () => unseen.cuts.has(this),
      head: () => ({ seq: streams.heads.get(this) ?? 0n }),
      noticeCovers: (_stream: string, seq: bigint) =>
        unseen.cuts.has(this) && (streams.heads.get(this) ?? 0n) < seq,
    };
    applied = async () => !unseen.undrawn.has(this);
    attachmentSnapshot = async () => {
      throw new Error('reached the snapshot');
    };
    attachmentObjects = {
      config: vi.fn(async () =>
        objectChannel.missing.has(this)
          ? { error: { code: 'no-object-channel' } }
          : {
              ok: {
                capabilities: { immutableCreate: true, recoverByOriginalId: true },
                limits: { payloadBytes: 4096 },
              },
            },
      ),
    };
    ready = Promise.resolve({ source: 'verified', title: 'Page' });
    constructor(
      readonly admission: (typeof connections)[number]['admission'],
      _mount: URL,
      _sharing: string,
      readonly publish: (value: PageView) => void,
      readonly failed: (error: Error) => void,
      _protocols: unknown,
      _reading: unknown,
      _readBudget: unknown,
      _diagnostics?: boolean,
      readonly reconnectOptions?: ReconnectOptions,
    ) {
      retryFixture.witnessNext = false;
      connections.push(this);
      if (unseen.startUnseen) unseen.cuts.add(this);
      streams.heads.set(this, streams.next);
      if (objectChannel.startMissing) objectChannel.missing.add(this);
      const plan = connectionPlans.shift();
      if (plan) {
        this.ready = plan.ready;
        this.close.mockImplementation(plan.closed);
        plan.constructed();
      } else publish({ source: 'verified', title: 'Page' });
    }
    async run<T>(fn: () => Promise<T>) {
      return fn();
    }
    save(
      operationId: string,
      base: string,
      source: string,
      attachments?: unknown,
      hunks?: unknown,
    ) {
      return saves.save(
        this,
        operationId,
        base,
        source,
        ...(hunks ? [attachments, hunks] : attachments ? [attachments] : []),
      );
    }
    saveStatus(operationId: string) {
      return saves.status(this, operationId);
    }
    blocks(operationId: string, ops: unknown) {
      return saves.blocks(this, operationId, ops);
    }
    work(operationId: string, action: string, body: unknown) {
      return saves.work(this, operationId, action, body);
    }
    subpageBatch(operationId: string, body: unknown, timeout?: number) {
      return saves.batch(this, operationId, body, timeout);
    }
    subpageBatchStatus(operationId: string, timeout?: number) {
      return saves.batchStatus(this, operationId, timeout);
    }
    metadata(operationId: string, action: string, body: unknown, expectedRevision: string) {
      return saves.metadata(this, operationId, action, body, expectedRevision);
    }
    get active() {
      return this.close.mock.calls.length === 0;
    }
    send = vi.fn();
    close = vi.fn();
  },
}));
const writerFailures = vi.hoisted(() => [] as Error[]);
const writers = vi.hoisted(() => [] as { key: string; close: ReturnType<typeof vi.fn> }[]);
vi.mock('../src/writer.js', () => ({
  Writer: class {
    constructor(readonly key: string) {
      const failure = writerFailures.shift();
      if (failure) throw failure;
      writers.push(this);
    }
    submitOwn = mutations.submitOwn;
    submitOwnRecords = mutations.submitOwnRecords;
    submitRecords = mutations.submitRecords;
    close = vi.fn();
  },
}));

// Snapshot's optional owner metadata is unavailable unless a case supplies it. Never
// let these connection fixtures wait on DNS/network for the example.test mount.
beforeEach(() => {
  retryFixture.revision = 'v1:revision';
  retryFixture.witnessCuts = 'fixture-cuts';
  retryFixture.witnessNext = false;
  retryFixture.pageChanged = false;
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      throw new TypeError('Reading details unavailable in this unit fixture');
    }),
  );
});
afterEach(() => vi.unstubAllGlobals());

it('returns owner page progress only when the details state matches the admitted page', async () => {
  connections.length = 0;
  const pageId = '10000000-0000-4000-8000-000000000001';
  const progress = { done: 1, inProgress: 0, todo: 0, unknown: 0, total: 1 };
  let pageState = 'done';
  const details = () =>
    new Response(
      JSON.stringify({
        pageId,
        state: 'ready',
        fingerprint: 'a'.repeat(64),
        pageState,
        progress,
        summary: { comments: 0, waiting: false, needsYou: 0 },
        readings: [],
        needs: [],
      }),
    );
  vi.stubGlobal('fetch', async () => details());
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId, epoch: '1', sharing: 'private', lastUpdateAtMs: 123456789 } as PageInfo,
  );
  try {
    expect((await live.snapshot()).lastUpdateAtMs).toBe(123456789);
    connections.at(-1)!.publish({ source: 'verified', title: 'Page', state: 'done' });
    await vi.waitFor(async () => expect((await live.snapshot()).progress).toEqual(progress));
    pageState = 'todo';
    live.refreshProgress();
    await vi.waitFor(async () => expect((await live.snapshot()).progress).toBeNull());
    const published: PageView[] = [];
    const unsubscribe = live.subscribe(
      (value) => published.push(value),
      () => {},
    );
    expect(published.at(-1)!.progress).toBeNull();
    pageState = 'done';
    live.refreshProgress();
    await vi.waitFor(() => expect(published.at(-1)!.progress).toEqual(progress));
    expect(published.at(-1)!.state).toBe('done');
    let finishRead: ((response: Response) => void) | undefined;
    vi.stubGlobal(
      'fetch',
      () =>
        new Promise<Response>((resolve) => {
          finishRead = resolve;
        }),
    );
    try {
      live.refreshProgress();
      await vi.waitFor(() => expect(finishRead).toBeDefined());
      expect(published.at(-1)!.progress).toEqual(progress);
    } finally {
      finishRead?.(details());
    }
    unsubscribe();
  } finally {
    live.close();
    vi.unstubAllGlobals();
  }
});

it('successful catchup resets reconnect failures across the page lifetime', async () => {
  connections.length = 0;
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
  );
  const failed = vi.fn();
  live.subscribe(() => {}, failed);
  try {
    await live.snapshot();
    for (let attempt = 0; attempt < 5; attempt++) {
      connections.at(-1)!.failed(new Error('Sync disconnected'));
      expect((await live.snapshot()).source).toBe('verified');
      expect(connections).toHaveLength(attempt + 2);
    }
    expect(failed).not.toHaveBeenCalled();
  } finally {
    live.close();
  }
});

it('a save that ends after the page was opened again ends in the order of the page now (#8592)', async () => {
  connections.length = 0;
  const texts = new PageChannel();
  vi.spyOn(texts, 'page', 'get').mockReturnValue({ html: '', meta: {}, blocks: {} } as never);
  let stored = () => {};
  vi.spyOn(texts, 'change').mockReturnValue(new Promise((resolve) => (stored = resolve)));
  const open = (before: Pick<Live, 'last' | 'texts'>) =>
    new Live(
      new URL('https://example.test/colab/'),
      { space: 'space', owner: new Uint8Array(32), pages: [] } as unknown as Bootstrap,
      { deviceId: 'device' } as Registration,
      {
        pageId: '10000000-0000-4000-8000-000000000001',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      null,
      undefined,
      before,
    );
  const first = open({ texts, last: {} });
  let second: Live | undefined;
  try {
    await first.snapshot();
    const saving = first.blocks([]);
    second = open(first);
    await second.snapshot();
    first.close();
    connections.at(-1)!.publish({ source: 'verified', title: 'Page' });
    const shown = second.seq;
    stored();
    // An older order says that the page already shows the save, before a view of it came.
    expect((await saving).seq).toBe(shown);
  } finally {
    first.close();
    second?.close();
  }
});

it('a change made while the tab joins its page waits, and goes by the page store (#9376)', async () => {
  connections.length = 0;
  saves.blocks.mockReset();
  const texts = new PageChannel();
  const live = new Live(
    new URL('https://example.test/colab/'),
    { space: 'space', owner: new Uint8Array(32), pages: [] } as unknown as Bootstrap,
    { deviceId: 'device' } as Registration,
    {
      pageId: '10000000-0000-4000-8000-000000000001',
      epoch: '1',
      sharing: 'private',
    } as PageInfo,
    undefined,
    null,
    undefined,
    { texts, last: {} },
  );
  try {
    await live.snapshot();
    let joined = () => {};
    vi.spyOn(texts, 'joined').mockReturnValue(new Promise((resolve) => (joined = resolve)));
    const change = vi.spyOn(texts, 'change').mockResolvedValue();
    const saving = live.blocks([]);
    vi.spyOn(texts, 'page', 'get').mockReturnValue({ html: '', meta: {}, blocks: {} } as never);
    expect(change).not.toHaveBeenCalled();
    joined();
    await saving;
    expect(change).toHaveBeenCalledOnce();
    expect(saves.blocks).not.toHaveBeenCalled();
  } finally {
    live.close();
  }
});

it.each(['position pruned', 'revoked during recovery'] as const)(
  'drops the saved fold and fences recovery when %s',
  async (scenario) => {
    connections.length = 0;
    const close = vi.fn();
    const revoked = scenario === 'revoked during recovery';
    let rejectDiagnosis: (reason: Error) => void = () => {};
    const remote = revoked
      ? ({
          listAgents: () =>
            new Promise((_resolve, reject) => {
              rejectDiagnosis = reject;
            }),
        } as unknown as RemoteClient)
      : null;
    const reconnect = vi.fn(async () => {
      expect(close).not.toHaveBeenCalled();
      throw new ReopenFailedError('revoked');
    });
    const live = new Live(
      new URL('https://example.test/colab/'),
      { space: 'space', owner: new Uint8Array(32), pages: [] } as unknown as Bootstrap,
      {
        deviceId: 'device',
        keys: { sign: {}, signPublic: new Uint8Array(32) },
      } as unknown as Registration,
      {
        pageId: '10000000-0000-4000-8000-000000000001',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      remote,
      { reconnect },
    );
    const failed = vi.fn();
    live.subscribe(() => {}, failed);
    try {
      await live.snapshot();
      const first = connections[0]!;
      const held = {
        objects: { admission: first.admission },
        fold: { close },
        baseline: null,
      } as unknown as RetainedFold;
      first.reconnectOptions!.retain(held);
      expect(close).not.toHaveBeenCalled();
      if (revoked) {
        first.failed(new Error(SYNC_DISCONNECTED));
        expect(close).not.toHaveBeenCalled();
        rejectDiagnosis(new SessionEndedError('REMOTE_SEQUENCE_UNAVAILABLE'));
        await vi.waitFor(() => expect(reconnect).toHaveBeenCalledOnce());
        await expect(live.snapshot()).rejects.toThrow('REMOTE_REOPEN_REVOKED');
        expect(reconnect).toHaveBeenCalledOnce();
        expect(connections).toHaveLength(1);
        expect(failed).toHaveBeenCalledWith(expect.objectContaining({ reason: 'revoked' }));
      } else {
        connectionPlans.push({
          // As the real one: it closes the decoder it was given, then says why.
          get ready() {
            connections[1]!.reconnectOptions!.resume!.fold.close();
            return Promise.reject(new ResumeRejected());
          },
          constructed: () => {},
          closed: () => {},
        });
        first.failed(new Error(SYNC_DISCONNECTED));
        expect((await live.snapshot()).source).toBe('verified');
        expect(connections).toHaveLength(3);
        expect(connections[1]!.reconnectOptions?.resume).toBe(held);
        expect(connections[2]!.reconnectOptions?.resume).toBeUndefined();
      }
      expect(close).toHaveBeenCalledOnce();
    } finally {
      live.close();
    }
  },
);

it('a reconnect whose line drops again before its page is read goes on with the next (#8174)', async () => {
  connections.length = 0;
  const registration = {
    deviceId: 'device',
    keys: { sign: {}, signPublic: new Uint8Array(32) },
  } as unknown as Registration;
  const reconnect = vi.fn(async () => ({ registration: { ...registration }, remote: null }));
  // Reading the page waits here, once `held` is set.
  let held: Promise<void> | undefined;
  const rememberTitle = vi.fn(async () => held);
  const live = new Live(
    new URL('https://example.test/colab/'),
    { space: 'space', owner: new Uint8Array(32), pages: [] } as unknown as Bootstrap,
    registration,
    {
      pageId: '10000000-0000-4000-8000-000000000001',
      epoch: '1',
      sharing: 'private',
    } as PageInfo,
    undefined,
    null,
    { reconnect, rememberTitle },
  );
  const failed = vi.fn();
  live.subscribe(() => {}, failed);
  try {
    await live.snapshot();
    let read = () => {};
    held = new Promise((resolve) => (read = resolve));
    const before = rememberTitle.mock.calls.length;
    const back = live.reconnect();
    await vi.waitFor(() => expect(rememberTitle.mock.calls.length).toBeGreaterThan(before));
    held = undefined;
    connections[1]!.failed(new Error(SYNC_DISCONNECTED));
    read();
    expect(await back).toBe(true);
    expect(connections).toHaveLength(3);
    expect(connections[2]!.close).not.toHaveBeenCalled();
    expect(reconnect).toHaveBeenCalledOnce();
    // Only the first stop was told.
    expect(failed).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it.each(['the fresh session', 'the fresh sharing'])(
  'waits when %s does not answer in time (#8174)',
  async (which) => {
    connections.length = 0;
    const registration = {
      deviceId: 'device',
      keys: { sign: {}, signPublic: new Uint8Array(32) },
    } as unknown as Registration;
    const late = () => Promise.reject(new DOMException('signal timed out', 'TimeoutError'));
    const session = which === 'the fresh session';
    const live = new Live(
      new URL('https://example.test/colab/'),
      { space: 'space', owner: new Uint8Array(32), pages: [] } as unknown as Bootstrap,
      registration,
      {
        pageId: '10000000-0000-4000-8000-000000000001',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      null,
      {
        reconnect: session ? late : async () => ({ registration, remote: null }),
        refreshSharing: late,
      },
    );
    const failed = vi.fn();
    live.subscribe(() => {}, failed);
    try {
      await live.snapshot();
      if (session) expect(await live.reconnect()).toBe(false);
      else connections[0]!.failed(new Error('RESYNC_REQUIRED'));
      await vi.waitFor(() => expect(failed).toHaveBeenCalled());
      expect(failed.mock.lastCall![0]).toBeInstanceOf(RecoveryRequiredError);
      expect((failed.mock.lastCall![0] as Error).cause).toMatchObject({ name: 'TimeoutError' });
    } finally {
      live.close();
    }
  },
);

it('goes on from the state of a page left before, and leaves its own behind (#8815)', async () => {
  connections.length = 0;
  const pageId = '10000000-0000-4000-8000-000000000001';
  const close = vi.fn();
  const state = () =>
    ({
      objects: { admission: {} },
      fold: { close },
      baseline: null,
      bytes: 1,
    }) as unknown as RetainedFold;
  const kept = new KeptPages();
  const open = () =>
    new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'space',
        revision: '1',
        owner: new Uint8Array(32),
        pages: [],
      } as unknown as Bootstrap,
      { deviceId: 'device' } as Registration,
      { pageId, epoch: '1', sharing: 'private' } as PageInfo,
      undefined,
      undefined,
      undefined,
      undefined,
      kept,
    );
  const first = open();
  await first.snapshot();
  expect(connections[0]!.reconnectOptions?.resume).toBeUndefined();
  const left = state();
  Object.assign(connections[0]!, { leave: () => left });
  first.close();
  const second = open();
  await second.snapshot();
  expect(connections[1]!.reconnectOptions?.resume).toBe(left);
  // It goes on where the page stood in the page store too, so an edit made meanwhile is waited for.
  expect(second.texts).toBe(first.texts);
  // A page that ended in an error leaves nothing.
  const leave = vi.fn(state);
  Object.assign(connections[1]!, { leave });
  connections[1]!.failed(new Error('STALE_EPOCH'));
  second.close();
  expect(leave).not.toHaveBeenCalled();
  expect(kept.take(pageId)).toBeUndefined();
});

it('a return that is left before it is ready leaves the decoder alive for the next one (#9038)', async () => {
  connections.length = 0;
  const pageId = '10000000-0000-4000-8000-000000000001';
  const close = vi.fn();
  const state = {
    objects: { admission: {}, epoch: '1' },
    fold: { close },
    baseline: null,
    bytes: 1,
  } as unknown as RetainedFold;
  const kept = new KeptPages();
  kept.keep(pageId, {
    state,
    texts: new PageChannel().hold(),
    asks: new VerifiedAsks(),
    shown: {},
    last: {},
  });
  const waiting = Promise.withResolvers<PageView>();
  const constructed = Promise.withResolvers<void>();
  connectionPlans.push({
    ready: waiting.promise,
    constructed: () => constructed.resolve(),
    closed: () => waiting.reject(new Error('Page closed')),
  });
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      pages: [],
    } as unknown as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId, epoch: '1', sharing: 'private' } as PageInfo,
    undefined,
    undefined,
    undefined,
    undefined,
    kept,
  );
  const opened = live.snapshot().catch((error: Error) => error);
  await constructed.promise;
  await Promise.resolve();
  const connection = connections[0]!;
  expect(connection.reconnectOptions?.resume).toBe(state);
  Object.assign(connection, {
    leave: () => {
      waiting.reject(new Error('Page closed'));
      return state;
    },
  });
  live.close();
  expect(await opened).toBeInstanceOf(Error);
  expect(close).not.toHaveBeenCalled();
  expect(kept.take(pageId)?.state).toBe(state);
});

it.each(['nothing changed', 'the discussion changed', 'the kept state is refused'] as const)(
  'a return first shows the discussion and facts it was left with: %s (#9038)',
  async (meanwhile) => {
    connections.length = 0;
    // This connection's own facts are still on their way.
    vi.stubGlobal('fetch', (input: URL | RequestInfo) =>
      String(input).includes('/api/work-facts')
        ? new Promise<Response>(() => {})
        : Promise.reject(new Error('offline')),
    );
    const pageId = '10000000-0000-4000-8000-000000000001';
    const kept = new KeptPages();
    const threads = [{ ref: { writer: 'a', id: 'b' } }] as unknown as PageView['threads'];
    const editLocks = [{ lockId: 'lock' }] as unknown as PageView['editLocks'];
    const workFacts = {
      asOfMs: 1,
      known: true,
      state: 'discussing',
      activity: null,
      pulls: [],
    } as unknown as PageView['workFacts'];
    kept.keep(pageId, {
      state: {
        objects: { admission: {}, epoch: '1' },
        fold: { close: vi.fn() },
        baseline: null,
        bytes: 1,
      } as unknown as RetainedFold,
      texts: new PageChannel().hold(),
      asks: new VerifiedAsks(),
      last: {},
      shown: {
        // The fixture's connection publishes a page without own records.
        discussion: {
          own: meanwhile === 'nothing changed' ? undefined : {},
          asks: [],
          threads,
          threadPresentations: [],
          editLocks,
        },
        workFacts,
        todoNumbers: { task: 'W-3' },
      },
    });
    if (meanwhile === 'the kept state is refused')
      connectionPlans.push({
        ready: Promise.reject(new ResumeRejected()),
        constructed: () => {},
        closed: () => {},
      });
    let release!: () => void;
    asks.project.mockImplementationOnce(
      () => new Promise((resolve) => (release = () => resolve([]))),
    );
    const live = new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'a'.repeat(32),
        revision: '1',
        owner: new Uint8Array(32),
        pages: [],
      } as unknown as Bootstrap,
      { deviceId: '30000000-0000-4000-8000-000000000001', deviceName: 'Mac' } as Registration,
      { pageId, epoch: '1', sharing: 'private' } as PageInfo,
      undefined,
      undefined,
      undefined,
      undefined,
      kept,
    );
    try {
      const first = await live.snapshot();
      expect(first.workFacts).toEqual(workFacts);
      expect(first.todoNumbers).toEqual({ task: 'W-3' });
      // Shown, not trusted: what needs this connection's own check still waits for it.
      expect(first.attachmentsReady).toBe(false);
      const whole = meanwhile !== 'the kept state is refused';
      expect(first.discussionPending).toBe(whole ? undefined : true);
      expect(first.threads).toEqual(whole ? threads : undefined);
      expect(first.editLocks).toEqual(meanwhile === 'nothing changed' ? editLocks : undefined);
      // What is sent in this moment waits for that check, and then goes.
      vi.stubGlobal('navigator', {
        locks: { request: (_name: string, action: () => Promise<void>) => action() },
      });
      Object.assign(connections.at(-1)!.admission, {
        head: { revision: 1n },
        root: {},
        validatePage: () => {},
        author: () => {},
      });
      mutations.submitOwnRecords.mockClear();
      let ended = false;
      const sent = live.discussion.createChat('Sent at once').finally(() => (ended = true));
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(ended).toBe(false);
      expect(mutations.submitOwnRecords).not.toHaveBeenCalled();
      release();
      await sent;
      expect(mutations.submitOwnRecords).toHaveBeenCalledOnce();
      // This connection's own answer takes its place.
      await vi.waitFor(async () => expect((await live.snapshot()).threads).toEqual([]));
    } finally {
      Object.assign(connections.at(-1)!, { leave: () => null });
      live.close();
    }
  },
);

/** A `Live` of one page over `kept`, and what it is left with. */
function keptPage() {
  connections.length = 0;
  const pageId = '10000000-0000-4000-8000-000000000001';
  const close = vi.fn();
  const state = {
    objects: { admission: {}, epoch: '1' },
    fold: { close },
    baseline: null,
    bytes: 1,
  } as unknown as RetainedFold;
  const kept = new KeptPages();
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      pages: [],
    } as unknown as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId, epoch: '1', sharing: 'private' } as PageInfo,
    undefined,
    undefined,
    undefined,
    undefined,
    kept,
  );
  return { pageId, close, state, kept, live };
}

it.each(['answered', 'lost'] as const)(
  'a page left with a change on its way stays connected until that is %s (#9038)',
  async (end) => {
    const { pageId, state, kept, live } = keptPage();
    await live.snapshot();
    const answer = Promise.withResolvers<void>();
    const connection = connections[0]!;
    Object.assign(connection, {
      busy: true,
      settled: () => answer.promise,
      leave: () => (end === 'answered' ? state : null),
    });
    live.close();
    expect(connection.close).not.toHaveBeenCalled();
    let returned = false;
    const left = kept.left(pageId).then(() => (returned = true));
    await new Promise((resolve) => setTimeout(resolve));
    expect(returned).toBe(false);
    answer.resolve();
    await left;
    expect(connection.close).toHaveBeenCalledOnce();
    expect(kept.take(pageId)?.state).toBe(end === 'answered' ? state : undefined);
  },
);

it('a return whose connection is lost before it is ready keeps the state for the next (#9038)', async () => {
  const { pageId, close, state, kept, live } = keptPage();
  await live.snapshot();
  const first = connections[0]!;
  Object.assign(first, { leave: () => null });
  // What the connection does when its socket drops: it retains the state it did not touch.
  first.reconnectOptions!.retain(state);
  live.close();
  expect(close).not.toHaveBeenCalled();
  expect(kept.take(pageId)?.state).toBe(state);
});

it.each(['admitted', 'refused', 'unreachable while online'] as const)(
  'guards cursor reuse when readmission is %s after an offline outage',
  async (result) => {
    connections.length = 0;
    const browser = { onLine: false };
    vi.stubGlobal('navigator', browser);
    const registration = { deviceId: 'device' } as Registration;
    const reconnect = vi.fn(async () => ({ registration, remote: null }));
    for (let i = 0; i < 4; i++)
      reconnect.mockRejectedValueOnce(new ReopenFailedError('unreachable'));
    if (result === 'refused') reconnect.mockRejectedValueOnce(new ReopenFailedError('revoked'));
    if (result === 'unreachable while online') {
      reconnect.mockRejectedValueOnce(new ReopenFailedError('unreachable'));
    }
    const open = () =>
      new Live(
        new URL('https://example.test/colab/'),
        {
          space: 'space',
          owner: new Uint8Array(32),
          pages: [],
        } as unknown as Bootstrap,
        registration,
        {
          pageId: '10000000-0000-4000-8000-000000000001',
          epoch: '1',
          sharing: 'private',
        } as PageInfo,
        undefined,
        null,
        { reconnect },
      );
    const live = open();
    const close = vi.fn();
    const failed = vi.fn();
    live.subscribe(() => {}, failed);
    try {
      await live.snapshot();
      const first = connections[0]!;
      const cursors = [
        { streamId: 'writer', namespace: 'content', seq: '4', envelopeHash: 'hash' },
      ];
      const held = {
        objects: { admission: first.admission, cursors: () => cursors },
        fold: { close },
        baseline: null,
      } as unknown as RetainedFold;
      first.reconnectOptions!.retain(held);
      first.failed(new SessionEndedError('REMOTE_SEQUENCE_UNAVAILABLE'));
      await expect(live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
      for (let i = 1; i < 4; i++) expect(await live.reconnect()).toBe(false);
      expect(reconnect).toHaveBeenCalledTimes(4);
      expect(connections).toHaveLength(1);
      expect(close).not.toHaveBeenCalled();

      browser.onLine = true;
      expect(await live.reconnect()).toBe(result === 'admitted');
      expect(reconnect).toHaveBeenCalledTimes(5);
      if (result === 'admitted') {
        expect(connections).toHaveLength(2);
        expect(connections[1]!.reconnectOptions?.resume?.objects.cursors()).toEqual(cursors);
        expect(close).not.toHaveBeenCalled();
      } else {
        expect(connections).toHaveLength(1);
        expect(close).toHaveBeenCalledOnce();
        if (result === 'refused') {
          expect(failed).toHaveBeenLastCalledWith(expect.objectContaining({ reason: 'revoked' }));
          expect(await live.reconnect()).toBe(false);
        }
        const fresh = open();
        try {
          await fresh.snapshot();
          expect(connections[1]!.reconnectOptions?.resume?.objects.cursors() ?? []).toEqual([]);
        } finally {
          fresh.close();
        }
      }
    } finally {
      live.close();
    }
  },
);

it('tunnel disconnects and resyncs preserve the Session and Remote without reopening or stopping another page', async () => {
  asks.instances.length = 0;
  const registration = {
    deviceId: 'device',
    keys: { sign: {}, signPublic: new Uint8Array(32) },
    remoteSession: {},
  } as unknown as Registration;
  const remote = {} as RemoteClient;
  const reopenSession = vi.fn(async () => ({}));
  const reconnect = vi.fn(async () => ({
    registration: { ...registration, remoteSession: await reopenSession() },
    remote,
  }));
  const create = () =>
    new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'space',
        revision: '1',
        owner: new Uint8Array(32),
        projects: [],
        projectPins: { names: [], automatic: true },
        pages: [],
      } as Bootstrap,
      registration,
      {
        pageId: '10000000-0000-4000-8000-000000000001',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      remote,
      { reconnect },
    );
  const live = create(),
    other = create();
  try {
    await Promise.all([live.snapshot(), other.snapshot()]);
    const otherConnection = connections.at(-1)!;
    const otherAsk = asks.instances[1];
    let connection = connections.at(-2)!;
    let controller = asks.instances[0];
    for (const reason of [
      'Sync disconnected',
      'RESYNC_REQUIRED',
      'Fresh membership catchup required',
    ]) {
      connection.failed(new Error(reason));
      expect((await live.snapshot()).source).toBe('verified');
      expect(connection.close).toHaveBeenCalledOnce();
      expect(controller.close).toHaveBeenCalledOnce();
      expect(live.registration).toBe(registration);
      controller = asks.instances.at(-1)!;
      expect(controller.options.remote).toBe(remote);
      connection = connections.at(-1)!;
      expect(otherConnection.close).not.toHaveBeenCalled();
      expect(otherAsk.close).not.toHaveBeenCalled();
      expect(other.registration).toBe(registration);
    }
    expect(reconnect).not.toHaveBeenCalled();
    expect(reopenSession).not.toHaveBeenCalled();
  } finally {
    live.close();
    other.close();
  }
});

it('exports admitted committed view/head and denies blocked, missing-key and closed bindings', async () => {
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'uqvpga22vglwpngpg7jd7zpk5vzjtoud',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000002', epoch: '1', sharing: 'private' } as PageInfo,
  );
  try {
    await live.snapshot();
    const c = connections.at(-1)!;
    expect(c.send).toHaveBeenCalledExactlyOnceWith('subscribe', { cursors: [] });
    const bundle = await live.export();
    expect(await bundle.blob('page.html').text()).toBe('verified');
    const manifest = JSON.parse(await bundle.blob('manifest.json').text());
    expect(manifest.title).toBe('Page');
    expect(manifest).not.toHaveProperty('originalAuthor');
    expect(manifest).not.toHaveProperty('publisherAgent');
    expect(manifest.membershipHead).toEqual({ revision: '2', statementHash: '0a'.repeat(32) });
    expect(manifest.epoch).toBe('1');
    expect(c.admission.validatePage).toHaveBeenCalledWith('private');
    c.admission.root = null;
    await expect(live.export()).rejects.toThrow();
    c.admission.root = {};
    c.admission.head = null;
    await expect(live.export()).rejects.toThrow();
    c.failed(new Error('Invalid signature'));
    await expect(live.export()).rejects.toThrow();
  } finally {
    live.close();
  }
  await expect(live.export()).rejects.toThrow();
});

async function liveWithUnseenCut(startUnseen = false) {
  unseen.cuts.clear();
  unseen.startUnseen = false;
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'uqvpga22vglwpngpg7jd7zpk5vzjtoud',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000002', epoch: '1', sharing: 'private' } as PageInfo,
  );
  await live.snapshot();
  const first = connections.at(-1)!;
  unseen.cuts.add(first);
  // Connections opened from here on start with the cut unseen too, if the serve still lies.
  unseen.startUnseen = startUnseen;
  return { live, first };
}
const documentRead = {
  kind: 'document-current',
  attachmentId: '00000000-0000-4000-8000-0000000000a1',
  descriptorHash: 'a'.repeat(64),
  contentRevision: `v1:${'b'.repeat(64)}`,
} as never;
it('a read fenced by the page revision reopens once when the serve holds a checkpoint this connection has not recorded', async () => {
  const { live, first } = await liveWithUnseenCut();
  try {
    const before = connections.length;
    // The reopened connection has caught up, so it holds the cut: the read gets to its snapshot.
    await expect(live.discussion.attachments.read(documentRead)).rejects.toThrow(
      'reached the snapshot',
    );
    expect(connections).toHaveLength(before + 1);
    expect(first.close).toHaveBeenCalledOnce();
    expect(unseen.cuts.has(connections.at(-1)!)).toBe(false);
    // Settled: the next read opens nothing.
    await expect(live.discussion.attachments.read(documentRead)).rejects.toThrow(
      'reached the snapshot',
    );
    expect(connections).toHaveLength(before + 1);
  } finally {
    unseen.cuts.clear();
    live.close();
  }
});
it('a block batch waits for what it applied through, never for the page revision (#6735)', async () => {
  const { live, first } = await liveWithUnseenCut();
  unseen.cuts.clear();
  const through = { streamId: 'serve-writer', seq: 7n };
  // The revision never matches: the serve combined the page after the commit.
  saves.blocks.mockImplementation(async (_connection, operationId: string) => ({
    operationId,
    state: 'committed',
    revision: 'v1:after-a-combine',
    appliedThrough: through,
  }));
  const settles = async (ms: number, batch: Promise<unknown>) =>
    Promise.race([
      batch.then(() => true),
      new Promise<false>((resolve) => setTimeout(() => resolve(false), ms)),
    ]);
  try {
    // The update arrives after the reply: the batch completes on it.
    streams.heads.set(first, 6n);
    const arriving = live.blocks([]);
    expect(await settles(100, arriving)).toBe(false);
    streams.heads.set(first, 7n);
    expect(await settles(200, arriving)).toBe(true);
    // A checkpoint admitted past it (the update was combined): complete at once, nothing reopens.
    streams.heads.set(first, 9n);
    expect(await settles(200, live.blocks([]))).toBe(true);
    expect(connections.at(-1)).toBe(first);
    // Only a notice of the checkpoint, the update pruned before it arrived: the notice does not
    // complete the wait; one catch-up does, admitting the checkpoint.
    streams.heads.set(first, 3n);
    unseen.cuts.add(first);
    streams.next = 9n;
    expect(await settles(1000, live.blocks([]))).toBe(true);
    expect(first.close).toHaveBeenCalledOnce();
    expect(streams.heads.get(connections.at(-1)!)).toBe(9n);
    // A catch-up that still leaves it behind reports the batch as not confirmed: no second wait.
    const caughtUp = connections.at(-1)!;
    streams.heads.set(caughtUp, 3n);
    unseen.cuts.add(caughtUp);
    streams.next = 3n;
    unseen.startUnseen = false;
    await expect(live.blocks([])).rejects.toBeInstanceOf(SaveOutcomeUnknown);
    expect(caughtUp.close).toHaveBeenCalledOnce();
    // An older serve names nothing: the revision decides, as before.
    retryFixture.revision = 'v1:same';
    saves.blocks.mockImplementation(async (_connection, operationId: string) => ({
      operationId,
      state: 'committed',
      revision: 'v1:same',
    }));
    expect(await settles(200, live.blocks([]))).toBe(true);
  } finally {
    retryFixture.revision = 'v1:revision';
    streams.next = 0n;
    unseen.cuts.clear();
    saves.blocks.mockReset();
    live.close();
  }
});
it('a block batch that a cut kept from the page waits for the connection that shows it', async () => {
  const { live, first } = await liveWithUnseenCut();
  unseen.cuts.clear();
  saves.blocks.mockImplementation(async (_connection, operationId: string) => ({
    operationId,
    state: 'committed',
    revision: 'v1:revision',
    appliedThrough: { streamId: 'serve-writer', seq: 7n },
  }));
  try {
    // The update is here, and the line was cut before the page took it.
    streams.heads.set(first, 7n);
    streams.next = 7n;
    unseen.undrawn.add(first);
    const before = connections.length;
    let shown = false;
    const batch = live.blocks([]).then(() => (shown = true));
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(shown).toBe(false);
    first.failed(new Error(SYNC_DISCONNECTED));
    await batch;
    expect(connections.length).toBeGreaterThan(before);
    // A page that closes meanwhile ends the wait.
    unseen.undrawn.add(connections.at(-1)!);
    let ended = false;
    const last = live.blocks([]).then(() => (ended = true));
    await vi.waitFor(() => expect(saves.blocks).toHaveBeenCalledTimes(2));
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(ended).toBe(false);
    live.close();
    await last;
  } finally {
    streams.next = 0n;
    unseen.undrawn.clear();
    saves.blocks.mockReset();
    live.close();
  }
});
it('settling before a read reopens once, and a settled connection is left alone', async () => {
  const { live, first } = await liveWithUnseenCut();
  try {
    const before = connections.length;
    await live.discussion.attachments.settle();
    expect(connections).toHaveLength(before + 1);
    expect(first.close).toHaveBeenCalledOnce();
    await live.discussion.attachments.settle();
    expect(connections).toHaveLength(before + 1);
  } finally {
    unseen.cuts.clear();
    live.close();
  }
});
it('a cut still unseen after the one reopen is a change the read reports, with no second reopen', async () => {
  const { live } = await liveWithUnseenCut(true);
  try {
    const before = connections.length;
    await expect(live.discussion.attachments.read(documentRead)).rejects.toMatchObject({
      reason: 'changed',
    });
    expect(connections).toHaveLength(before + 1);
    // The next read settles again, once: no loop and no timer-driven reopen in between.
    await expect(live.discussion.attachments.read(documentRead)).rejects.toMatchObject({
      reason: 'changed',
    });
    expect(connections).toHaveLength(before + 2);
  } finally {
    unseen.cuts.clear();
    unseen.startUnseen = false;
    live.close();
  }
});
it('export and a message attachment read leave a connection alone unless a document revision is needed', async () => {
  const { live, first } = await liveWithUnseenCut();
  try {
    const before = connections.length;
    // A message attachment is fenced by authority, never by the page revision.
    await expect(
      live.discussion.attachments.read({
        kind: 'message',
        writerId: '00000000-0000-4000-8000-0000000000a3',
        messageId: '00000000-0000-4000-8000-0000000000a2',
        messageRevision: '1',
        attachmentId: '00000000-0000-4000-8000-0000000000a1',
        descriptorHash: 'a'.repeat(64),
      } as never),
    ).rejects.toThrow('reached the snapshot');
    expect(connections).toHaveLength(before);
    expect(first.close).not.toHaveBeenCalled();
    // Export takes the page revision with its view: it reopens once and exports the new view.
    const bundle = await live.export();
    expect(await bundle.blob('page.html').text()).toBe('verified');
    expect(connections).toHaveLength(before + 1);
    expect(first.close).toHaveBeenCalledOnce();
  } finally {
    unseen.cuts.clear();
    live.close();
  }
});
async function liveWithoutObjectChannel(startMissing = false) {
  objectChannel.missing.clear();
  objectChannel.startMissing = false;
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'uqvpga22vglwpngpg7jd7zpk5vzjtoud',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000003', epoch: '1', sharing: 'private' } as PageInfo,
  );
  await live.snapshot();
  const first = connections.at(-1)!;
  objectChannel.missing.add(first);
  objectChannel.startMissing = startMissing;
  return { live, first };
}
it('an attachment on a connection with no object channel reopens it once through the connection-loss path (#4297)', async () => {
  vi.useFakeTimers();
  const { live, first } = await liveWithoutObjectChannel();
  try {
    const before = connections.length;
    const writer = writers.length;
    mutations.submitOwn.mockClear();
    mutations.submitOwnRecords.mockClear();
    const limits = live.discussion.attachments.limits();
    // Nothing reconnects before the cool-down: the page stays up and syncing until then.
    await vi.advanceTimersByTimeAsync(999);
    expect(connections).toHaveLength(before);
    expect(first.close).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(await limits).toEqual({ payloadBytes: 4096 });
    expect(connections).toHaveLength(before + 1);
    expect(first.close).toHaveBeenCalledOnce();
    // The writer is the same one, so its pending appends and drafts are untouched, and the
    // reopen itself wrote nothing.
    expect(writers).toHaveLength(writer);
    expect(mutations.submitOwn).not.toHaveBeenCalled();
    expect(mutations.submitOwnRecords).not.toHaveBeenCalled();
    // The next attachment finds a replacement that has its channel: nothing reopens again.
    expect(await live.discussion.attachments.limits()).toEqual({ payloadBytes: 4096 });
    expect(connections).toHaveLength(before + 1);
  } finally {
    vi.useRealTimers();
    objectChannel.missing.clear();
    live.close();
  }
});
it('a replacement still without an object channel is a typed refusal, with one reopen per attempt and no loop', async () => {
  vi.useFakeTimers();
  const { live } = await liveWithoutObjectChannel(true);
  try {
    const before = connections.length;
    const attempt = live.discussion.attachments.limits();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(await attempt).toEqual({ reason: 'no-object-channel' });
    expect(connections).toHaveLength(before + 1);
    // Nothing reopens on a timer afterwards; only the next attachment attempt does, once.
    await vi.advanceTimersByTimeAsync(60_000);
    expect(connections).toHaveLength(before + 1);
    const again = live.discussion.attachments.limits();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(await again).toEqual({ reason: 'no-object-channel' });
    expect(connections).toHaveLength(before + 2);
  } finally {
    vi.useRealTimers();
    objectChannel.missing.clear();
    objectChannel.startMissing = false;
    live.close();
  }
});
it('a page that never attaches never reconnects for a missing object channel', async () => {
  vi.useFakeTimers();
  const { live, first } = await liveWithoutObjectChannel();
  try {
    const before = connections.length;
    await vi.advanceTimersByTimeAsync(120_000);
    await live.snapshot();
    expect(connections).toHaveLength(before);
    expect(first.close).not.toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
    objectChannel.missing.clear();
    live.close();
  }
});
it('slow Ask verification keeps one latest view while source export reads the committed decoder state', async () => {
  asks.project.mockClear();
  // Work facts that never arrive: this test counts what the page itself publishes.
  vi.stubGlobal('fetch', (input: URL | RequestInfo) =>
    String(input).includes('/api/work-facts')
      ? new Promise<Response>(() => {})
      : Promise.reject(new Error('offline')),
  );
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'uqvpga22vglwpngpg7jd7zpk5vzjtoud',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000002', epoch: '1', sharing: 'private' } as PageInfo,
  );
  const seen: string[] = [];
  try {
    await live.snapshot();
    live.subscribe(
      (value) => seen.push(value.source),
      () => {},
    );
    let release!: () => void;
    asks.project.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = () => resolve([]);
        }),
    );
    const c = connections.at(-1)!;
    c.publish({
      source: 'slow',
      title: 'Page',
      originalAuthor: 'Alice creator',
      publisherAgent: 'Bob slow',
    });
    await vi.waitFor(() => expect(release).toBeDefined());
    for (let n = 0; n < 20; n++)
      c.publish({
        source: `latest ${n}`,
        title: 'Page',
        originalAuthor: 'Alice creator',
        publisherAgent: `Bob ${n}`,
      });
    const frozen = await live.export();
    expect(await frozen.blob('page.html').text()).toBe('latest 19');
    const manifest = JSON.parse(await frozen.blob('manifest.json').text());
    expect(manifest.originalAuthor).toBe('Alice creator');
    expect(manifest.publisherAgent).toBe('Bob 19');
    expect(seen).toEqual(['verified']);
    release();
    const latest = await live.snapshot();
    expect(latest.source).toBe('latest 19');
    expect(latest.originalAuthor).toBe('Alice creator');
    expect(latest.publisherAgent).toBe('Bob 19');
    expect(seen).toEqual(['verified', 'latest 19']);
    expect(asks.project).toHaveBeenCalledTimes(3);
    c.publish({ source: 'next', title: 'Page', originalAuthor: 'Alice creator' });
    await vi.waitFor(async () => expect((await live.snapshot()).source).toBe('next'));
    expect((await live.snapshot()).originalAuthor).toBe('Alice creator');
    expect((await live.snapshot()).publisherAgent).toBeUndefined();
    expect(JSON.parse(await frozen.blob('manifest.json').text())).toEqual(manifest);
    expect(await frozen.blob('page.html').text()).toBe('latest 19');
  } finally {
    live.close();
  }
});

it('the first snapshot shows the document at once; threads, asks and page uploads wait for verification', async () => {
  asks.project.mockClear();
  let release!: () => void;
  asks.project.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        release = () => resolve([]);
      }),
  );
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'uqvpga22vglwpngpg7jd7zpk5vzjtoud',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000003', epoch: '1', sharing: 'private' } as PageInfo,
  );
  try {
    // The Ask verification is held, and the snapshot must not wait for it.
    const first = await Promise.race([
      live.snapshot(),
      new Promise<never>((_, fail) =>
        setTimeout(() => fail(new Error('The snapshot waited for verification')), 1000),
      ),
    ]);
    expect(first.source).toBe('verified');
    expect(first.discussionPending).toBe(true);
    expect(first.attachmentsReady).toBe(false);
    // Absent, never empty: nothing unverified can read as "no threads".
    expect(first.threads).toBeUndefined();
    expect(first.asks).toBeUndefined();
    expect(first.threadPresentations).toBeUndefined();
    // Settling the first attachment must wait for the held verification.
    vi.useFakeTimers();
    let attachmentSettled = false;
    const settling = live.discussion.attachments.settle().then(() => {
      attachmentSettled = true;
    });
    expect(await live.discussion.attachments.limits()).toEqual({ reason: 'unavailable' });
    const upload = vi
      .spyOn(live.files.attachments, 'upload')
      .mockRejectedValue(new Error('refused'));
    const input = { filename: 'notes.txt', mediaType: 'text/plain', bytes: Uint8Array.of(65) };
    // Files can already be open on the first document (#8370).
    const draft = new AttachmentDraft(
      () => live.files.attachments,
      () => live.files.target(),
    );
    await draft.add([new File(['B'], 'picked.txt')]);
    const picked = draft.prepare();
    const dropped = expect(uploadBlockFile(live.files, input)).rejects.toThrow('refused');
    // Before any object request, the document read is rejected by the availability fence.
    const earlyRead = await live.discussion.attachments
      .read(documentRead)
      .catch((error: Error) => error);
    expect(earlyRead).toBeInstanceOf(Error);
    expect((earlyRead as Error).stack).toContain('#fenced');
    expect((earlyRead as Error).message).not.toBe('reached the snapshot');
    await vi.advanceTimersByTimeAsync(0);
    expect(attachmentSettled).toBe(false);
    const uploadsBeforeVerification = upload.mock.calls.length;
    const seen: PageView[] = [];
    live.subscribe(
      (value) => seen.push(value),
      () => {},
    );
    expect(seen.map((value) => value.discussionPending)).toEqual([true]);
    vi.useRealTimers();
    release();
    await settling;
    expect(attachmentSettled).toBe(true);
    await dropped;
    expect(await picked).toEqual({ ok: false, why: 'failed' });
    expect(uploadsBeforeVerification).toBe(0);
    expect(upload).toHaveBeenCalledTimes(2);
    expect(upload).toHaveBeenCalledWith(input, live.files.target(), expect.any(Function));
    expect(upload).toHaveBeenCalledWith(
      expect.objectContaining({ filename: 'picked.txt', bytes: Uint8Array.of(66) }),
      live.files.target(),
      expect.any(Function),
    );
    await vi.waitFor(() => expect(seen).toHaveLength(2));
    expect(seen[1].discussionPending).toBeUndefined();
    expect(seen[1].attachmentsReady).toBe(true);
    expect(seen[1].threads).toEqual([]);
    expect(await live.discussion.attachments.limits()).toEqual({ payloadBytes: 4096 });
    await expect(live.discussion.attachments.read(documentRead)).rejects.toThrow(
      'reached the snapshot',
    );
    expect(seen[1].asks).toEqual([]);
    const verified = await live.snapshot();
    expect(verified.discussionPending).toBeUndefined();
    expect(verified.threads).toEqual([]);
  } finally {
    vi.useRealTimers();
    live.close();
  }
});

it('attachment readiness refuses when first-view verification fails', async () => {
  let fail!: (error: Error) => void;
  asks.project.mockImplementationOnce(
    () =>
      new Promise((_resolve, reject) => {
        fail = reject;
      }),
  );
  const live = openLive();
  try {
    expect((await live.snapshot()).discussionPending).toBe(true);
    const settling = live.discussion.attachments.settle();
    const upload = vi.spyOn(live.files.attachments, 'upload');
    const dropped = uploadBlockFile(live.files, {
      filename: 'notes.txt',
      mediaType: 'text/plain',
      bytes: Uint8Array.of(65),
    });
    fail(new Error('Invalid discussion signature'));
    await expect(settling).rejects.toThrow();
    await expect(dropped).rejects.toThrow();
    expect(upload).not.toHaveBeenCalled();
    expect(await live.discussion.attachments.limits()).toEqual({ reason: 'unavailable' });
  } finally {
    live.close();
  }
});

it('page observer stops on hidden/close and resumes visible without another controller or send', async () => {
  const document = Object.assign(new EventTarget(), { visibilityState: 'visible' });
  vi.stubGlobal('document', document);
  asks.signals.length = 0;
  asks.activation.length = 0;
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    {
      deviceId: 'device',
      keys: { sign: {}, signPublic: new Uint8Array(32) },
    } as unknown as Registration,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
    undefined,
    {} as RemoteClient,
  );
  try {
    await live.snapshot();
    const seen: PageView[] = [];
    const unsubscribe = live.subscribe(
      (view) => seen.push(view),
      () => {},
    );
    expect(asks.signals).toHaveLength(1);
    expect(asks.activation).toEqual([true]);
    const health = asks.instances.at(-1)!.options.observationUnavailable!;
    health(true);
    expect(seen.at(-1)?.askUnavailable).toBe(true);
    connections.at(-1)!.publish({ source: 'new source', title: 'Page' });
    await live.snapshot();
    expect(seen.at(-1)?.askUnavailable).toBe(true);
    document.visibilityState = 'hidden';
    document.dispatchEvent(new Event('visibilitychange'));
    expect(asks.signals[0].aborted).toBe(true);
    const beforeHidden = seen.length;
    health(false);
    expect(seen).toHaveLength(beforeHidden);
    document.visibilityState = 'visible';
    document.dispatchEvent(new Event('visibilitychange'));
    await vi.waitFor(() => expect(asks.signals).toHaveLength(2));
    expect(asks.signals[1].aborted).toBe(false);
    expect(asks.activation).toEqual([true, true]);
    health(false);
    expect(seen.at(-1)?.askUnavailable).toBe(false);
    unsubscribe();
    await vi.waitFor(() => expect(asks.signals[1].aborted).toBe(true));
    const beforeClose = seen.length;
    health(true);
    expect(seen).toHaveLength(beforeClose);
  } finally {
    live.close();
    vi.unstubAllGlobals();
  }
});

it.each(['callback', 'message', 'typed error'] as const)(
  'session-end (%s) replaces once before reconnect and coalesces duplicate signals',
  async (trigger) => {
    asks.instances.length = 0;
    asks.signals.length = 0;
    const first = {
      deviceId: 'device',
      keys: { sign: {}, signPublic: new Uint8Array(32) },
      remoteSession: {},
    } as unknown as Registration;
    const nextSession = {};
    const second = { ...first, remoteSession: nextSession };
    const remote = {} as RemoteClient,
      replacementRemote = {} as RemoteClient;
    let release!: (session: object) => void;
    const reopenSession = vi.fn(
      () =>
        new Promise<object>((resolve) => {
          release = resolve;
        }),
    );
    const reconnect = vi.fn(async () => {
      const session = await reopenSession();
      expect(session).toBe(nextSession);
      return { registration: second, remote: replacementRemote };
    });
    const live = new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'space',
        revision: '1',
        owner: new Uint8Array(32),
        projects: [],
        projectPins: { names: [], automatic: true },
        pages: [],
      } as Bootstrap,
      first,
      {
        pageId: '10000000-0000-4000-8000-000000000001',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      remote,
      { reconnect },
    );
    try {
      await live.snapshot();
      live.subscribe(
        () => {},
        () => {},
      );
      const previous = asks.instances[0];
      const connection = connections.at(-1)!;
      expect(previous.options.remote).toBe(remote);
      const end = () => {
        if (trigger === 'callback') previous.options.sessionEnded?.();
        else
          connection.failed(
            trigger === 'message'
              ? new Error('Remote session ended')
              : new SessionEndedError('REMOTE_SESSION_ENDED'),
          );
      };
      end();
      end();
      expect(reconnect).toHaveBeenCalledExactlyOnceWith(first);
      expect(reopenSession).toHaveBeenCalledOnce();
      expect(previous.close).toHaveBeenCalledOnce();
      expect(connection.close).toHaveBeenCalledOnce();
      release(nextSession);
      await live.snapshot();
      expect(reconnect).toHaveBeenCalledOnce();
      expect(reopenSession).toHaveBeenCalledOnce();
      expect(live.registration).toBe(second);
      expect(asks.instances).toHaveLength(2);
      expect(asks.instances[1].options.remote).toBe(replacementRemote);
      await vi.waitFor(() => expect(asks.signals).toHaveLength(2));
      expect(asks.signals[0].aborted).toBe(true);
      expect(asks.signals[1].aborted).toBe(false);
    } finally {
      live.close();
    }
  },
);

it.each([
  ['evicted', new SessionEvictedError(8, 'https://example.test/remote/settings'), false],
  ['ended', new SessionEndedError('REMOTE_SESSION_ENDED'), true],
] as const)(
  'a closed mounted socket distinguishes %s from ordinary session end',
  async (_, reason, reopen) => {
    const registration = {
      deviceId: 'device',
      keys: { sign: {}, signPublic: new Uint8Array(32) },
    } as unknown as Registration;
    const remote = {
      listAgents: vi.fn(async () => {
        throw reason;
      }),
    } as unknown as RemoteClient;
    const reconnect = vi.fn(async () => ({ registration: { ...registration }, remote }));
    const live = new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'space',
        revision: '1',
        owner: new Uint8Array(32),
        projects: [],
        projectPins: { names: [], automatic: true },
        pages: [],
      } as Bootstrap,
      registration,
      {
        pageId: '10000000-0000-4000-8000-000000000001',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      remote,
      { reconnect },
    );
    const failed = vi.fn();
    try {
      await live.snapshot();
      live.subscribe(() => {}, failed);
      const before = connections.length;
      connections.at(-1)!.failed(new Error('Sync disconnected'));
      await vi.waitFor(() => expect(remote.listAgents).toHaveBeenCalledOnce());
      if (reopen) {
        await vi.waitFor(() => expect(reconnect).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(connections).toHaveLength(before + 1));
        expect(failed).not.toHaveBeenCalled();
      } else {
        await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
        expect(failed.mock.calls[0][0]).toBe(reason);
        expect(reconnect).not.toHaveBeenCalled();
        expect(connections).toHaveLength(before);
      }
    } finally {
      live.close();
    }
  },
);

it('mounted ownership loss closes the Ask controller, observer and tunnel without session recovery', async () => {
  asks.instances.length = 0;
  asks.signals.length = 0;
  const lifetime = new AbortController();
  const reconnect = vi.fn();
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    {
      deviceId: 'device',
      keys: { sign: {}, signPublic: new Uint8Array(32) },
    } as unknown as Registration,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
    lifetime.signal,
    {} as RemoteClient,
    { reconnect },
  );
  try {
    await live.snapshot();
    live.subscribe(
      () => {},
      () => {},
    );
    const controller = asks.instances[0],
      connection = connections.at(-1)!;
    expect(asks.signals).toHaveLength(1);
    lifetime.abort();
    expect(asks.signals[0].aborted).toBe(true);
    expect(controller.close).toHaveBeenCalledOnce();
    expect(connection.close).toHaveBeenCalledOnce();
    controller.options.sessionEnded?.();
    connection.failed(new Error('Sync disconnected'));
    expect(reconnect).not.toHaveBeenCalled();
    expect(asks.instances).toHaveLength(1);
  } finally {
    live.close();
  }
});

it('only a typed fresh-session refusal uses bounded reload after stopping Live, Ask and observation', async () => {
  const registration = {
    deviceId: 'device',
    keys: { sign: {}, signPublic: new Uint8Array(32) },
  } as unknown as Registration;
  let connection: (typeof connections)[number];
  let ask: (typeof asks.instances)[number];
  let signal: AbortSignal;
  const recover = vi.fn(async () => {
    expect(connection.close).toHaveBeenCalledOnce();
    expect(ask.close).toHaveBeenCalledOnce();
    expect(signal.aborted).toBe(true);
    return false;
  });
  const reconnect = vi.fn(async () => {
    expect(connection.close).toHaveBeenCalledOnce();
    expect(ask.close).toHaveBeenCalledOnce();
    expect(signal.aborted).toBe(true);
    throw new SessionEndedError('REMOTE_SESSION_ENDED');
  });
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    registration,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
    undefined,
    {} as RemoteClient,
    { reconnect, recover },
  );
  const failed = vi.fn();
  live.subscribe(() => {}, failed);
  await live.snapshot();
  connection = connections.at(-1)!;
  ask = asks.instances.at(-1)!;
  signal = asks.signals.at(-1)!;
  expect(await live.reconnect()).toBe(false);
  expect(failed).toHaveBeenLastCalledWith(new Error(text.reconnectFailed));
  expect(await live.reconnect()).toBe(false);
  expect(recover).toHaveBeenCalledOnce();
  expect(reconnect).toHaveBeenCalledOnce();
});

it('remembers only accepted fold titles under the exact admission registration', async () => {
  connections.length = 0;
  asks.project.mockResolvedValue([]);
  const registration = { deviceId: 'device' } as Registration;
  const rememberTitle = vi.fn(async () => {});
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    registration,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
    undefined,
    null,
    { reconnect: async () => ({ registration, remote: null }), rememberTitle },
  );
  try {
    await live.snapshot();
    expect(rememberTitle).toHaveBeenCalledWith(
      '10000000-0000-4000-8000-000000000001',
      'Page',
      registration,
    );
    connections.at(-1)!.publish({ source: 'renamed source', title: 'Renamed' });
    expect((await live.snapshot()).title).toBe('Renamed');
    expect(rememberTitle).toHaveBeenLastCalledWith(
      '10000000-0000-4000-8000-000000000001',
      'Renamed',
      registration,
    );
    asks.project.mockRejectedValueOnce(new Error('Rejected own evidence'));
    connections.at(-1)!.publish({ source: 'rejected', title: 'Do not cache' });
    await live.snapshot();
    expect(rememberTitle).not.toHaveBeenCalledWith(
      '10000000-0000-4000-8000-000000000001',
      'Do not cache',
      registration,
    );
  } finally {
    live.close();
  }
});

it.each(['send', 'operation'] as const)(
  'a returned %s eviction survives opaque socket close before the Ask page callback',
  async (method) => {
    class RefusalError extends Error {
      constructor(readonly code: string) {
        super(code);
      }
    }
    const operationId = '00000000-0000-4000-8000-000000000009';
    const ops = {
      listAgents: vi.fn(async () => {
        throw new RefusalError('REMOTE_SESSION_ENDED');
      }),
      send: vi.fn(async () => ({
        state: 'refused' as const,
        operationId,
        reason: 'REMOTE_SESSION_EVICTED',
        limit: 8,
        settingsUrl: 'https://example.test/remote/settings',
      })),
      operation: vi.fn(async () => ({
        state: 'refused' as const,
        operationId,
        reason: 'REMOTE_SESSION_EVICTED',
        limit: 8,
        settingsUrl: 'https://example.test/remote/settings',
      })),
      result: vi.fn(async () => ({ state: 'pending' as const })),
    };
    const remote = await createRemoteClient(
      new URL('https://example.test/colab/'),
      { RefusalError, operations: () => ops },
      { sessionId: operationId, serverTimeMs: Date.now(), grantRevision: 1, expiresAtMs: null },
    );
    const registration = {
      deviceId: 'device',
      keys: { sign: {}, signPublic: new Uint8Array(32) },
    } as unknown as Registration;
    const reconnect = vi.fn(async () => ({ registration, remote }));
    const live = new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'space',
        revision: '1',
        owner: new Uint8Array(32),
        projects: [],
        projectPins: { names: [], automatic: true },
        pages: [],
      } as Bootstrap,
      registration,
      {
        pageId: '10000000-0000-4000-8000-000000000001',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      remote,
      { reconnect },
    );
    const failed = vi.fn();
    try {
      await live.snapshot();
      live.subscribe(() => {}, failed);
      const connection = connections.at(-1)!;
      if (method === 'send')
        await remote.send({ operationId, agentId: operationId, message: 'exact' });
      else await remote.operation(operationId);
      connection.failed(new Error('Sync disconnected'));
      await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
      expect(failed.mock.calls[0][0]).toBeInstanceOf(SessionEvictedError);
      expect(failed.mock.calls[0][0]).toMatchObject({
        limit: 8,
        settingsUrl: 'https://example.test/remote/settings',
      });
      connection.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      connection.failed(new Error('Sync disconnected'));
      expect(reconnect).not.toHaveBeenCalled();
      expect(ops.listAgents).not.toHaveBeenCalled();
      expect(ops.send).toHaveBeenCalledTimes(method === 'send' ? 1 : 0);
      expect(ops.operation).toHaveBeenCalledTimes(method === 'operation' ? 1 : 0);
    } finally {
      live.close();
    }
  },
);

/** Models adapter-normalized errors and Remote's last-transport completion;
 * it does not verify a signed Remote response or run a real mounted socket. */
function heldResync(registration?: Registration, existingRemote?: RemoteClient) {
  let release!: (value: PageView) => void;
  let reject!: (error: Error) => void;
  let constructed!: () => void;
  const ready = new Promise<PageView>((resolve, fail) => {
    release = resolve;
    reject = fail;
  });
  const created = new Promise<void>((resolve) => {
    constructed = resolve;
  });
  const first =
    registration ??
    ({
      deviceId: 'device',
      keys: { sign: {}, signPublic: new Uint8Array(32) },
      remoteSession: {},
    } as unknown as Registration);
  const second: Registration = { ...first, remoteSession: {} };
  const remote =
    existingRemote ??
    ({
      listAgents: vi.fn(async () => []),
      send: vi.fn(),
      operation: vi.fn(),
    } as unknown as RemoteClient);
  const reconnect = vi.fn(async () => ({ registration: second, remote }));
  const recover = vi.fn(async () => false);
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    first,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
    undefined,
    remote,
    { reconnect, recover },
  );
  const failed = vi.fn();
  live.subscribe(() => {}, failed);
  return {
    live,
    first,
    second,
    remote,
    reconnect,
    recover,
    failed,
    ready,
    created,
    constructed,
    release,
    reject,
  };
}

function expectNoRecoveryMutations(remote: RemoteClient) {
  expect(remote.send).not.toHaveBeenCalled();
  expect(remote.operation).not.toHaveBeenCalled();
  expect(mutations.submitOwn).not.toHaveBeenCalled();
  expect(mutations.submitOwnRecords).not.toHaveBeenCalled();
  expect(mutations.submitRecords).not.toHaveBeenCalled();
}

it('last old transport completion admits one typed session replacement while resync readiness is held', async () => {
  const h = heldResync();
  let oldSessionEnded = false;
  try {
    await h.live.snapshot();
    const old = connections.at(-1)!;
    const oldAsk = asks.instances.at(-1)!;
    expect(oldAsk.options.current?.()).toBe(h.live.ask);
    old.close.mockImplementation(() => {
      oldSessionEnded = true;
    });
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    old.failed(new Error('RESYNC_REQUIRED'));
    await h.created;
    expect(oldSessionEnded).toBe(true);
    expect(h.live.registration).toBe(h.first);
    const pendingAsk = asks.instances.at(-1)!;
    // A send that still holds the closed binding finds the one that replaced it.
    expect(pendingAsk).not.toBe(oldAsk);
    expect(oldAsk.options.current?.()).toBe(pendingAsk);
    pendingAsk.options.sessionEnded?.();
    pendingAsk.options.sessionEnded?.();
    expectNoRecoveryMutations(h.remote);
    expect(h.reconnect).toHaveBeenCalledExactlyOnceWith(h.first);
    h.release({ source: 'verified', title: 'Page' });
    await h.live.snapshot();
    expect(h.live.registration).toBe(h.second);
    expect(h.reconnect).toHaveBeenCalledOnce();
    expect(h.failed).not.toHaveBeenCalled();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    h.release({ source: 'verified', title: 'Page' });
  }
});

it('keeps the owner controls while the page catches up, and then takes the new answer', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    expect(h.live.canWork()).toBe(true);
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    connections.at(-1)!.failed(new Error('RESYNC_REQUIRED'));
    await h.created;
    const next = connections.at(-1)!;
    next.admission.ownerDevice = () => false;
    expect(h.live.canWork()).toBe(true);
    h.release({ source: 'verified', title: 'Page' });
    await h.live.snapshot();
    expect(h.live.canWork()).toBe(false);
  } finally {
    h.live.close();
    h.release({ source: 'verified', title: 'Page' });
  }
});

it('another live old transport keeps its admitted Session during a held same-session resync', async () => {
  const h = heldResync();
  let other: ReturnType<typeof heldResync> | undefined;
  let oldTransports = 2;
  try {
    await h.live.snapshot();
    const old = connections.at(-1)!;
    const oldAsk = asks.instances.at(-1)!;
    other = heldResync(h.first, h.remote);
    await other.live.snapshot();
    const otherConnection = connections.at(-1)!;
    old.close.mockImplementation(() => {
      oldTransports--;
    });
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    old.failed(new Error('RESYNC_REQUIRED'));
    await h.created;
    expect(oldTransports).toBe(1);
    oldAsk.options.sessionEnded?.();
    oldAsk.options.sessionEnded?.();
    expect(h.reconnect).not.toHaveBeenCalled();
    expect(otherConnection.close).not.toHaveBeenCalled();
    h.release({ source: 'verified', title: 'Page' });
    await h.live.snapshot();
    expect(h.live.registration).toBe(h.first);
    expect(h.reconnect).not.toHaveBeenCalled();
    expect(otherConnection.close).not.toHaveBeenCalled();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    other?.live.close();
    h.release({ source: 'verified', title: 'Page' });
  }
});

it.each([
  ['eviction', new SessionEvictedError(8, 'https://example.test/remote/settings')],
  ['unknown', new Error('unverified directory failure')],
] as const)(
  'a %s fault during held replacement fails closed without replacing the Session',
  async (_, error) => {
    const h = heldResync();
    try {
      await h.live.snapshot();
      const old = connections.at(-1)!;
      connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
      old.failed(new Error('RESYNC_REQUIRED'));
      await h.created;
      if (error instanceof SessionEvictedError)
        asks.instances.at(-1)!.options.sessionEnded?.(error);
      else connections.at(-1)!.failed(error);
      expectNoRecoveryMutations(h.remote);
      expect(h.failed).toHaveBeenCalledExactlyOnceWith(error);
      expect(h.reconnect).not.toHaveBeenCalled();
      expect(h.live.registration).toBe(h.first);
    } finally {
      h.live.close();
      h.release({ source: 'verified', title: 'Page' });
    }
  },
);

it('stale old Ask session-end callbacks cannot replace a ready current controller', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    const old = connections.at(-1)!;
    const oldAsk = asks.instances.at(-1)!;
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    old.failed(new Error('RESYNC_REQUIRED'));
    await h.created;
    h.release({ source: 'verified', title: 'Page' });
    await h.live.snapshot();
    oldAsk.options.sessionEnded?.();
    oldAsk.options.sessionEnded?.();
    expectNoRecoveryMutations(h.remote);
    expect(h.reconnect).not.toHaveBeenCalled();
  } finally {
    h.live.close();
  }
});

it('disposal while replacement readiness is held ignores duplicate session-end and late readiness', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    const old = connections.at(-1)!;
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    old.failed(new Error('RESYNC_REQUIRED'));
    await h.created;
    const pending = connections.at(-1)!;
    const ask = asks.instances.at(-1)!;
    h.live.close();
    ask.options.sessionEnded?.();
    ask.options.sessionEnded?.();
    h.release({ source: 'verified', title: 'Page' });
    await h.live.snapshot().catch(() => {});
    expect(pending.close).toHaveBeenCalledOnce();
    expect(h.reconnect).not.toHaveBeenCalled();
    expect(h.failed).not.toHaveBeenCalled();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    h.release({ source: 'verified', title: 'Page' });
  }
});

it.each(['resolve', 'reject'] as const)(
  'superseded open %s/publication/finalization cannot clear or block a held fresh open',
  async (completion) => {
    const h = heldResync();
    let freshRelease!: (value: PageView) => void;
    let freshConstructed!: () => void;
    const freshReady = new Promise<PageView>((resolve) => {
      freshRelease = resolve;
    });
    const freshCreated = new Promise<void>((resolve) => {
      freshConstructed = resolve;
    });
    const seen: string[] = [];
    try {
      await h.live.snapshot();
      h.live.subscribe(
        (value) => seen.push(value.source),
        () => {},
      );
      const old = connections.at(-1)!;
      connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
      old.failed(new Error('RESYNC_REQUIRED'));
      await h.created;
      const retired = connections.at(-1)!;
      const retiredOpen = h.live.snapshot().catch(() => null);
      const oldAsk = asks.instances.at(-1)!;
      connectionPlans.push({ ready: freshReady, constructed: freshConstructed, closed: () => {} });
      oldAsk.options.sessionEnded?.();
      await freshCreated;
      const fresh = connections.at(-1)!;
      expect(retired.close).toHaveBeenCalledOnce();
      expect(h.reconnect).toHaveBeenCalledExactlyOnceWith(h.first);
      const signals = asks.signals.length;
      retired.publish({ source: 'stale old source', title: 'Stale' });
      if (completion === 'resolve') h.release({ source: 'stale old source', title: 'Stale' });
      else h.reject(new Error('late superseded rejection'));
      await retiredOpen;
      expect(seen).not.toContain('stale old source');
      expect(h.failed).not.toHaveBeenCalled();
      expect(asks.signals).toHaveLength(signals);
      oldAsk.options.sessionEnded?.();
      retired.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      expect(h.reconnect).toHaveBeenCalledOnce();
      fresh.publish({ source: 'fresh admitted source', title: 'Fresh' });
      freshRelease({ source: 'fresh admitted source', title: 'Fresh' });
      expect((await h.live.snapshot()).source).toBe('fresh admitted source');
      expect(h.live.registration).toBe(h.second);
      expectNoRecoveryMutations(h.remote);
    } finally {
      h.live.close();
      h.release({ source: 'unused', title: 'Unused' });
      freshRelease?.({ source: 'unused', title: 'Unused' });
    }
  },
);

it('replacement owner rejection is terminal with no second session attempt or mutation replay', async () => {
  const h = heldResync();
  let rejectOwner!: (error: Error) => void;
  const ownerReady = new Promise<never>((_, reject) => {
    rejectOwner = reject;
  });
  h.reconnect.mockImplementation(() => ownerReady);
  try {
    await h.live.snapshot();
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    const error = new Error('replacement registration rejected');
    rejectOwner(error);
    await expect(h.live.snapshot()).rejects.toBe(error);
    expect(h.failed).toHaveBeenCalledExactlyOnceWith(error);
    expect(h.reconnect).toHaveBeenCalledOnce();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
  }
});

it('a current end during already-replacing readiness is terminal, and late ready/publish cannot restore it', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await h.created;
    const pending = connections.at(-1)!;
    const ask = asks.instances.at(-1)!;
    ask.options.sessionEnded?.();
    ask.options.sessionEnded?.();
    expect(h.failed).toHaveBeenCalledOnce();
    expect(h.reconnect).toHaveBeenCalledOnce();
    pending.publish({ source: 'late blocked source', title: 'Late' });
    h.release({ source: 'late blocked source', title: 'Late' });
    await expect(h.live.snapshot()).rejects.toThrow();
    expect(h.failed).toHaveBeenCalledOnce();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    h.release({ source: 'unused', title: 'Unused' });
  }
});

it('session end without an existing replacement owner is terminal', async () => {
  const h = heldResync();
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    h.first,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
    undefined,
    h.remote,
  );
  const failed = vi.fn();
  try {
    await h.live.snapshot();
    await live.snapshot();
    live.subscribe(() => {}, failed);
    const count = connections.length;
    asks.instances.at(-1)!.options.sessionEnded?.();
    expect(failed).toHaveBeenCalledOnce();
    expect(connections).toHaveLength(count);
    expect(h.reconnect).not.toHaveBeenCalled();
    expectNoRecoveryMutations(h.remote);
  } finally {
    live.close();
    h.live.close();
  }
});

it('late old-session diagnosis cannot evict or reopen a held fresh attempt', async () => {
  const h = heldResync();
  let rejectDiagnosis!: (error: Error) => void;
  const diagnosis = new Promise<never>((_, reject) => {
    rejectDiagnosis = reject;
  });
  vi.mocked(h.remote.listAgents).mockImplementation(() => diagnosis);
  try {
    await h.live.snapshot();
    const old = connections.at(-1)!;
    old.failed(new Error('Sync disconnected'));
    old.failed(new Error('Sync disconnected'));
    expect(h.remote.listAgents).toHaveBeenCalledOnce();
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    asks.instances.at(-1)!.options.sessionEnded?.();
    await h.created;
    rejectDiagnosis(new SessionEvictedError(8, 'https://example.test/remote/settings'));
    await diagnosis.catch(() => {});
    expect(h.failed).not.toHaveBeenCalled();
    expect(h.reconnect).toHaveBeenCalledOnce();
    h.release({ source: 'verified', title: 'Page' });
    await h.live.snapshot();
    expect(h.live.registration).toBe(h.second);
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    h.release({ source: 'unused', title: 'Unused' });
  }
});

it('disposed pending owner reconnect cannot install its late Registration or Connection', async () => {
  const h = heldResync();
  let releaseOwner!: (value: { registration: Registration; remote: RemoteClient }) => void;
  const ownerReady = new Promise<{ registration: Registration; remote: RemoteClient }>(
    (resolve) => {
      releaseOwner = resolve;
    },
  );
  h.reconnect.mockImplementation(() => ownerReady);
  try {
    await h.live.snapshot();
    const count = connections.length;
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    const pending = h.live.snapshot();
    h.live.close();
    releaseOwner({ registration: h.second, remote: h.remote });
    await expect(pending).rejects.toThrow();
    expect(h.live.registration).toBe(h.first);
    expect(connections).toHaveLength(count);
    expect(h.reconnect).toHaveBeenCalledOnce();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
  }
});

it('a lost connection is reported although Remote never says why (#8174)', async () => {
  const h = heldResync();
  vi.mocked(h.remote.listAgents).mockImplementation(() => new Promise<never>(() => {}));
  try {
    await h.live.snapshot();
    const disconnected = new Error('Sync disconnected');
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    vi.useFakeTimers();
    connections.at(-1)!.failed(disconnected);
    await vi.advanceTimersByTimeAsync(5_000);
    // It tries the same session once more, and then the page is told.
    await h.created;
    expect(h.failed).not.toHaveBeenCalled();
    const retry = connections.at(-1)!;
    h.reject(disconnected);
    retry.failed(disconnected);
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.failed).toHaveBeenCalledOnce();
    expect(h.failed.mock.calls[0]![0]).toBeInstanceOf(RecoveryRequiredError);
    expect(h.reconnect).not.toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
    h.live.close();
  }
});

/** Reproduces Connection.close ordering: ready rejects before failed is called. */
async function pendingSocketClose(replacing = false) {
  const h = heldResync();
  let resolveRead!: (rows: Awaited<ReturnType<RemoteClient['listAgents']>>) => void;
  let rejectRead!: (error: Error) => void;
  const read = new Promise<Awaited<ReturnType<RemoteClient['listAgents']>>>((resolve, reject) => {
    resolveRead = resolve;
    rejectRead = reject;
  });
  vi.mocked(h.remote.listAgents).mockImplementation(() => read);
  await h.live.snapshot();
  connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
  connections
    .at(-1)!
    .failed(
      replacing ? new SessionEndedError('REMOTE_SESSION_ENDED') : new Error('RESYNC_REQUIRED'),
    );
  await h.created;
  const pending = connections.at(-1)!;
  const rejected = h.live.snapshot().catch((error: unknown) => error);
  const disconnected = new Error('Sync disconnected');
  h.reject(disconnected);
  pending.failed(disconnected);
  return { ...h, pending, rejected, disconnected, read, resolveRead, rejectRead };
}

it.each(['ended', 'evicted', 'unknown', 'valid'] as const)(
  'pending same-session ready rejection keeps the exact old-session diagnosis until %s',
  async (outcome) => {
    const h = await pendingSocketClose();
    try {
      expect(h.remote.listAgents).toHaveBeenCalledOnce();
      expect(await h.rejected).toBe(h.disconnected);
      expect(h.failed).not.toHaveBeenCalled();
      expect(h.reconnect).not.toHaveBeenCalled();
      h.pending.failed(h.disconnected);
      expect(h.remote.listAgents).toHaveBeenCalledOnce();
      const reason =
        outcome === 'evicted'
          ? new SessionEvictedError(8, 'https://example.test/remote/settings')
          : outcome === 'ended'
            ? new SessionEndedError('REMOTE_SESSION_ENDED')
            : new Error('unverified read failure');
      if (outcome === 'valid') h.resolveRead([]);
      else h.rejectRead(reason);
      await h.read.catch(() => []);
      if (outcome === 'ended') {
        expect(h.reconnect).toHaveBeenCalledExactlyOnceWith(h.first);
        await h.live.snapshot();
        expect(h.live.registration).toBe(h.second);
        expect(h.failed).not.toHaveBeenCalled();
      } else {
        expect(h.failed).toHaveBeenCalledOnce();
        if (outcome === 'evicted') expect(h.failed.mock.calls[0][0]).toBe(reason);
        else {
          expect(h.failed.mock.calls[0][0]).toBeInstanceOf(RecoveryRequiredError);
          expect(h.failed.mock.calls[0][0].cause).toBe(h.disconnected);
        }
        expect(h.reconnect).not.toHaveBeenCalled();
        expect(h.live.registration).toBe(h.first);
      }
      expectNoRecoveryMutations(h.remote);
    } finally {
      h.live.close();
      h.resolveRead([]);
    }
  },
);

it.each(['superseded', 'disposed'] as const)(
  'late pending-socket diagnosis is ignored after its owner is %s',
  async (state) => {
    const h = await pendingSocketClose();
    try {
      expect(h.remote.listAgents).toHaveBeenCalledOnce();
      await h.rejected;
      if (state === 'disposed') h.live.close();
      else {
        asks.instances.at(-1)!.options.sessionEnded?.();
        await h.live.snapshot();
        expect(h.live.registration).toBe(h.second);
      }
      h.rejectRead(new SessionEvictedError(8, 'https://example.test/remote/settings'));
      await h.read.catch(() => []);
      expect(h.failed).not.toHaveBeenCalled();
      expect(h.reconnect).toHaveBeenCalledTimes(state === 'disposed' ? 0 : 1);
      expectNoRecoveryMutations(h.remote);
    } finally {
      h.live.close();
      h.resolveRead([]);
    }
  },
);

it('already-replacing ready rejection offers explicit recovery without an old-session diagnosis or recursive replacement', async () => {
  const h = await pendingSocketClose(true);
  try {
    expect(await h.rejected).toBe(h.disconnected);
    expect(h.remote.listAgents).not.toHaveBeenCalled();
    expect(h.failed).toHaveBeenCalledOnce();
    expect(h.failed.mock.calls[0][0]).toBeInstanceOf(RecoveryRequiredError);
    expect(h.failed.mock.calls[0][0].cause).toBe(h.disconnected);
    expect(h.reconnect).toHaveBeenCalledOnce();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    h.resolveRead([]);
  }
});

it('a serve that asks for a fresh catch-up while the tab reconnects never ends the page (#8348)', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    connections.at(-1)!.failed(new Error('Fresh membership catchup required'));
    await h.created;
    const asked = new Error('RESYNC_REQUIRED');
    h.reject(asked);
    connections.at(-1)!.failed(asked);
    await expect(h.live.snapshot()).rejects.toBe(asked);
    expect(h.failed).toHaveBeenCalledOnce();
    expect(h.failed.mock.calls[0][0]).toBeInstanceOf(RecoveryRequiredError);
    expect(h.failed.mock.calls[0][0].cause).toBe(asked);
    expect(await h.live.reconnect()).toBe(true);
    expect((await h.live.snapshot()).source).toBe('verified');
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
  }
});

it('a block batch that a cut kept from the page waits for a page that comes back later', async () => {
  const h = heldResync();
  saves.blocks.mockImplementation(async (_connection, operationId: string) => ({
    operationId,
    state: 'committed',
    revision: 'v1:revision',
    appliedThrough: { streamId: 'serve-writer', seq: 7n },
  }));
  try {
    await h.live.snapshot();
    const first = connections.at(-1)!;
    streams.heads.set(first, 7n);
    streams.next = 7n;
    unseen.undrawn.add(first);
    let shown = false;
    const batch = h.live.blocks([]).then(() => (shown = true));
    await vi.waitFor(() => expect(saves.blocks).toHaveBeenCalledOnce());
    // The connection that should replace it does not open either.
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    first.failed(new Error(SYNC_DISCONNECTED));
    await h.created;
    const cut = new Error(SYNC_DISCONNECTED);
    h.reject(cut);
    connections.at(-1)!.failed(cut);
    await expect(h.live.snapshot()).rejects.toBe(cut);
    expect(h.failed.mock.calls[0]![0]).toBeInstanceOf(RecoveryRequiredError);
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(shown).toBe(false);
    expect(await h.live.reconnect()).toBe(true);
    await batch;
  } finally {
    streams.next = 0n;
    unseen.undrawn.clear();
    saves.blocks.mockReset();
    h.live.close();
  }
});

it('explicit in-place recovery coalesces clicks, keeps failed retries read-only and restores one writer', async () => {
  const h = heldResync();
  const network = new TypeError('Failed to fetch');
  h.reconnect.mockRejectedValueOnce(network);
  let rejectReplacement!: (error: Error) => void;
  const replacement = new Promise<never>((_, reject) => {
    rejectReplacement = reject;
  });
  try {
    await h.live.snapshot();
    const current = connections.at(-1)!;
    const writer = writers.at(-1)!;
    const ask = asks.instances.at(-1)!;
    current.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await expect(h.live.snapshot()).rejects.toMatchObject({ cause: network });
    expect(h.failed).toHaveBeenCalledOnce();
    expect(h.failed.mock.calls[0][0]).toBeInstanceOf(RecoveryRequiredError);
    expect(h.live.registration).toBe(h.first);
    h.reconnect.mockImplementationOnce(() => replacement);
    const one = h.live.reconnect();
    const two = h.live.reconnect();
    expect(one).toBe(two);
    await vi.waitFor(() => expect(h.reconnect).toHaveBeenCalledTimes(2));
    await expect(h.live.edit('unadmitted edit', 'verified')).rejects.toThrow(
      'Page editing unavailable',
    );
    expect(current.close).toHaveBeenCalledOnce();
    expect(ask.close).toHaveBeenCalledOnce();
    expect(writer.close).toHaveBeenCalled();
    expect(writers.at(-1)).toBe(writer);
    expectNoRecoveryMutations(h.remote);
    rejectReplacement(new TypeError('Failed to fetch'));
    expect(await one).toBe(false);
    expect(h.failed).toHaveBeenCalledTimes(2);
    expect(h.failed.mock.calls[1][0]).toBeInstanceOf(RecoveryRequiredError);
    expect(h.live.registration).toBe(h.first);
    expect(await h.live.reconnect()).toBe(true);
    expect(h.reconnect).toHaveBeenCalledTimes(3);
    expect(h.recover).not.toHaveBeenCalled();
    expect(h.live.registration).toBe(h.second);
    expect(writers.at(-1)).not.toBe(writer);
    expect(writers.at(-1)!.key).toBe(writer.key);
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
  }
});

// Remote's typed refusal of a bounded re-admission (R2) decides whether the page waits or ends.
it.each(['unreachable', 'unconfirmed', 'transient'] as const)(
  'a fresh open refused as %s keeps the page waiting for a silent retry',
  async (reason) => {
    const h = heldResync();
    const refusal = new ReopenFailedError(reason);
    h.reconnect.mockRejectedValueOnce(refusal);
    try {
      await h.live.snapshot();
      connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
      expect(h.failed).toHaveBeenCalledOnce();
      expect(h.failed.mock.calls[0][0]).toBeInstanceOf(RecoveryRequiredError);
      expect(h.failed.mock.calls[0][0].cause).toBe(refusal);
    } finally {
      h.live.close();
    }
  },
);

// The door's mount answers for an extension that is restarting (#2929): not a verdict on the device.
it.each([404, 502, 503, 504])(
  'a fresh open the mount refuses with %s keeps the page waiting for a silent retry',
  async (status) => {
    const h = heldResync();
    const refusal = new AdmissionRefusedError(status, '');
    h.reconnect.mockRejectedValueOnce(refusal);
    try {
      await h.live.snapshot();
      connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
      expect(h.failed).toHaveBeenCalledOnce();
      expect(h.failed.mock.calls[0][0]).toBeInstanceOf(RecoveryRequiredError);
      expect(h.failed.mock.calls[0][0].cause).toBe(refusal);
    } finally {
      h.live.close();
    }
  },
);

it('a fresh open the extension refuses as DENIED is not a wait: the finite readmission decides', async () => {
  const h = heldResync();
  const refusal = new AdmissionRefusedError(403, '{"code":"DENIED"}', 'DENIED');
  h.reconnect.mockRejectedValueOnce(refusal);
  try {
    await h.live.snapshot();
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await expect(h.live.snapshot()).rejects.toBe(refusal);
    expect(h.failed.mock.calls[0][0]).toBe(refusal);
  } finally {
    h.live.close();
  }
});

it.each(['unpaired', 'mismatch', 'revoked', 'expired', 'capacity'] as const)(
  'a fresh open refused as %s ends the page and keeps the typed reason',
  async (reason) => {
    const h = heldResync();
    const refusal = new ReopenFailedError(reason);
    h.reconnect.mockRejectedValueOnce(refusal);
    try {
      await h.live.snapshot();
      connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      await expect(h.live.snapshot()).rejects.toBe(refusal);
      expect(h.failed).toHaveBeenCalledOnce();
      expect(h.failed.mock.calls[0][0]).toBe(refusal);
    } finally {
      h.live.close();
    }
  },
);

it.each(['REMOTE_CLOSED', 'REMOTE_GRANT_CHANGED', 'REMOTE_SERVE_STOPPED'])(
  'a signed %s replaces the Session once, silently, instead of ending the page',
  async (code) => {
    const h = heldResync();
    try {
      await h.live.snapshot();
      connections.at(-1)!.failed(new Error(code));
      await h.live.snapshot();
      expect(h.reconnect).toHaveBeenCalledExactlyOnceWith(h.first);
      expect(h.live.registration).toBe(h.second);
      expect(h.failed).not.toHaveBeenCalled();
    } finally {
      h.live.close();
    }
  },
);

it('a failed writer replacement remains terminal and retires the admitted Connection without reload', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    h.reconnect.mockRejectedValueOnce(new TypeError('Failed to fetch'));
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
    const error = new Error('Writer unavailable');
    writerFailures.push(error);
    expect(await h.live.reconnect()).toBe(false);
    expect(h.failed.mock.calls.at(-1)![0]).toBe(error);
    expect(connections.at(-1)!.close).toHaveBeenCalledOnce();
    expect(await h.live.reconnect()).toBe(false);
    expect(h.recover).not.toHaveBeenCalled();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    writerFailures.length = 0;
  }
});

it('a fresh typed session refusal alone permits a successful reload fallback without restoring a writer', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    const writer = writers.at(-1)!;
    h.reconnect.mockRejectedValueOnce(new TypeError('Failed to fetch'));
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
    h.reconnect.mockRejectedValueOnce(new SessionEndedError('REMOTE_SESSION_ENDED'));
    h.recover.mockResolvedValueOnce(true);
    expect(await h.live.reconnect()).toBe(true);
    expect(h.recover).toHaveBeenCalledOnce();
    expect(writers.at(-1)).toBe(writer);
    expect(await h.live.reconnect()).toBe(false);
    expect(h.reconnect).toHaveBeenCalledTimes(2);
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
  }
});

it.each(['disposed', 'evicted'] as const)(
  'a %s replacement during verified publication cannot report explicit recovery success',
  async (state) => {
    const h = heldResync();
    try {
      await h.live.snapshot();
      const oldWriter = writers.at(-1)!;
      let armed = false;
      h.live.subscribe(
        () => {
          if (!armed || writers.at(-1) === oldWriter) return;
          armed = false;
          if (state === 'disposed') h.live.close();
          else connections.at(-1)!.failed(new SessionEvictedError(8));
        },
        () => {},
      );
      h.reconnect.mockRejectedValueOnce(new TypeError('Failed to fetch'));
      connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
      armed = true;
      expect(await h.live.reconnect()).toBe(false);
      expect(h.recover).not.toHaveBeenCalled();
      expect(connections.at(-1)!.close).toHaveBeenCalledOnce();
      expectNoRecoveryMutations(h.remote);
    } finally {
      h.live.close();
    }
  },
);

it('an admitted fresh-session end preserves its typed readiness refusal for the reload fallback', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    h.reconnect.mockRejectedValueOnce(new TypeError('Failed to fetch'));
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
    connectionPlans.push({
      ready: h.ready,
      constructed: h.constructed,
      closed: (error) => h.reject(error!),
    });
    h.recover.mockResolvedValueOnce(true);
    const attempt = h.live.reconnect();
    await h.created;
    const pending = connections.at(-1)!;
    asks.instances.at(-1)!.options.sessionEnded?.();
    const failure = h.failed.mock.calls.at(-1)![0];
    expect(failure).toBeInstanceOf(RecoveryRequiredError);
    expect(failure.cause).toBeInstanceOf(SessionEndedError);
    expect(pending.close).toHaveBeenCalledExactlyOnceWith(failure.cause);
    expect(await attempt).toBe(true);
    expect(h.recover).toHaveBeenCalledOnce();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    h.release({ source: 'unused', title: 'Unused' });
  }
});

it('a typed fresh refusal keeps recovery visible during its fallback and a failed fallback stays retryable', async () => {
  const h = heldResync();
  let rejectFallback!: (error: Error) => void;
  const fallback = new Promise<boolean>((_, reject) => {
    rejectFallback = reject;
  });
  try {
    await h.live.snapshot();
    h.reconnect.mockRejectedValueOnce(new TypeError('Failed to fetch'));
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
    const refused = new SessionEndedError('REMOTE_SESSION_ENDED');
    h.reconnect.mockRejectedValueOnce(refused);
    h.recover.mockImplementationOnce(() => fallback);
    const attempt = h.live.reconnect();
    await vi.waitFor(() => expect(h.recover).toHaveBeenCalledOnce());
    expect(h.failed.mock.calls.at(-1)![0]).toBeInstanceOf(RecoveryRequiredError);
    expect(h.failed.mock.calls.at(-1)![0].cause).toBe(refused);
    await expect(h.live.edit('unadmitted edit', 'verified')).rejects.toThrow(
      'Page editing unavailable',
    );
    rejectFallback(new RecoveryRequiredError(new TypeError('Failed to fetch')));
    expect(await attempt).toBe(false);
    expect(h.failed.mock.calls.at(-1)![0]).toBeInstanceOf(RecoveryRequiredError);
    expect(await h.live.reconnect()).toBe(true);
    expect(h.reconnect).toHaveBeenCalledTimes(3);
    expect(h.recover).toHaveBeenCalledOnce();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
  }
});

it('explicit recovery keeps publication blocked until admitted catchup and ignores disposed readiness', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    h.reconnect.mockRejectedValueOnce(new TypeError('Failed to fetch'));
    connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
    await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
    const writer = writers.at(-1)!;
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    const recovering = h.live.reconnect();
    await h.created;
    const pending = connections.at(-1)!;
    await expect(h.live.edit('unadmitted edit', 'verified')).rejects.toThrow(
      'Page editing unavailable',
    );
    expect(writers.at(-1)).toBe(writer);
    h.live.close();
    h.release({ source: 'late', title: 'Late' });
    pending.publish({ source: 'late', title: 'Late' });
    expect(await recovering).toBe(false);
    expect(writers.at(-1)).toBe(writer);
    expect(h.recover).not.toHaveBeenCalled();
    expectNoRecoveryMutations(h.remote);
  } finally {
    h.live.close();
    h.release({ source: 'unused', title: 'Unused' });
  }
});

it.each([new Error('replacement registration rejected'), new SessionEvictedError(8)])(
  'an explicit non-session refusal remains terminal without reload: %s',
  async (error) => {
    const h = heldResync();
    try {
      await h.live.snapshot();
      h.reconnect.mockRejectedValueOnce(new TypeError('Failed to fetch'));
      connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      await expect(h.live.snapshot()).rejects.toBeInstanceOf(RecoveryRequiredError);
      h.reconnect.mockRejectedValueOnce(error);
      expect(await h.live.reconnect()).toBe(false);
      expect(h.failed.mock.calls.at(-1)![0]).toBe(error);
      expect(await h.live.reconnect()).toBe(false);
      expect(h.reconnect).toHaveBeenCalledTimes(2);
      expect(h.recover).not.toHaveBeenCalled();
      expectNoRecoveryMutations(h.remote);
    } finally {
      h.live.close();
    }
  },
);

it.each([
  new Error('replacement registration rejected'),
  new SessionEvictedError(8),
  new SessionEndedError('REMOTE_SESSION_ENDED'),
])(
  'a non-network replacement failure stays terminal without explicit recovery: %s',
  async (error) => {
    const h = heldResync();
    h.reconnect.mockRejectedValueOnce(error);
    try {
      await h.live.snapshot();
      connections.at(-1)!.failed(new SessionEndedError('REMOTE_SESSION_ENDED'));
      await expect(h.live.snapshot()).rejects.toBe(error);
      expect(h.failed).toHaveBeenCalledExactlyOnceWith(error);
      expect(await h.live.reconnect()).toBe(false);
      expect(h.recover).not.toHaveBeenCalled();
      expect(h.reconnect).toHaveBeenCalledOnce();
      expectNoRecoveryMutations(h.remote);
    } finally {
      h.live.close();
    }
  },
);

function openLive() {
  connections.length = 0;
  saves.save.mockReset();
  saves.status.mockReset();
  saves.work.mockReset();
  saves.batch.mockReset();
  saves.batchStatus.mockReset();
  return new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '10000000-0000-4000-8000-000000000001', epoch: '1', sharing: 'private' } as PageInfo,
  );
}
const committed = (operationId: string): SaveResult => ({
  operationId,
  state: 'committed',
  revision: '2',
});
const shows = (source: string) => ({ source, title: 'Page' }) as PageView;

it('shares read-only document trees without letting a listener change another view', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    const own = { writer: { threads: {}, messages: {}, intents: {}, replies: {} } };
    connections.at(-1)!.publish({
      ...shows('shared'),
      own,
      blocks: {
        a: {
          type: 'paragraph',
          parent: '',
          pos: 'a',
          props: {},
          text: { s: 'initial', marks: [] },
        },
      },
    });
    await vi.waitFor(async () => expect((await live.snapshot()).source).toBe('shared'));
    const views: PageView[] = [];
    for (let i = 0; i < 2; i++)
      live.subscribe(
        (view) => views.push(view),
        () => {},
      );
    const [first, second] = views;
    expect(first).not.toBe(second);
    expect(first!.own).toBe(own);
    expect(second!.own).toBe(own);
    expect(Reflect.set(own.writer.messages, 'injected', {})).toBe(false);
    expect(first!.blocks).toBe(second!.blocks);
    expect(Reflect.set(first!.blocks!.a!.text!, 's', 'changed')).toBe(false);
    expect(second!.blocks!.a).toMatchObject({ text: { s: 'initial' } });
    expect((await live.snapshot()).blocks!.a).toMatchObject({ text: { s: 'initial' } });
  } finally {
    live.close();
  }
});

it('a save resolves once the page shows the saved source, with one operation ID and no status request', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    saves.save.mockImplementation(async (connection, operationId) => {
      setTimeout(() => connection.publish(shows('<p>new</p>')), 20);
      return committed(operationId);
    });
    await live.edit('<p>new</p>', 'verified');
    expect(saves.save).toHaveBeenCalledOnce();
    expect(saves.save.mock.calls[0].slice(1)).toEqual([
      expect.stringMatching(/^[0-9a-f-]{36}$/),
      'verified',
      '<p>new</p>',
      undefined,
      [{ oldStart: 1, old: 'verified', new: '<p>new</p>' }],
    ]);
    expect(saves.status).not.toHaveBeenCalled();
  } finally {
    live.close();
  }
});

it.each(['saved', 'superseded'])(
  'a second whole-source save uses the published base after a delayed %s view',
  async (kind) => {
    const live = openLive();
    let release: (() => void) | undefined;
    try {
      await live.discussion.attachments.settle();
      const page = await live.snapshot();
      const draft = new SourceDraft(page);
      let latest = page.source;
      live.subscribe(
        (value) => {
          latest = value.source;
          draft.adoptUpdate(latest);
        },
        () => {},
      );
      saves.save.mockImplementation(async (connection, operationId, _base, source) => {
        connection.publish(shows(source));
        return committed(operationId);
      });
      // Hold the first commit between decoder admission and publication to the editor.
      asks.project.mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            release = () => resolve([]);
          }),
      );
      const save = async (source: string) => {
        draft.type(source);
        await live.edit(draft.read().text, draft.base);
        draft.landed(latest);
        return draft.base;
      };
      const first = 'a'.repeat(60 * 1024);
      const second = 'b'.repeat(100 * 1024);
      const saving = save(first);
      await vi.waitFor(() => expect(release).toBeDefined());
      expect(latest).toBe(page.source);
      const expected = kind === 'saved' ? first : first + ' later edit';
      if (kind === 'superseded') connections.at(-1)!.publish(shows(expected));
      release!();
      const base = await saving;
      expect(base === expected).toBe(true);
      await save(second);
      expect(saves.save.mock.calls[1][2] === expected).toBe(true);
      expect(draft.read().text === second).toBe(true);
      expect(draft.read().changed).toBe(false);
    } finally {
      release?.();
      live.close();
    }
  },
);

const lines = (count: number, mark = '') =>
  Array.from({ length: count }, (_, i) => `line ${i + 1}${mark}\n`).join('');

it('an edit of a source the page has moved past sends its hunks and resolves once the merged page shows', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    const base = lines(30);
    const draft = base.replace('line 5\n', 'mine\n');
    // Someone else changed line 25 meanwhile; the serve merges and names the result by digest.
    const merged = draft.replace('line 25\n', 'theirs\n');
    let shown = false;
    saves.save.mockImplementation(async (connection, operationId) => {
      setTimeout(() => connection.publish(shows(lines(30).replace('line 25\n', 'theirs\n'))), 10);
      setTimeout(() => {
        shown = true;
        connection.publish(shows(merged));
      }, 60);
      return {
        ...committed(operationId),
        merged: true,
        sourceSha256: encodeBinary(await digest(bytesOf(merged))),
      };
    });
    const outcome = await live.edit(draft, base);
    // Resolved only once the page shows the merged source, not when the first change arrived.
    expect(shown).toBe(true);
    expect(outcome).toEqual({ merged: true });
    expect(saves.save.mock.calls[0].slice(2, 4)).toEqual([base, draft]);
    expect(saves.save.mock.calls[0][5]).toEqual([
      {
        oldStart: 2,
        old: 'line 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\n',
        new: 'line 2\nline 3\nline 4\nmine\nline 6\nline 7\nline 8\n',
      },
    ]);
  } finally {
    live.close();
  }
});

it('a save whose reply was lost and that merged is shown by its revision, not waited for as the draft', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    const base = lines(30);
    const draft = base.replace('line 5\n', 'mine\n');
    saves.save.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    });
    // The record says committed and names a revision, not that the page merged: the page shows
    // a source the editor never held, and the revision is how the editor knows it is there.
    saves.status.mockImplementation(async (connection, operationId) => {
      connection.publish(shows(draft.replace('line 25\n', 'theirs\n')));
      return { ...committed(operationId), revision: 'v1:revision' };
    });
    const started = Date.now();
    await expect(live.edit(draft, base)).resolves.toEqual({ merged: false });
    expect(Date.now() - started).toBeLessThan(4000);
    expect(saves.save).toHaveBeenCalledOnce();
    expect(saves.status).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('a conflict names the first hunk that did not fit from the base the editor holds, and sends nothing again', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    const base = lines(40);
    const draft = base.replace('line 5\n', 'mine\n').replace('line 30\n', 'also mine\n');
    saves.save.mockResolvedValueOnce({
      operationId: 'x',
      state: 'rejected',
      code: 'COLAB_PATCH_CONFLICT',
      message: 'Hunk 2 does not match.',
      conflicts: [1],
    });
    const error = await live.edit(draft, base).catch((reason) => reason);
    expect(error).toBeInstanceOf(SaveConflict);
    // Hunk 2 is named by the line the editor changed, as numbered in the source it opened.
    expect(error).toMatchObject({ count: 1, first: { line: 30, excerpt: 'line 30' } });
    expect(saves.save).toHaveBeenCalledOnce();
    expect(saves.status).not.toHaveBeenCalled();
    // A conflict the serve names outside the hunks it was sent is the plain refusal.
    saves.save.mockResolvedValueOnce({
      operationId: 'y',
      state: 'rejected',
      code: 'COLAB_PATCH_CONFLICT',
      message: 'Moved.',
      conflicts: [9],
    });
    await expect(live.edit(draft, base)).rejects.toBeInstanceOf(SaveRefused);
  } finally {
    live.close();
  }
});

it('a typed attachment change still needs the admitted source as its base', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    await expect(live.edit('verified', 'an older source', { remove: [] })).rejects.toThrow();
    expect(saves.save).not.toHaveBeenCalled();
  } finally {
    live.close();
  }
});

it('a typed attachment change resolves once the page shows the saved list, and an impossible one is refused before any save', async () => {
  const oracle = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/attachment-change-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const live = openLive();
  try {
    await live.snapshot();
    const a = oracle.descriptors.a;
    let resolved = false;
    saves.save.mockImplementation(async (connection, operationId) => {
      // The page shows the new source first; the save resolves only with the list too.
      setTimeout(() => connection.publish(shows(oracle.source)), 10);
      setTimeout(() => {
        resolved = true;
        connection.publish({ ...shows(oracle.source), attachments: [a] });
      }, 80);
      return committed(operationId);
    });
    await live.edit(oracle.source, 'verified', { set: [a] });
    expect(resolved).toBe(true);
    expect(saves.save.mock.calls[0][4]).toEqual({ set: [a] });
    saves.save.mockClear();
    // Removing what the admitted page does not hold fails here, before anything is sent.
    await expect(
      live.edit(oracle.source, oracle.source, { remove: [oracle.descriptors.b.attachmentId] }),
    ).rejects.toThrow();
    expect(saves.save).not.toHaveBeenCalled();
  } finally {
    live.close();
  }
});

it('a saved list the page shows with its fields in another order is shown at once (#6162)', async () => {
  const oracle = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/attachment-change-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const live = openLive();
  try {
    await live.snapshot();
    const a = oracle.descriptors.a;
    // The page decodes the descriptor with its own key order; it is the same signed descriptor.
    const reordered = Object.fromEntries(Object.entries(a as object).reverse());
    expect(JSON.stringify(reordered)).not.toBe(JSON.stringify(a));
    saves.save.mockImplementation(async (connection, operationId) => {
      setTimeout(
        () => connection.publish({ ...shows(oracle.source), attachments: [reordered] }),
        10,
      );
      return committed(operationId);
    });
    const started = Date.now();
    await live.edit(oracle.source, 'verified', { set: [a] });
    // Far inside the 20 s wait for a save the page never shows.
    expect(Date.now() - started).toBeLessThan(2_000);
  } finally {
    live.close();
  }
});

it('a saved list matches only with the same descriptors, in order, every field equal (#6162)', () => {
  const oracle = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/attachment-change-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const { a, b } = oracle.descriptors;
  const reordered = (value: object) =>
    Object.fromEntries(Object.entries(value).reverse()) as typeof a;
  expect(sameDescriptors([reordered(a), reordered(b)], [a, b])).toBe(true);
  // A removal, an addition, another order, or any changed field is a different list.
  expect(sameDescriptors([a], [a, b])).toBe(false);
  expect(sameDescriptors([a, b], [a])).toBe(false);
  expect(sameDescriptors([], [a])).toBe(false);
  expect(sameDescriptors([b, a], [a, b])).toBe(false);
  expect(sameDescriptors([a, a], [a, b])).toBe(false);
  for (const key of Object.keys(a))
    expect(sameDescriptors([{ ...a, [key]: `${String(a[key])}-changed` }], [a])).toBe(false);
  expect(sameDescriptors([{ ...a, extra: 1 }], [a])).toBe(false);
});

it('a lost reply reopens the page and asks for the operation status exactly once, never resending', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    const first = connections.at(-1)!;
    saves.save.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    });
    saves.status.mockImplementation(async (connection, operationId) => {
      connection.publish(shows('<p>new</p>'));
      return committed(operationId);
    });
    await live.edit('<p>new</p>', 'verified');
    const second = connections.at(-1)!;
    expect(second).not.toBe(first);
    expect(saves.save).toHaveBeenCalledOnce();
    expect(saves.status).toHaveBeenCalledOnce();
    expect(saves.status.mock.calls[0][0]).toBe(second);
    expect(saves.status.mock.calls[0][1]).toBe(saves.save.mock.calls[0][1]);
  } finally {
    live.close();
  }
});

it('a change of blocks is asked for on each new connection, and goes again if it never arrived (#9375)', async () => {
  const live = openLive();
  saves.blocks.mockReset();
  try {
    await live.snapshot();
    const lost = async (connection: { failed(error: Error): void }) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    };
    const says =
      (state: SaveResult['state']) => async (_connection: unknown, operationId: string) => ({
        operationId,
        state,
      });
    saves.blocks.mockImplementationOnce(lost).mockImplementation(says('committed'));
    saves.status
      .mockImplementationOnce(lost)
      .mockImplementationOnce(says('pending'))
      .mockImplementationOnce(says('absent'));
    await live.blocks([{ op: 'delete', id: 'a' }]);
    expect(saves.status).toHaveBeenCalledTimes(3);
    expect(saves.blocks).toHaveBeenCalledTimes(2);
    const [first, again] = saves.blocks.mock.calls;
    expect(again![0]).not.toBe(first![0]);
    // One change, under one ID, whatever is asked or sent again.
    expect(again!.slice(1)).toEqual(first!.slice(1));
    for (const [, operationId] of saves.status.mock.calls) expect(operationId).toBe(first![1]);
  } finally {
    live.close();
  }
});

it('a change of blocks that never arrived is asked about again before it goes, a stored one is not (#9479)', async () => {
  const live = openLive();
  saves.blocks.mockReset();
  try {
    await live.snapshot();
    const lost = async (connection: { failed(error: Error): void }) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    };
    const says = (state: SaveResult['state']) => async (_: unknown, operationId: string) => ({
      operationId,
      state,
    });
    const left = new SaveRefused('COLAB_BLOCK_NOT_FOUND', 'It left.');
    const guard = vi.fn();
    guard
      .mockImplementationOnce(() => {})
      .mockImplementationOnce(() => {
        expect(saves.status).toHaveBeenCalledOnce();
        throw left;
      });
    saves.blocks.mockImplementationOnce(lost);
    saves.status.mockImplementationOnce(says('absent'));
    await expect(live.blocks([{ op: 'delete', id: 'a' }], undefined, guard)).rejects.toBe(left);
    expect(guard).toHaveBeenCalledTimes(2);
    expect(saves.blocks).toHaveBeenCalledOnce();

    guard.mockReset();
    saves.blocks.mockImplementationOnce(lost);
    saves.status.mockImplementationOnce(says('committed'));
    await live.blocks([{ op: 'delete', id: 'a' }], undefined, guard);
    expect(guard).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('a lost reply the page never recorded is reported as not applied; a failing status check names the operation', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    const lose = () =>
      saves.save.mockImplementationOnce(async (connection) => {
        connection.failed(new Error('Sync disconnected'));
        throw new Error('Sync disconnected');
      });
    lose();
    saves.status.mockImplementationOnce(async (_connection, operationId) => ({
      operationId,
      state: 'absent',
    }));
    await expect(live.edit('<p>new</p>', 'verified')).rejects.toBeInstanceOf(SaveNotApplied);
    lose();
    saves.status.mockRejectedValueOnce(new Error('Sync disconnected'));
    const unknown = await live.edit('<p>new</p>', 'verified').catch((error) => error);
    expect(unknown).toBeInstanceOf(SaveOutcomeUnknown);
    expect(unknown.operationId).toBe(saves.save.mock.calls[1][1]);
    expect(saves.status).toHaveBeenCalledTimes(2);
    expect(saves.save).toHaveBeenCalledTimes(2);
  } finally {
    live.close();
  }
});

it('a status that is still pending is an unknown outcome naming the operation, never a retry', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    saves.save.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    });
    saves.status.mockImplementationOnce(async (_connection, operationId) => ({
      operationId,
      state: 'pending',
    }));
    const unknown = await live.edit('<p>new</p>', 'verified').catch((error) => error);
    expect(unknown).toBeInstanceOf(SaveOutcomeUnknown);
    expect(unknown.operationId).toBe(saves.save.mock.calls[0][1]);
    expect(saves.save).toHaveBeenCalledOnce();
    expect(saves.status).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('a lost save whose page cannot reopen ends as an unknown outcome instead of waiting', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    connectionPlans.push({
      ready: Promise.reject(new Error('Sync unavailable')),
      constructed() {},
      closed() {},
    });
    saves.save.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    });
    const unknown = await live.edit('<p>new</p>', 'verified').catch((error) => error);
    expect(unknown).toBeInstanceOf(SaveOutcomeUnknown);
    expect(unknown.operationId).toBe(saves.save.mock.calls[0][1]);
    expect(saves.status).not.toHaveBeenCalled();
    expect(saves.save).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('refusals and an over-limit source surface unchanged on a connection that stays up', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    saves.save.mockResolvedValueOnce({
      operationId: 'x',
      state: 'rejected',
      code: 'COLAB_STALE_BASE',
      message: 'Moved.',
    });
    await expect(live.edit('<p>new</p>', 'verified')).rejects.toMatchObject({
      constructor: SaveRefused,
      code: 'COLAB_STALE_BASE',
    });
    saves.save.mockRejectedValueOnce(new SaveTooLarge(3 * 1024 * 1024, 2 * 1024 * 1024));
    await expect(live.edit('<p>new</p>', 'verified')).rejects.toBeInstanceOf(SaveTooLarge);
    expect(saves.status).not.toHaveBeenCalled();
    expect(connections).toHaveLength(1);
  } finally {
    live.close();
  }
});

it('restore resync replaces archived admission before publishing writable policy and ignores stale publications', async () => {
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    {
      pageId: '10000000-0000-4000-8000-000000000001',
      epoch: '1',
      sharing: 'private',
      archived: true,
    } as PageInfo,
  );
  try {
    await live.snapshot();
    const archived = connections.at(-1)!;
    archived.publish({ source: 'retained', title: 'Page', archived: true });
    expect((await live.snapshot()).archived).toBe(true);
    archived.failed(new Error('RESYNC_REQUIRED'));
    await live.snapshot();
    const restored = connections.at(-1)!;
    expect(restored).not.toBe(archived);
    expect(restored.admission).not.toBe(archived.admission);
    expect(archived.close).toHaveBeenCalledOnce();
    restored.publish({ source: 'retained', title: 'Page', archived: false });
    expect((await live.snapshot()).archived).toBe(false);
    archived.publish({ source: 'stale', title: 'Page', archived: true });
    expect(await live.snapshot()).toMatchObject({ source: 'retained', archived: false });
    // Catch-up sends subscription frames; it must never publish an old draft.
    expect(restored.send.mock.calls.map(([type]) => type)).toEqual(['subscribe']);
  } finally {
    live.close();
  }
});

const worked = (operationId: string, fields: Partial<SaveResult> = {}): SaveResult => ({
  operationId,
  state: 'committed',
  revision: 'v1:revision',
  ...fields,
});

it('bounds a work action waiting for a connection without sending it', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    const old = connections.at(-1)!;
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    old.failed(new Error('RESYNC_REQUIRED'));
    await h.created;
    vi.useFakeTimers();
    const result = h.live
      .work('subpage.create', { title: 'A page' })
      .catch((error: Error) => error);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(await result).toBeInstanceOf(SaveNotApplied);
    expect(saves.work).not.toHaveBeenCalled();
    expect(saves.status).not.toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
    h.release({ source: 'verified', title: 'Page' });
    h.live.close();
  }
});

it('reports an unsent work action as not applied without querying its status', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    vi.useFakeTimers();
    saves.work.mockImplementationOnce(
      (connection, operationId) =>
        new Promise((_resolve, reject) => {
          setTimeout(() => {
            connection.close();
            reject(new SaveNotApplied(operationId));
          }, 30_000);
        }),
    );
    const result = live.work('subpage.create', { title: 'A page' }).catch((error: Error) => error);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(await result).toBeInstanceOf(SaveNotApplied);
    expect(saves.work).toHaveBeenCalledOnce();
    expect(saves.status).not.toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
    live.close();
    saves.work.mockClear();
  }
});

it('does not replay a sent work action when reconnection never settles its outcome', async () => {
  const h = heldResync();
  try {
    await h.live.snapshot();
    connectionPlans.push({ ready: h.ready, constructed: h.constructed, closed: () => {} });
    saves.work.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    });
    vi.useFakeTimers();
    const result = h.live
      .work('subpage.create', { title: 'A page' })
      .catch((error: Error) => error);
    await h.created;
    await vi.advanceTimersByTimeAsync(20_100);
    expect(await result).toBeInstanceOf(SaveOutcomeUnknown);
    expect(saves.work).toHaveBeenCalledOnce();
    expect(saves.status).not.toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
    h.release({ source: 'verified', title: 'Page' });
    h.live.close();
  }
});

it('a work action is sent once with its closed body and resolves when the owner commits it', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    saves.work.mockImplementation(async (_connection, operationId) => worked(operationId));
    await expect(
      live.work('subpage.attach', { pageId: '20000000-0000-4000-8000-000000000003' }),
    ).resolves.toEqual({});
    expect(saves.work).toHaveBeenCalledOnce();
    expect(saves.work.mock.calls[0].slice(1)).toEqual([
      expect.stringMatching(/^[0-9a-f-]{36}$/),
      'subpage.attach',
      { pageId: '20000000-0000-4000-8000-000000000003' },
    ]);
    expect(saves.status).not.toHaveBeenCalled();
  } finally {
    live.close();
  }
});

it("a refused work action throws the serve's code and words, and is not sent again", async () => {
  const live = openLive();
  try {
    await live.snapshot();
    saves.work.mockImplementation(async (_connection, operationId) =>
      worked(operationId, {
        state: 'rejected',
        revision: undefined,
        code: 'COLAB_LINK_REFUSED',
        message: 'That page is already a sub-page of another page.',
      }),
    );
    const refused = await live
      .work('subpage.attach', { pageId: '20000000-0000-4000-8000-000000000003' })
      .catch((error) => error);
    expect(refused).toBeInstanceOf(SaveRefused);
    expect(refused).toMatchObject({
      code: 'COLAB_LINK_REFUSED',
      message: 'That page is already a sub-page of another page.',
    });
    expect(saves.work).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('a work action whose reply was lost asks for the operation status exactly once, never resending', async () => {
  const live = openLive();
  try {
    await live.snapshot();
    const first = connections.at(-1)!;
    saves.work.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    });
    saves.status.mockImplementation(async (_connection, operationId) => worked(operationId));
    await live.work('subpage.move', { pageId: '20000000-0000-4000-8000-000000000003' });
    expect(connections.at(-1)).not.toBe(first);
    expect(saves.work).toHaveBeenCalledOnce();
    expect(saves.status).toHaveBeenCalledOnce();
    expect(saves.status.mock.calls[0][1]).toBe(saves.work.mock.calls[0][1]);
  } finally {
    live.close();
  }
});

it('rechecks an uncertain work outcome without replaying the action', async () => {
  const live = openLive();
  const operationId = '20000000-0000-4000-8000-000000000009';
  const childPage = '20000000-0000-4000-8000-000000000010';
  try {
    await live.snapshot();
    saves.status.mockImplementationOnce(async (_connection, id) =>
      worked(id, { state: 'pending', revision: undefined }),
    );
    await expect(live.workStatus(operationId)).rejects.toBeInstanceOf(SaveOutcomeUnknown);
    saves.status.mockImplementationOnce(async (_connection, id) =>
      worked(id, { childPage } as Partial<SaveResult>),
    );
    await expect(live.workStatus(operationId)).resolves.toEqual({ childPage });
    saves.status.mockImplementationOnce(async (_connection, id) =>
      worked(id, { state: 'absent', revision: undefined, childPage }),
    );
    await expect(live.workStatus(operationId)).rejects.toMatchObject({
      operationId,
      childPage,
    });
    saves.status.mockImplementationOnce(async (_connection, id) =>
      worked(id, {
        state: 'rejected',
        revision: undefined,
        code: 'COLAB_LINK_REFUSED',
        message: 'The page cannot be attached.',
        childPage,
      }),
    );
    await expect(live.workStatus(operationId)).rejects.toMatchObject({
      code: 'COLAB_LINK_REFUSED',
      childPage,
    });
    expect(saves.work).not.toHaveBeenCalled();
    expect(saves.status.mock.calls.map((call) => call[1])).toEqual(Array(4).fill(operationId));
  } finally {
    live.close();
  }
});

it('recovers a disconnected batch by checking status and resending the same ID once', async () => {
  const live = openLive();
  const operationId = '20000000-0000-4000-8000-000000000009';
  const body = { titles: ['One', 'Two'], format: 'html' as const };
  try {
    await live.snapshot();
    saves.batch.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Fresh membership catchup required'));
      throw new Error('Fresh membership catchup required');
    });
    saves.batchStatus.mockImplementationOnce(async (_connection, id) => ({
      operationId: id,
      state: 'absent',
      entries: [],
      nextIndex: 0,
    }));
    saves.batch.mockImplementationOnce(async (_connection, id) => ({
      operationId: id,
      state: 'committed',
      revision: 'v1:revision',
      entries: [],
      nextIndex: 0,
    }));
    await expect(live.subpageBatch(operationId, body)).resolves.toMatchObject({
      state: 'committed',
    });
    expect(saves.batch).toHaveBeenCalledTimes(2);
    expect(saves.batch.mock.calls.map((call) => call.slice(1, 3))).toEqual([
      [operationId, body],
      [operationId, body],
    ]);
    expect(saves.batchStatus).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('waits for a running batch before replaying its retained ID', async () => {
  const live = openLive();
  const operationId = '20000000-0000-4000-8000-000000000009';
  const body = { titles: ['One'], format: 'html' as const };
  try {
    await live.snapshot();
    saves.batch.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Fresh membership catchup required'));
      throw new Error('Fresh membership catchup required');
    });
    saves.batchStatus
      .mockImplementationOnce(async (_connection, id) => ({
        operationId: id,
        state: 'running',
        entries: [],
        nextIndex: 0,
      }))
      .mockImplementationOnce(async (_connection, id) => ({
        operationId: id,
        state: 'absent',
        entries: [],
        nextIndex: 0,
      }));
    saves.batch.mockImplementationOnce(async (_connection, id) => ({
      operationId: id,
      state: 'committed',
      revision: 'v1:revision',
      entries: [],
      nextIndex: 0,
    }));
    await expect(live.subpageBatch(operationId, body)).resolves.toMatchObject({
      state: 'committed',
    });
    expect(saves.batchStatus).toHaveBeenCalledTimes(2);
    expect(saves.batch).toHaveBeenCalledTimes(2);
    expect(saves.batch.mock.calls[1][1]).toBe(operationId);
  } finally {
    live.close();
  }
});

it('does not loop if the same-ID batch recovery loses its reply too', async () => {
  const live = openLive();
  const operationId = '20000000-0000-4000-8000-000000000009';
  try {
    await live.snapshot();
    saves.batch.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Fresh membership catchup required'));
      throw new Error('Fresh membership catchup required');
    });
    saves.batchStatus.mockImplementationOnce(async (_connection, id) => ({
      operationId: id,
      state: 'absent',
      entries: [],
      nextIndex: 0,
    }));
    saves.batch.mockRejectedValueOnce(new Error('Sync disconnected'));
    await expect(live.subpageBatch(operationId, { titles: ['One'] })).rejects.toBeInstanceOf(
      SaveOutcomeUnknown,
    );
    expect(saves.batch).toHaveBeenCalledTimes(2);
    expect(saves.batchStatus).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('sends a caller-retained work operation id unchanged', async () => {
  const live = openLive();
  const operationId = '20000000-0000-4000-8000-000000000009';
  try {
    await live.snapshot();
    saves.work.mockImplementationOnce(async (_connection, id) => worked(id));
    await live.work('subpage.create', { title: 'Example' }, operationId);
    expect(saves.work.mock.calls[0][1]).toBe(operationId);
  } finally {
    live.close();
  }
});

it('a create resolves with the page it made, and a refusal after the page was made still names it', async () => {
  const live = openLive();
  const page = '20000000-0000-4000-8000-000000000009';
  try {
    await live.snapshot();
    saves.work.mockImplementationOnce(async (_connection, operationId) =>
      worked(operationId, { childPage: page } as Partial<SaveResult>),
    );
    await expect(live.work('subpage.create', { title: 'Draft the export' })).resolves.toEqual({
      childPage: page,
    });
    saves.work.mockImplementationOnce(async (_connection, operationId) =>
      worked(operationId, {
        state: 'rejected',
        revision: undefined,
        code: 'COLAB_LINK_REFUSED',
        message: 'That page is already a sub-page of another page.',
        childPage: page,
      }),
    );
    const refused = await live
      .work('subpage.create', { title: 'Draft the export' })
      .catch((error) => error);
    expect(refused).toBeInstanceOf(SaveRefused);
    expect(refused).toMatchObject({ code: 'COLAB_LINK_REFUSED', childPage: page });
    // A lost reply is settled by one status, which names the page when only the page was made.
    saves.work.mockImplementationOnce(async (connection) => {
      connection.failed(new Error('Sync disconnected'));
      throw new Error('Sync disconnected');
    });
    saves.status.mockImplementation(async (_connection, operationId) => ({
      operationId,
      state: 'absent',
      childPage: page,
    }));
    const unlinked = await live
      .work('subpage.create', { title: 'Draft the export' })
      .catch((error) => error);
    expect(unlinked).toMatchObject({ childPage: page });
    expect(saves.status).toHaveBeenCalledOnce();
  } finally {
    live.close();
  }
});

it('metadata revision capture refuses unseen choices and a lost reply is recovered without resending', async () => {
  saves.metadata.mockReset();
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'uqvpga22vglwpngpg7jd7zpk5vzjtoud',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000002', epoch: '1', sharing: 'private' } as PageInfo,
  );
  try {
    const shown = { ...(await live.snapshot()), pageState: 'todo' as const };
    expect(await live.metadataRevision(shown)).toBe('v1:revision');
    const connection = connections.at(-1)!;
    connection.publish({ source: 'verified', title: 'Page', questions: [] });
    await expect(live.metadataRevision(shown)).rejects.toMatchObject({ code: 'COLAB_STALE_BASE' });
    expect(saves.metadata).not.toHaveBeenCalled();
    const latest = await live.snapshot();
    const revision = await live.metadataRevision(latest);
    saves.metadata.mockImplementationOnce(async (lost) => {
      lost.failed(new Error('Sync disconnected'));
      throw new Error('Reply lost');
    });
    saves.status.mockImplementationOnce(async (_connection, operationId) => ({
      operationId,
      state: 'committed',
      revision: 'v1:revision',
    }));
    await live.metadata(
      'question.handle',
      { id: '10000000-0000-4000-8000-000000000001' },
      revision,
    );
    expect(saves.metadata).toHaveBeenCalledTimes(1);
    const [, operationId, action, body, expected] = saves.metadata.mock.calls[0];
    expect([action, body, expected]).toEqual([
      'question.handle',
      { id: '10000000-0000-4000-8000-000000000001' },
      revision,
    ]);
    expect(saves.status.mock.calls.at(-1)?.[1]).toBe(operationId);
  } finally {
    live.close();
  }
});

it('discussion reuses only the current own projection and re-reads while a newer snapshot is verifying', async () => {
  vi.stubGlobal('navigator', {
    locks: { request: async (_key: string, action: () => unknown) => action() },
  });
  const reads = vi.spyOn(discussionRecords, 'readThreads');
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'uqvpga22vglwpngpg7jd7zpk5vzjtoud',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000003', epoch: '1', sharing: 'private' } as PageInfo,
  );
  const ref = {
    writer: '00000000-0000-4000-8000-000000000004',
    id: '00000000-0000-4000-8000-000000000005',
  };
  let release!: () => void;
  try {
    await vi.waitFor(() => expect(reads).toHaveBeenCalled());
    reads.mockClear();
    await expect(live.discussion.reply(ref, 'missing')).rejects.toThrow();
    expect(reads).not.toHaveBeenCalled();
    asks.project.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = () => resolve([]);
        }),
    );
    connections.at(-1)!.publish({ source: 'new own snapshot', title: 'Page', own: {} });
    await expect(live.discussion.reply(ref, 'missing')).rejects.toThrow();
    expect(reads).toHaveBeenCalledOnce();
    release();
    await vi.waitFor(() => expect(reads).toHaveBeenCalledTimes(2));
  } finally {
    release?.();
    live.close();
    reads.mockRestore();
    vi.unstubAllGlobals();
  }
});

it('page state revision capture compares the shown manual value without changing other metadata fences', async () => {
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000002', epoch: '1', sharing: 'private' } as PageInfo,
  );
  try {
    await live.snapshot();
    expect(await live.metadataRevision({ pageState: 'todo' }, 'page-state')).toBe('v1:revision');
    connections
      .at(-1)!
      .publish({ source: 'verified', title: 'Page', pageState: 'done', state: 'done' });
    await expect(live.metadataRevision({ pageState: 'todo' }, 'page-state')).rejects.toMatchObject({
      code: 'COLAB_STALE_BASE',
    });
    expect(await live.metadataRevision({ pageState: 'done' }, 'page-state')).toBe('v1:revision');
  } finally {
    live.close();
  }
});

it.each([
  {
    name: 'membership-only change retries once',
    witnessCuts: 'fixture-cuts',
    secondStale: false,
    calls: 2,
    succeeds: true,
  },
  {
    name: 'changed page cuts never retry',
    witnessCuts: 'changed-cuts',
    secondStale: false,
    calls: 1,
    succeeds: false,
  },
  {
    name: 'page-specific membership changes never retry',
    witnessCuts: 'fixture-cuts',
    pageChanged: true,
    secondStale: false,
    calls: 1,
    succeeds: false,
  },
  {
    name: 'a second stale refusal never loops',
    witnessCuts: 'fixture-cuts',
    secondStale: true,
    calls: 2,
    succeeds: false,
  },
  {
    name: 'a lost retry is resolved by its original operation ID',
    witnessCuts: 'fixture-cuts',
    secondStale: false,
    secondLost: true,
    calls: 2,
    succeeds: true,
  },
])(
  '$name',
  async ({
    witnessCuts,
    pageChanged = false,
    secondStale,
    secondLost = false,
    calls,
    succeeds,
  }) => {
    saves.metadata.mockReset();
    saves.status.mockReset();
    const live = new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'space',
        revision: '1',
        owner: new Uint8Array(32),
        projects: [],
        projectPins: { names: [], automatic: true },
        pages: [],
      } as Bootstrap,
      { deviceId: 'device', keys: { sign: {}, signPublic: new Uint8Array(32) } } as Registration,
      {
        pageId: '00000000-0000-4000-8000-000000000002',
        epoch: '1',
        sharing: 'private',
      } as PageInfo,
      undefined,
      {} as RemoteClient,
    );
    try {
      const shown = await live.snapshot();
      const active = connections.at(-1)!;
      const ask = live.ask;
      const askInstance = asks.instances.at(-1)!;
      const revision = await live.metadataRevision(shown, 'conversion');
      retryFixture.witnessCuts = witnessCuts;
      retryFixture.pageChanged = pageChanged;
      saves.metadata.mockImplementationOnce(async (_connection, operationId) => {
        retryFixture.witnessNext = true;
        return { operationId, state: 'rejected', code: 'COLAB_STALE_BASE', message: 'stale' };
      });
      saves.metadata.mockImplementationOnce(async (connection, operationId) => {
        if (secondLost) {
          connection.failed(new Error('Sync disconnected'));
          throw new Error('Reply lost');
        }
        return secondStale
          ? { operationId, state: 'rejected', code: 'COLAB_STALE_BASE', message: 'stale again' }
          : { operationId, state: 'committed', revision: 'v1:fresh' };
      });
      if (secondLost)
        saves.status.mockImplementationOnce(async (_connection, operationId) => ({
          operationId,
          state: 'committed',
          revision: 'v1:fresh',
        }));
      const outcome = live.metadata('page.revert', {}, revision);
      if (succeeds) await expect(outcome).resolves.toBeUndefined();
      else await expect(outcome).rejects.toMatchObject({ code: 'COLAB_STALE_BASE' });
      expect(saves.metadata).toHaveBeenCalledTimes(calls);
      if (!secondLost) {
        expect(active.close).not.toHaveBeenCalled();
        expect(live.ask).toBe(ask);
        expect(askInstance.close).not.toHaveBeenCalled();
      } else {
        expect(saves.status.mock.calls.at(-1)?.[1]).toBe(saves.metadata.mock.calls[1][1]);
      }
      if (calls === 2) {
        expect(saves.metadata.mock.calls[1][4]).toBe('v1:fresh');
        expect(saves.metadata.mock.calls[1][1]).not.toBe(saves.metadata.mock.calls[0][1]);
      }
    } finally {
      live.close();
      saves.metadata.mockReset();
      saves.status.mockReset();
    }
  },
);

it('conversion revision capture refuses unseen source or block changes', async () => {
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId: '00000000-0000-4000-8000-000000000002', epoch: '1', sharing: 'private' } as PageInfo,
  );
  try {
    const shown = await live.snapshot();
    expect(await live.metadataRevision(shown, 'conversion')).toBe('v1:revision');
    connections.at(-1)!.publish({ source: 'new source', title: 'Page' });
    await expect(live.metadataRevision(shown, 'conversion')).rejects.toMatchObject({
      code: 'COLAB_STALE_BASE',
    });
    const blocks = {
      '10000000-0000-4000-8000-000000000001': {
        type: 'paragraph' as const,
        parent: 'root',
        pos: 'V',
        props: {},
        text: { s: 'A', marks: [] },
      },
    };
    connections
      .at(-1)!
      .publish({ source: 'legacy', title: 'Page', pageType: 'blocks', convertedAt: 1, blocks });
    const previous = await live.snapshot();
    connections.at(-1)!.publish({
      source: 'legacy',
      title: 'Page',
      pageType: 'blocks',
      convertedAt: 1,
      blocks: {
        ...blocks,
        '10000000-0000-4000-8000-000000000002': blocks['10000000-0000-4000-8000-000000000001'],
      },
    });
    await expect(live.metadataRevision(previous, 'conversion')).rejects.toMatchObject({
      code: 'COLAB_STALE_BASE',
    });
  } finally {
    live.close();
  }
});

it('a burst of admitted page observations coalesces details reads and rejects the old result', async () => {
  connections.length = 0;
  const pageId = '10000000-0000-4000-8000-000000000001';
  const pending: ((response: Response) => void)[] = [];
  const fetch = vi.fn(() => new Promise<Response>((resolve) => pending.push(resolve)));
  let facts: Record<string, unknown> = { known: false, state: 'unknown' };
  let factReads = 0;
  let factsFail = false;
  vi.stubGlobal('fetch', (input: URL | RequestInfo) => {
    if (!String(input).includes('/api/work-facts')) {
      expect(String(input)).toBe(`https://example.test/colab/api/pages/${pageId}/summary-details`);
      return fetch();
    }
    factReads++;
    if (factsFail) return Promise.reject(new Error('offline'));
    return Promise.resolve(
      new Response(JSON.stringify({ pageId, ...facts, pulls: [], activity: null, asOfMs: 0 })),
    );
  });
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId, epoch: '1', sharing: 'private' } as PageInfo,
  );
  const published: PageView[] = [];
  const unsubscribe = live.subscribe(
    (value) => published.push(value),
    () => {},
  );
  const detail = () =>
    new Response(
      JSON.stringify({
        pageId,
        state: 'ready',
        fingerprint: 'a'.repeat(64),
        pageState: 'done',
        progress: { done: 1, inProgress: 0, todo: 0, unknown: 0, total: 1 },
        summary: { comments: 0, waiting: false, needsYou: 0 },
        readings: [],
        needs: [],
      }),
    );
  try {
    await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    for (let n = 0; n < 100; n++)
      connections
        .at(-1)!
        .publish({ source: `view ${n}`, title: 'Page', state: 'done', pageState: 'done' });
    expect(fetch).toHaveBeenCalledTimes(1);
    pending[0]!(detail());
    await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
    expect(published.every((value) => value.progress == null)).toBe(true);
    pending[1]!(detail());
    await vi.waitFor(() => expect(published.at(-1)!.progress?.done).toBe(1));
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(published.at(-1)!.source).toBe('view 99');
    // A recompute in flight answers known: false; the last computed status stays shown until a
    // known answer replaces it (#6636).
    const view = (source: string) =>
      connections.at(-1)!.publish({ source, title: 'Page', state: 'done', pageState: 'done' });
    facts = { known: true, state: 'discussing' };
    view('known');
    await vi.waitFor(() => expect(published.at(-1)!.workFacts?.state).toBe('discussing'));
    facts = { known: false, state: 'unknown' };
    const before = factReads;
    view('recomputing');
    await vi.waitFor(() => expect(published.at(-1)!.source).toBe('recomputing'));
    await vi.waitFor(() => expect(factReads).toBeGreaterThan(before));
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(published.at(-1)!.workFacts?.state).toBe('discussing');
    facts = { known: true, state: 'working' };
    view('settled');
    await vi.waitFor(() => expect(published.at(-1)!.workFacts?.state).toBe('working'));
    // A failed read makes the page's own status unknown too (#6997): no older `ownState` stays.
    facts = { known: true, state: 'needs-you', ownState: 'working' };
    view('questions');
    await vi.waitFor(() => expect(published.at(-1)!.workFacts?.ownState).toBe('working'));
    factsFail = true;
    view('offline');
    await vi.waitFor(() => expect(published.at(-1)!.workFacts?.state).toBe('unknown'));
    expect(published.at(-1)!.workFacts).not.toHaveProperty('ownState');
  } finally {
    unsubscribe();
    live.close();
  }
});

for (const { name, answers, states, changes } of [
  {
    name: 'a page that moved during the read is read again',
    answers: ['moved', { known: true, state: 'discussing' }],
    states: ['discussing'],
  },
  {
    name: 'a later read keeps the status while the page moves',
    answers: [{ known: true, state: 'discussing' }, 'moved', { known: true, state: 'working' }],
    states: ['discussing', 'working'],
    changes: true,
  },
  {
    name: 'a page that moves during every read keeps the status until a read has it',
    answers: [
      { known: true, state: 'discussing' },
      ...Array<'moved'>(6).fill('moved'),
      { known: true, state: 'working' },
    ],
    states: ['discussing', 'working'],
    changes: true,
  },
  {
    name: 'a busy serve\'s "not known" is asked again and never shown',
    answers: [
      { known: false, state: 'unknown' },
      { known: true, state: 'discussing' },
    ],
    states: ['discussing'],
  },
  { name: 'a failed first read shows an unknown status', answers: ['fail'], states: ['unknown'] },
  {
    name: 'a status that stays not known is shown as unknown',
    answers: [{ known: false, state: 'unknown' }],
    states: ['unknown'],
  },
] as {
  name: string;
  answers: ('fail' | 'moved' | { known: boolean; state: string })[];
  states: string[];
  changes?: true;
}[])
  it(`the work facts: ${name} (#9155, #9224)`, async () => {
    const pageId = '10000000-0000-4000-8000-000000000009';
    let reads = 0;
    vi.stubGlobal('fetch', (input: URL | RequestInfo) => {
      if (!String(input).includes('/api/work-facts')) return new Promise<Response>(() => {});
      const answer = answers[Math.min(reads++, answers.length - 1)]!;
      if (answer === 'fail') return Promise.reject(new Error('offline'));
      if (answer === 'moved') return Promise.resolve(new Response('', { status: 409 }));
      return Promise.resolve(
        new Response(JSON.stringify({ pageId, ...answer, pulls: [], activity: null, asOfMs: 0 })),
      );
    });
    const live = new Live(
      new URL('https://example.test/colab/'),
      {
        space: 'space',
        revision: '1',
        owner: new Uint8Array(32),
        projects: [],
        projectPins: { names: [], automatic: true },
        pages: [],
      } as Bootstrap,
      { deviceId: 'device' } as Registration,
      { pageId, epoch: '1', sharing: 'private' } as PageInfo,
    );
    const seen: (string | undefined)[] = [];
    const unsubscribe = live.subscribe(
      (value) => seen.push(value.workFacts?.state),
      () => {},
    );
    try {
      await vi.waitFor(() => expect(seen.at(-1)).toBe(states[0]), { timeout: 3000 });
      if (changes) {
        connections
          .at(-1)!
          .publish({ source: 'changed', title: 'Page', state: 'todo', pageState: 'todo' });
        await vi.waitFor(() => expect(seen.at(-1)).toBe(states.at(-1)), { timeout: 4000 });
      }
      expect([...new Set(seen.filter((state) => state !== undefined))]).toEqual(states);
    } finally {
      unsubscribe();
      live.close();
    }
  });

it('a page that keeps moving is not read while it is hidden or after it is left (#9224)', async () => {
  const pageId = '10000000-0000-4000-8000-000000000009';
  let reads = 0;
  vi.useFakeTimers();
  vi.stubGlobal('document', Object.assign(new EventTarget(), { visibilityState: 'visible' }));
  vi.stubGlobal('fetch', (input: URL | RequestInfo) => {
    if (!String(input).includes('/api/work-facts')) return new Promise<Response>(() => {});
    reads++;
    return Promise.resolve(new Response('', { status: 409 }));
  });
  const live = new Live(
    new URL('https://example.test/colab/'),
    {
      space: 'space',
      revision: '1',
      owner: new Uint8Array(32),
      projects: [],
      projectPins: { names: [], automatic: true },
      pages: [],
    } as Bootstrap,
    { deviceId: 'device' } as Registration,
    { pageId, epoch: '1', sharing: 'private' } as PageInfo,
  );
  const readsIn = async (ms: number) => {
    const before = reads;
    await vi.advanceTimersByTimeAsync(ms);
    return reads - before;
  };
  try {
    expect(await readsIn(5000)).toBeGreaterThan(4);
    setSuspended(true);
    // The read under way ends; no other follows.
    await readsIn(2000);
    expect(await readsIn(60_000)).toBe(0);
    setSuspended(false);
    expect(await readsIn(5000)).toBeGreaterThan(4);
    live.close();
    expect(await readsIn(60_000)).toBe(0);
  } finally {
    setSuspended(false);
    live.close();
    vi.useRealTimers();
  }
});
