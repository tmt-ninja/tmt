import { readFileSync } from 'node:fs';
import { expect, it, vi } from 'vite-plus/test';
import { Fold, decodeBudgetMs, withinStateBytes } from '../src/fold.js';
import {
  WRITE_TAIL_BYTES,
  STATE_BYTES,
  validateProjection,
  type FoldCommand,
} from '../src/fold-protocol.js';
import { pageUpdate } from './update-fixtures.js';
import shellVectors from '../../../contracts/vectors/shell-v1.json';
import workVectors from '../../../contracts/vectors/work-v2.json';
import * as Y from 'yjs';

it('bounds serialized state exactly across escaped Unicode and the byte limit', () => {
  const encode = new TextEncoder();
  const exact = (value: { source: string; padding: string }) =>
    encode.encode(JSON.stringify(value)).length <= STATE_BYTES;
  for (const source of [
    'ordinary source',
    '\u0000\n"\\'.repeat(512),
    '😀é\ud800'.repeat(512),
    'x'.repeat(2 * 1024 * 1024),
  ]) {
    const small = { source, padding: 'metadata' };
    expect(withinStateBytes(small)).toBe(exact(small));
  }
  // Exercise the exact fallback just below, on and above the 24 MiB boundary.
  const source = '\u0000😀\ud800"\\'.repeat(64);
  const base = encode.encode(JSON.stringify({ source, padding: '' })).length;
  const padding = 'x'.repeat(STATE_BYTES - base);
  for (const value of [padding.slice(1), padding, `${padding}x`]) {
    const projection = { source, padding: value };
    expect(withinStateBytes(projection)).toBe(exact(projection));
  }
});

it('validates structured shell projections with the shared corpus and refuses HTML replacement', () => {
  for (const fixture of shellVectors.cases) {
    if ('action' in fixture) continue;
    const projection = {
      source: '',
      title: 'Shell',
      pageType: 'shell' as const,
      shell: fixture.document,
    };
    if (fixture.valid) expect(() => validateProjection(projection)).not.toThrow();
    else expect(() => validateProjection(projection)).toThrow();
  }
  const base = {
    source: '',
    title: 'Shell',
    pageType: 'shell' as const,
    shell: { version: 1 as const, items: {}, order: [] },
    own: {},
  };
  for (const bad of [
    { ...base, source: '<p>HTML</p>' },
    { ...base, attachments: [] },
    { ...base, pageType: undefined },
    { ...base, shell: undefined },
  ])
    expect(() => validateProjection(bad)).toThrow();
});

it('validates work on an ordinary page with the shared corpus and never beside the shell page type', () => {
  for (const fixture of workVectors.cases) {
    if ('action' in fixture) continue;
    const projection = { source: '<p>page</p>', title: 'Page', work: fixture.document };
    if (fixture.valid) expect(() => validateProjection(projection)).not.toThrow();
    else expect(() => validateProjection(projection)).toThrow();
  }
  const shell = {
    source: '',
    title: 'Shell',
    pageType: 'shell' as const,
    shell: { version: 1 as const, items: {}, order: [] },
  };
  expect(() => validateProjection({ ...shell, work: { version: 2, order: [] } })).toThrow();
});

it('carries admitted work through the parent', async () => {
  const work = { version: 2 as const, order: ['20000000-0000-4000-8000-000000000002'] };
  const worker = {
    postMessage: vi.fn(),
    terminate: vi.fn(),
    onerror: null,
    onmessage: null as unknown as (event: unknown) => void,
  };
  const fold = new Fold(worker as unknown as Worker);
  const pending = fold.run({ type: 'apply', updates: [] });
  worker.onmessage({
    data: {
      id: 1,
      source: '<p>page</p>',
      title: 'Page',
      work,
      own: {},
      update: new Uint8Array([0, 0]),
    },
  });
  expect((await pending).work).toEqual(work);
  fold.close();
});

it('the actual Worker reads work from the document and keeps it through a source edit', async () => {
  const contentUpdate = (work?: unknown) => {
    const doc = new Y.Doc();
    doc.transact(() => {
      doc.getText('html').insert(0, '<p>page</p>');
      doc.getMap('meta').set('title', 'Page');
      doc.getMap('meta').set('pageState', 'in-progress');
      if (work !== undefined) doc.getMap('meta').set('work', work);
    });
    return Y.encodeStateAsUpdate(doc);
  };
  const work = {
    version: 1,
    next: 2,
    tasks: { 'T-1': { title: 'Write it', state: 'todo' } },
    order: ['T-1'],
  };
  const open = async () => {
    vi.resetModules();
    const surface = {
      onmessage: null as unknown as (event: {
        data: { id: number; command: FoldCommand };
      }) => Promise<void>,
      postMessage: vi.fn(),
    };
    vi.stubGlobal('self', surface);
    await import('../src/fold.worker.js');
    return async (command: FoldCommand) => {
      surface.postMessage.mockClear();
      await surface.onmessage({ data: { id: 1, command } });
      return surface.postMessage.mock.calls[0][0];
    };
  };
  try {
    const send = await open();
    const seed = contentUpdate(work);
    const applied = await send({ type: 'apply', updates: [seed] });
    expect(applied.error).toBeUndefined();
    expect(applied.work).toEqual(work);
    expect(applied.pageState).toBe('in-progress');
    const later = await send({ type: 'apply', updates: [pageUpdate('<p>Later source</p>', seed)] });
    expect(later.source).toBe('<p>Later source</p>');
    expect(later.work).toEqual(work);
    expect(later.pageState).toBe('in-progress');
    // A page with no work projects none, and a value the contract refuses never projects.
    expect(
      Object.hasOwn(await (await open())({ type: 'apply', updates: [contentUpdate()] }), 'work'),
    ).toBe(false);
    const invalid = await (
      await open()
    )({
      type: 'apply',
      updates: [contentUpdate({ ...work, order: ['T-9'] })],
    });
    expect(invalid.error).toBeDefined();
  } finally {
    vi.unstubAllGlobals();
  }
});

const stalledWorker = () => ({
  postMessage: vi.fn(),
  terminate: vi.fn(),
  onerror: null as null | ((event: unknown) => void),
  onmessage: null as null | ((event: unknown) => void),
});
it('terminates a stalled decoder and rejects further use without publishing output', async () => {
  vi.useFakeTimers();
  const worker = stalledWorker();
  const fold = new Fold(worker as unknown as Worker);
  worker.onmessage?.({ data: { started: true } });
  const pending = fold.run({ type: 'apply', updates: [] });
  const rejection = expect(pending).rejects.toThrow('time budget');
  await expect(fold.run({ type: 'check', updates: [] })).rejects.toThrow('unavailable');
  await vi.advanceTimersByTimeAsync(2000);
  await rejection;
  expect(worker.terminate).toHaveBeenCalledOnce();
  await expect(fold.run({ type: 'apply', updates: [] })).rejects.toThrow('unavailable');
  vi.useRealTimers();
});
it('gives a command 1 s more per MiB of input before terminating a stalled decoder', async () => {
  vi.useFakeTimers();
  const MiB = 1024 * 1024;
  const worker = stalledWorker();
  const fold = new Fold(worker as unknown as Worker);
  worker.onmessage?.({ data: { started: true } });
  expect(decodeBudgetMs({ type: 'apply', updates: [] })).toBe(2000);
  expect(decodeBudgetMs({ type: 'checkpoint', update: new Uint8Array(1) })).toBe(2000);
  expect(decodeBudgetMs({ type: 'checkpoint', update: new Uint8Array(MiB) })).toBe(3000);
  // 3 MiB of input: a 5 s budget. The old fixed 2 s would already have cut it off.
  const updates = [new Uint8Array(MiB), new Uint8Array(MiB), new Uint8Array(MiB)];
  expect(decodeBudgetMs({ type: 'apply', updates })).toBe(5000);
  const pending = fold.run({ type: 'apply', updates });
  const rejection = expect(pending).rejects.toThrow('time budget');
  await vi.advanceTimersByTimeAsync(4999);
  expect(worker.terminate).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(1);
  await rejection;
  expect(worker.terminate).toHaveBeenCalledOnce();
  vi.useRealTimers();
});
it('gives each step of an opening its own time, and ends the decoder in the step that stalls', async () => {
  vi.useFakeTimers();
  try {
    const update = new Uint8Array(1024 * 1024);
    const digest = new Uint8Array(32);
    const open = (started = true) => {
      const worker = stalledWorker();
      const fold = new Fold(worker as unknown as Worker);
      const pending = fold.run({ type: 'apply', updates: [update] }, false, {
        baseline: { source: '', title: '', update, sourceDigest: digest, commitment: digest },
        checkpoints: Array.from({ length: 20 }, (_, i) => ({
          namespace: 'content' as const,
          writer: String(i),
          update: new Uint8Array(1),
        })),
      });
      const rejection = expect(pending).rejects.toThrow('time budget');
      const { id } = worker.postMessage.mock.calls[0]![0];
      const say = (data: unknown) => worker.onmessage?.({ data });
      if (started) say({ started: true });
      return { worker, rejection, id, say };
    };

    // Silent from the start: the baseline's 2 s and 1 s for its MiB, not the sum of all steps.
    const silent = open();
    await vi.advanceTimersByTimeAsync(2999);
    expect(silent.worker.terminate).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(silent.worker.terminate).toHaveBeenCalledOnce();
    await silent.rejection;

    // Steps that each stay within their time may together take longer than any one of them.
    const slow = open();
    for (let step = 1; step <= 21; step++) {
      await vi.advanceTimersByTimeAsync(1900);
      slow.say({ id: slow.id, step });
    }
    await vi.advanceTimersByTimeAsync(2999);
    expect(slow.worker.terminate).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(slow.worker.terminate).toHaveBeenCalledOnce();
    await slow.rejection;

    // Only the next step of the pending command counts.
    for (const steps of [
      [2],
      [1, 1],
      [0],
      [1, 3],
      ['1'],
      Array.from({ length: 22 }, (_, i) => i + 1),
    ]) {
      const wrong = open();
      steps.slice(0, -1).forEach((step) => wrong.say({ id: wrong.id, step }));
      expect(wrong.worker.terminate).not.toHaveBeenCalled();
      wrong.say({ id: wrong.id, step: steps.at(-1) });
      expect(wrong.worker.terminate).toHaveBeenCalledOnce();
      await wrong.rejection;
    }
    for (const data of [
      { id: 99, step: 1 },
      { id: 1, step: 1, more: true },
    ]) {
      const wrong = open();
      wrong.say(data);
      expect(wrong.worker.terminate).toHaveBeenCalledOnce();
      await wrong.rejection;
    }
    const early = open(false);
    early.say({ id: early.id, step: 1 });
    expect(early.worker.terminate).toHaveBeenCalledOnce();
    await early.rejection;
  } finally {
    vi.useRealTimers();
  }
});
it('permits only one in-flight decoder and clears it on route cleanup', async () => {
  const worker = { postMessage: vi.fn(), terminate: vi.fn(), onerror: null, onmessage: null };
  const fold = new Fold(worker as unknown as Worker);
  const pending = fold.run({ type: 'apply', updates: [] });
  const rejection = expect(pending).rejects.toThrow('failed');
  await expect(fold.run({ type: 'apply', updates: [] })).rejects.toThrow('unavailable');
  fold.close();
  await rejection;
});
it('gives a checkpoint the read bound while keeping the write tail budget unchanged', async () => {
  const worker = { postMessage: vi.fn(), terminate: vi.fn(), onerror: null, onmessage: null };
  const fold = new Fold(worker as unknown as Worker);
  await expect(
    fold.run({ type: 'check', updates: [new Uint8Array(WRITE_TAIL_BYTES + 1)] }),
  ).rejects.toThrow('capacity');
  await expect(
    fold.run({ type: 'checkpoint', update: new Uint8Array(24 * 1024 * 1024 + 1) }),
  ).rejects.toThrow('checkpoint capacity');
  expect(worker.postMessage).not.toHaveBeenCalled();
  const accepted = fold.run({ type: 'checkpoint', update: new Uint8Array(300 * 1024) });
  expect(worker.postMessage).toHaveBeenCalledOnce();
  const rejection = expect(accepted).rejects.toThrow('failed');
  fold.close();
  await rejection;
});

it('rejects unadmitted own writers and malformed raw maps from the Worker', async () => {
  for (const own of [
    {
      '00000000-0000-4000-8000-000000000002': {
        threads: {},
        messages: {},
        intents: {},
        replies: {},
      },
    },
    {
      '00000000-0000-4000-8000-000000000001': {
        threads: [],
        messages: {},
        intents: {},
        replies: {},
      },
    },
    {
      '00000000-0000-4000-8000-000000000001': {
        threads: {},
        messages: { id: { body: 42 } },
        intents: {},
        replies: {},
      },
    },
  ]) {
    const worker = {
      postMessage: vi.fn(),
      terminate: vi.fn(),
      onerror: null,
      onmessage: null as unknown as (event: unknown) => void,
    };
    const fold = new Fold(worker as unknown as Worker);
    const pending = fold.run({
      type: 'apply',
      updates: [],
      own: [{ writer: '00000000-0000-4000-8000-000000000001', update: new Uint8Array([0, 0]) }],
    });
    const rejected = expect(pending).rejects.toThrow();
    worker.onmessage({ data: { id: 1, source: '', title: '', update: new Uint8Array(), own } });
    await rejected;
    expect(worker.terminate).toHaveBeenCalledOnce();
  }
});
it('bounds aggregate content and own input before posting to the Worker', async () => {
  const worker = { postMessage: vi.fn(), terminate: vi.fn(), onerror: null, onmessage: null };
  const fold = new Fold(worker as unknown as Worker);
  await expect(
    fold.run({
      type: 'check',
      updates: [new Uint8Array(WRITE_TAIL_BYTES)],
      own: [{ writer: '00000000-0000-4000-8000-000000000001', update: new Uint8Array([0, 0]) }],
    }),
  ).rejects.toThrow('capacity');
  expect(worker.postMessage).not.toHaveBeenCalled();
  fold.close();
});

it('preserves creation attribution from the strict Worker result without using it as authority', async () => {
  const worker = {
    postMessage: vi.fn(),
    terminate: vi.fn(),
    onerror: null,
    onmessage: null as unknown as (event: unknown) => void,
  };
  const fold = new Fold(worker as unknown as Worker);
  const pending = fold.run({ type: 'apply', updates: [] });
  worker.onmessage({
    data: {
      id: 1,
      source: 'page',
      title: 'Title',
      originalAuthor: '<creator>',
      publisherAgent: 'later-agent',
      own: {},
      update: new Uint8Array(),
    },
  });
  expect((await pending).originalAuthor).toBe('<creator>');
  expect(worker.terminate).not.toHaveBeenCalled();
  fold.close();
});
it('rejects malformed original-author labels at the parent projection boundary', async () => {
  for (const originalAuthor of ['', 1, 'line\nbreak', '🚀'.repeat(33)]) {
    const worker = {
      postMessage: vi.fn(),
      terminate: vi.fn(),
      onerror: null,
      onmessage: null as unknown as (event: unknown) => void,
    };
    const fold = new Fold(worker as unknown as Worker);
    const pending = fold.run({ type: 'apply', updates: [] });
    const rejected = expect(pending).rejects.toThrow();
    worker.onmessage({
      data: { id: 1, source: '', title: '', originalAuthor, own: {}, update: new Uint8Array() },
    });
    await rejected;
    expect(worker.terminate).toHaveBeenCalledOnce();
  }
});
it('admits a layout only as the kind alone, or a canvas with its trimmed one-line reason', () => {
  const page = { source: '', title: '' };
  for (const ok of [
    {},
    { layout: 'column' },
    { layout: 'full' },
    { layout: 'canvas', layoutReason: 'A status board' },
    { layout: 'canvas', layoutReason: 'x'.repeat(1024) },
  ])
    expect(() => validateProjection({ ...page, ...ok })).not.toThrow();
  for (const bad of [
    { layout: 'freeform' },
    { layout: 'wide' },
    { layout: 1 },
    { layout: 'canvas' },
    { layout: 'canvas', layoutReason: '' },
    { layout: 'canvas', layoutReason: ' padded ' },
    { layout: 'canvas', layoutReason: 'two\nlines' },
    { layout: 'canvas', layoutReason: 'x'.repeat(1025) },
    { layout: 'canvas', layoutReason: '🚀'.repeat(257) },
    { layout: 'column', layoutReason: 'not for a column' },
    { layoutReason: 'orphan reason' },
    { layout: 'column', pageType: 'shell', shell: {} },
  ])
    expect(() => validateProjection({ ...page, ...bad }), JSON.stringify(bad)).toThrow();
});
it('preserves layout from the strict Worker result and refuses a malformed one', async () => {
  const run = async (data: Record<string, unknown>) => {
    const worker = {
      postMessage: vi.fn(),
      terminate: vi.fn(),
      onerror: null,
      onmessage: null as unknown as (event: unknown) => void,
    };
    const fold = new Fold(worker as unknown as Worker);
    const pending = fold.run({ type: 'apply', updates: [] });
    worker.onmessage({
      data: { id: 1, source: '', title: '', own: {}, update: new Uint8Array(), ...data },
    });
    return { pending, worker, fold };
  };
  const ok = await run({ layout: 'canvas', layoutReason: 'A board' });
  const result = await ok.pending;
  expect(result.layout).toBe('canvas');
  expect(result.layoutReason).toBe('A board');
  ok.fold.close();
  for (const bad of [{ layout: 'wide' }, { layout: 'canvas' }, { layoutReason: 'orphan' }]) {
    const rejected = await run(bad);
    await expect(rejected.pending).rejects.toThrow();
    expect(rejected.worker.terminate).toHaveBeenCalledOnce();
  }
});
const recipient = {
  machineId: '40000000-0000-4000-8000-000000000001',
  agentId: '50000000-0000-1000-8000-000000000001',
};
it('admits only complete canonical creation preferences without inferring missing provenance', () => {
  expect(() =>
    validateProjection({ source: '', title: '', creationRecipient: recipient }),
  ).not.toThrow();
  expect(() => validateProjection({ source: '', title: '' })).not.toThrow();
  for (const bad of [
    null,
    {},
    { machineId: recipient.machineId },
    { ...recipient, extra: true },
    { ...recipient, machineId: recipient.agentId },
    { ...recipient, agentId: '00000000-0000-0000-0000-000000000000' },
    { ...recipient, agentId: 'ABCDEF00-0000-1000-8000-000000000001' },
  ]) {
    expect(() => validateProjection({ source: '', title: '', creationRecipient: bad })).toThrow();
  }
});
it('checks the signed baseline separately from the single final answer after checkpoints', async () => {
  const vector = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/baseline-v1.json', import.meta.url), 'utf8'),
  )[0];
  const decode = (value: string) => new Uint8Array(Buffer.from(value, 'base64url'));
  const baseline = {
    source: vector.source,
    title: vector.title,
    update: decode(vector.update),
    sourceDigest: decode(vector.sourceDigest),
    commitment: decode(vector.commitment),
  };
  const writer = '40000000-0000-4000-8000-000000000001';
  const opening = {
    baseline,
    checkpoints: [
      { namespace: 'content' as const, writer, update: pageUpdate('changed', baseline.update) },
      { namespace: 'own' as const, writer, update: new Uint8Array([0, 0]) },
    ],
  };
  vi.resetModules();
  const surface = {
    onmessage: null as unknown as (event: { data: unknown }) => Promise<void>,
    postMessage: vi.fn(),
  };
  vi.stubGlobal('self', surface);
  try {
    await import('../src/fold.worker.js');
    surface.postMessage.mockClear();
    const worker = stalledWorker();
    const fold = new Fold(worker as unknown as Worker);
    const pending = fold.run({ type: 'apply', updates: [] }, false, opening);
    expect(worker.postMessage).toHaveBeenCalledOnce();
    const data = worker.postMessage.mock.calls[0]![0];
    expect(data.prefix.baseline).not.toHaveProperty('source');
    await surface.onmessage({ data });
    const steps = surface.postMessage.mock.calls.map(([message]) => message);
    const reply = steps.pop();
    expect(steps).toEqual([1, 2, 3].map((step) => ({ id: data.id, step })));
    worker.onmessage!({ data: { started: true } });
    for (const step of steps) worker.onmessage!({ data: step });
    expect(reply.baseline).toEqual({ source: vector.source, title: vector.title });
    worker.onmessage!({ data: reply });
    await expect(pending).resolves.toMatchObject({
      source: 'changed',
      own: { [writer]: { threads: {} } },
    });
    for (const proof of [
      undefined,
      { ...reply.baseline, source: 'wrong' },
      { ...reply.baseline, title: 'wrong' },
    ]) {
      const bad = stalledWorker();
      const other = new Fold(bad as unknown as Worker);
      const rejected = other.run({ type: 'apply', updates: [] }, false, opening);
      bad.onmessage!({ data: { started: true } });
      for (const step of steps) bad.onmessage!({ data: step });
      expect(bad.terminate).not.toHaveBeenCalled();
      bad.onmessage!({ data: { ...reply, baseline: proof } });
      await expect(rejected).rejects.toThrow('Decoder failed or exceeded its time budget');
      await expect(other.run({ type: 'apply', updates: [] })).rejects.toThrow('invalid output');
      expect(bad.terminate).toHaveBeenCalledOnce();
    }
    // An answer before all steps are done is not the answer.
    const skipped = stalledWorker();
    const early = new Fold(skipped as unknown as Worker).run(
      { type: 'apply', updates: [] },
      false,
      opening,
    );
    skipped.onmessage!({ data: { started: true } });
    skipped.onmessage!({ data: reply });
    await expect(early).rejects.toThrow('Decoder failed');
    expect(skipped.terminate).toHaveBeenCalledOnce();
    fold.close();
  } finally {
    vi.unstubAllGlobals();
  }
});

it('the actual Worker preserves both independent baseline encodings through source edits and a rename', async () => {
  const vectors = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/baseline-v1.json', import.meta.url), 'utf8'),
  );
  const decode = (value: string) => new Uint8Array(Buffer.from(value, 'base64url'));
  for (const vector of vectors) {
    for (const alternate of vector.alternateUpdate ? [false, true] : [false]) {
      vi.resetModules();
      const surface = {
        onmessage: null as unknown as (event: {
          data: { id: number; command: FoldCommand };
        }) => Promise<void>,
        postMessage: vi.fn(),
      };
      vi.stubGlobal('self', surface);
      try {
        await import('../src/fold.worker.js');
        const send = async (command: FoldCommand) => {
          surface.postMessage.mockClear();
          await surface.onmessage({ data: { id: 1, command } });
          return surface.postMessage.mock.calls[0][0];
        };
        if (vector.alternateUpdate) {
          const wrong = await send({
            type: 'baseline',
            title: vector.title,
            sourceDigest: decode(vector.sourceDigest),
            update: decode(alternate ? vector.alternateUpdate : vector.update),
            commitment: decode(alternate ? vector.commitment : vector.alternateCommitment),
          });
          expect(wrong.error).toBe('Rejected content update');
        }
        const baseline = await send({
          type: 'baseline',
          title: vector.title,
          sourceDigest: decode(vector.sourceDigest),
          update: decode(alternate ? vector.alternateUpdate : vector.update),
          commitment: decode(alternate ? vector.alternateCommitment : vector.commitment),
        });
        expect(baseline.error).toBeUndefined();
        expect(baseline.creationRecipient).toEqual(vector.creationRecipient);
        expect(baseline.layout).toBe(vector.layout);
        expect(baseline.layoutReason).toBe(vector.layoutReason);
        const edit = pageUpdate(
          '<p>Later source</p>',
          decode(alternate ? vector.alternateUpdate : vector.update),
        );
        const applied = await send({ type: 'apply', updates: [edit] });
        expect(applied.source).toBe('<p>Later source</p>');
        expect(applied.creationRecipient).toEqual(vector.creationRecipient);
        expect(applied.layout).toBe(vector.layout);
        expect(applied.layoutReason).toBe(vector.layoutReason);
        // A rename (#6709) stores only a new `meta.title` from another writer, as the native child
        // writes it. This fold is unchanged by it, so a reader built before the rename existed
        // folds it the same way: the title changes and nothing else does.
        const doc = new Y.Doc();
        Y.applyUpdate(doc, decode(alternate ? vector.alternateUpdate : vector.update));
        Y.applyUpdate(doc, edit);
        const seen = Y.encodeStateVector(doc);
        doc.getMap('meta').set('title', 'Launch plan 🚀');
        const renamed = await send({ type: 'apply', updates: [Y.encodeStateAsUpdate(doc, seen)] });
        expect(renamed.error).toBeUndefined();
        expect(renamed).toEqual({ ...applied, title: 'Launch plan 🚀' });
      } finally {
        vi.unstubAllGlobals();
      }
    }
  }
});

it('rejects a present undefined creation recipient projection', () => {
  expect(() =>
    validateProjection({ source: '', title: '', creationRecipient: undefined }),
  ).toThrow();
});
it('rejects encoded undefined creation metadata without changing committed Worker state', async () => {
  vi.resetModules();
  const surface = {
    onmessage: null as unknown as (event: {
      data: { id: number; command: FoldCommand };
    }) => Promise<void>,
    postMessage: vi.fn(),
  };
  vi.stubGlobal('self', surface);
  const Y = await import('yjs');
  const doc = new Y.Doc();
  try {
    await import('../src/fold.worker.js');
    const send = async (command: FoldCommand) => {
      surface.postMessage.mockClear();
      await surface.onmessage({ data: { id: 1, command } });
      return surface.postMessage.mock.calls[0][0];
    };
    doc.getText('html').insert(0, 'Committed source');
    doc.getMap('meta').set('title', 'Committed title');
    const initial = await send({ type: 'apply', updates: [Y.encodeStateAsUpdate(doc)] });
    expect(initial.error).toBeUndefined();
    expect(Object.hasOwn(initial, 'creationRecipient')).toBe(false);
    const vector = Y.encodeStateVector(doc);
    doc.getMap('meta').set('creationRecipient', undefined);
    doc.getText('html').insert(0, 'Untrusted change ');
    const update = Y.encodeStateAsUpdate(doc, vector);
    const decoded = new Y.Doc();
    try {
      Y.applyUpdate(decoded, Y.encodeStateAsUpdate(doc));
      expect(decoded.getMap('meta').has('creationRecipient')).toBe(true);
      expect(decoded.getMap('meta').get('creationRecipient')).toBeUndefined();
    } finally {
      decoded.destroy();
    }
    const rejected = await send({ type: 'apply', updates: [update] });
    expect(rejected.error).toBe('Rejected content update');
    const unchanged = await send({ type: 'apply', updates: [] });
    expect(unchanged.error).toBeUndefined();
    expect(unchanged.source).toBe('Committed source');
    expect(unchanged.title).toBe('Committed title');
    expect(Object.hasOwn(unchanged, 'creationRecipient')).toBe(false);
  } finally {
    doc.destroy();
    vi.unstubAllGlobals();
  }
});
it('closes the parent fold for a successful reply with a present undefined creation recipient', async () => {
  const worker = {
    postMessage: vi.fn(),
    terminate: vi.fn(),
    onerror: null,
    onmessage: null as unknown as (event: unknown) => void,
  };
  const fold = new Fold(worker as unknown as Worker);
  const pending = fold.run({ type: 'apply', updates: [] });
  const rejected = expect(pending).rejects.toThrow();
  worker.onmessage({
    data: {
      id: 1,
      source: 'Untrusted source',
      title: '',
      creationRecipient: undefined,
      own: {},
      update: new Uint8Array(),
    },
  });
  await rejected;
  expect(worker.terminate).toHaveBeenCalledOnce();
  await expect(fold.run({ type: 'apply', updates: [] })).rejects.toThrow('unavailable');
});

it('carries admitted attachments through the parent', async () => {
  const corpus = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/attachment-v1.json', import.meta.url), 'utf8'),
  );
  const projection = JSON.parse(
    corpus.cases.find((c: { name: string }) => c.name === 'projection-document').input,
  );
  const worker = {
    postMessage: vi.fn(),
    terminate: vi.fn(),
    onerror: null,
    onmessage: null as unknown as (event: unknown) => void,
  };
  const fold = new Fold(worker as unknown as Worker);
  const pending = fold.run({ type: 'apply', updates: [] });
  worker.onmessage({
    data: {
      id: 1,
      source: projection.html,
      title: projection.meta.title,
      attachments: projection.meta.attachments,
      own: {},
      update: new Uint8Array([0, 0]),
    },
  });
  const initial = await pending;
  expect(initial.attachments).toEqual(projection.meta.attachments);
  fold.close();
});

it('keeps creator and question metadata on ordinary pages', () => {
  const vectors = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/question-metadata-v1.json', import.meta.url),
      'utf8',
    ),
  );
  for (const entry of vectors.cases.filter((entry: { valid: boolean }) => entry.valid)) {
    const metadata = { [entry.kind === 'creator' ? 'creator' : 'questions']: entry.value };
    expect(() => validateProjection({ source: '', title: 'Page', ...metadata })).not.toThrow();
    expect(() =>
      validateProjection({
        source: '',
        title: 'Dashboard',
        pageType: 'shell',
        shell: { version: 1, items: {}, order: [] },
        ...metadata,
      }),
    ).toThrow();
  }
});

it('validates the manual page state in content projections', () => {
  const page = { source: '<p>page</p>', title: 'Page' };
  for (const pageState of ['todo', 'in-progress', 'done'])
    expect(() => validateProjection({ ...page, pageState })).not.toThrow();
  for (const pageState of ['blocked', null, 1])
    expect(() => validateProjection({ ...page, pageState })).toThrow();
  const shell = {
    source: '',
    title: 'Shell',
    pageType: 'shell' as const,
    shell: { version: 1 as const, items: {}, order: [] },
  };
  expect(() => validateProjection({ ...shell, pageState: 'done' })).toThrow();
});

it('reports fixed reasons for a busy or closed decoder without copying worker errors', async () => {
  const worker = {
    postMessage: vi.fn(),
    terminate: vi.fn(),
    onerror: null as null | ((event: unknown) => void),
    onmessage: null as null | ((event: unknown) => void),
  };
  const fold = new Fold(worker as unknown as Worker);
  const pending = fold.run({ type: 'apply', updates: [] });
  const rejected = expect(pending).rejects.toThrow('Decoder failed or exceeded its time budget');
  await expect(fold.run({ type: 'apply', updates: [] })).rejects.toThrow(
    'Decoder unavailable: busy',
  );
  worker.onerror?.({ message: 'PRIVATE_WORKER_ERROR' });
  await rejected;
  const failure = await fold.run({ type: 'apply', updates: [] }).catch((error: Error) => error);
  if (!(failure instanceof Error)) throw new Error('Expected decoder rejection');
  expect(failure.message).toBe('Decoder unavailable: worker error');
  expect(failure.message).not.toContain('PRIVATE_WORKER_ERROR');
});

it('reports fixed closed reasons for invalid output, timeout, posting failure, and normal close', async () => {
  for (const [kind, message] of [
    ['invalid', 'Decoder unavailable: invalid output'],
    ['timeout', 'Decoder unavailable: timeout'],
    ['post', 'Decoder unavailable: post failed'],
    ['close', 'Decoder unavailable: closed'],
  ] as const) {
    vi.useFakeTimers();
    const worker = {
      postMessage: vi.fn(() => {
        if (kind === 'post') throw new Error('PRIVATE_POST_ERROR');
      }),
      terminate: vi.fn(),
      onerror: null as null | ((event: unknown) => void),
      onmessage: null as null | ((event: unknown) => void),
    };
    const fold = new Fold(worker as unknown as Worker);
    const pending = fold.run({ type: 'apply', updates: [] });
    const rejected = expect(pending).rejects.toThrow('Decoder failed or exceeded its time budget');
    if (kind === 'invalid') worker.onmessage?.({ data: { id: 1, secret: 'PRIVATE_OUTPUT' } });
    else if (kind === 'timeout') {
      worker.onmessage?.({ data: { started: true } });
      await vi.advanceTimersByTimeAsync(2000);
    } else if (kind === 'close') fold.close();
    await rejected;
    const error = await fold.run({ type: 'apply', updates: [] }).catch((reason: Error) => reason);
    if (!(error instanceof Error)) throw new Error('Expected decoder rejection');
    expect(error.message).toBe(message);
    expect(error.message).not.toContain('PRIVATE_');
    vi.useRealTimers();
  }
});

it('gives a decoder its time only once its script runs, and gives up on one that never starts', async () => {
  vi.useFakeTimers();
  try {
    for (const starts of [true, false]) {
      const worker = stalledWorker();
      const fold = new Fold(worker as unknown as Worker);
      const rejected = expect(fold.run({ type: 'apply', updates: [] })).rejects.toThrow(
        'Decoder failed or exceeded its time budget',
      );
      await vi.advanceTimersByTimeAsync(19_000);
      expect(worker.terminate).not.toHaveBeenCalled();
      if (starts) {
        worker.onmessage?.({ data: { started: true } });
        await vi.advanceTimersByTimeAsync(1999);
        expect(worker.terminate).not.toHaveBeenCalled();
        await vi.advanceTimersByTimeAsync(1);
      } else await vi.advanceTimersByTimeAsync(1000);
      expect(worker.terminate).toHaveBeenCalledOnce();
      await rejected;
    }
  } finally {
    vi.useRealTimers();
  }
});

it('opens a writer with retired proposal records and retains them when a new comment is appended', async () => {
  vi.resetModules();
  const surface = {
    onmessage: null as unknown as (event: {
      data: { id: number; command: FoldCommand };
    }) => Promise<void>,
    postMessage: vi.fn(),
  };
  vi.stubGlobal('self', surface);
  const doc = new Y.Doc();
  const replay = new Y.Doc();
  try {
    await import('../src/fold.worker.js');
    const { readThreads } = await import('../src/thread-records.js');
    const send = async (command: FoldCommand) => {
      surface.postMessage.mockClear();
      await surface.onmessage({ data: { id: 1, command } });
      return surface.postMessage.mock.calls[0][0];
    };
    const vector = JSON.parse(
      readFileSync(
        new URL('../../../contracts/vectors/discussion-v1.json', import.meta.url),
        'utf8',
      ),
    );
    const thread = vector.thread;
    const writer = thread.senderDevice as string;
    const retiredId = '00000000-0000-4000-8000-000000000099';
    const old = {
      ...thread,
      threadId: retiredId,
      anchor: null,
      proposal: {
        proposalId: retiredId,
        title: 'Retired proposal',
        body: 'Keep these historical bytes.',
        proposer: {
          machineId: '40000000-0000-4000-8000-000000000001',
          agentId: '50000000-0000-1000-8000-000000000001',
          label: 'Proposer',
        },
      },
    };
    const decision = {
      ...thread,
      kind: 'proposal-decision',
      actionId: '60000000-0000-4000-8000-000000000002',
      thread: { writer, id: retiredId },
      previous: null,
      decision: 'approved',
    };
    delete decision.threadId;
    delete decision.anchor;
    delete decision.resolved;
    const oldKey = `${retiredId}:1`;
    const decisionKey = `${decision.actionId}:proposal-decision`;
    doc.getMap('threads').set(oldKey, old);
    doc.getMap('threads').set(`${thread.threadId}:1`, thread);
    doc.getMap('messages').set(decisionKey, decision);
    const source = new Y.Doc();
    source.getText('html').insert(0, '<p>Still readable</p>');
    source.getMap('meta').set('title', 'Page');
    const opened = await send({
      type: 'apply',
      updates: [Y.encodeStateAsUpdate(source)],
      own: [{ writer, update: Y.encodeStateAsUpdate(doc) }],
    });
    expect(opened.error).toBeUndefined();
    expect(opened.source).toBe('<p>Still readable</p>');
    expect(opened.own[writer].threads[oldKey]).toBeUndefined();
    expect(opened.own[writer].messages[decisionKey]).toBeUndefined();
    const list = () =>
      readThreads(
        opened.own,
        vector.scope,
        () => new Uint8Array(32),
        () => true,
      );
    expect(list().map((entry) => entry.threadId)).toEqual([thread.threadId]);
    const comment = { ...vector.comment, senderDevice: writer };
    const commentKey = `${comment.messageId}:1`;
    const appended = await send({
      type: 'prepare-own',
      writer,
      records: [{ root: 'messages', key: commentKey, value: comment }],
    });
    expect(appended.error).toBeUndefined();
    const updated = await send({
      type: 'apply',
      updates: [],
      own: [{ writer, update: appended.update }],
    });
    expect(updated.error).toBeUndefined();
    const threads = readThreads(
      updated.own,
      vector.scope,
      () => new Uint8Array(32),
      () => true,
    );
    expect(threads).toHaveLength(1);
    expect(threads[0].comments.map((entry) => entry.body)).toEqual([comment.body]);
    const encoded = await send({ type: 'encode-own', writer });
    expect(encoded.error).toBeUndefined();
    Y.applyUpdate(replay, encoded.update);
    expect(replay.getMap('threads').get(oldKey)).toEqual(old);
    expect(replay.getMap('messages').get(decisionKey)).toEqual(decision);
    expect(replay.getMap('messages').get(commentKey)).toEqual(comment);
    const state = Y.encodeStateVector(replay);
    replay.getMap('messages').delete(decisionKey);
    const removal = await send({
      type: 'apply',
      updates: [],
      own: [{ writer, update: Y.encodeStateAsUpdate(replay, state) }],
    });
    expect(removal.error).toBeDefined();
    const overwrite = await send({
      type: 'prepare-own',
      writer,
      records: [{ root: 'threads', key: oldKey, value: { ...thread, threadId: retiredId } }],
    });
    // Refused with an empty answer: nothing is written, and the decoder goes on.
    expect(overwrite.error).toBeUndefined();
    expect(overwrite.update).toHaveLength(0);
    source.destroy();
  } finally {
    doc.destroy();
    replay.destroy();
    vi.unstubAllGlobals();
  }
});

it('applies only a block patch tied to the committed Worker response', async () => {
  const worker = {
    postMessage: vi.fn(),
    terminate: vi.fn(),
    onmessage: null as unknown as (event: unknown) => void,
  };
  const fold = new Fold(worker as unknown as Worker);
  const first = '10000000-0000-4000-8000-000000000001';
  const second = '10000000-0000-4000-8000-000000000002';
  const block = {
    type: 'paragraph',
    parent: 'root',
    pos: 'V',
    props: {},
    text: { s: 'old', marks: [] },
  };
  const page = {
    source: '',
    title: 'Blocks',
    pageType: 'blocks',
    own: {},
    update: new Uint8Array(),
  };
  const command = { type: 'apply' as const, updates: [] };

  const initial = fold.run(command);
  worker.onmessage({ data: { id: 1, ...page, blocks: { [first]: block, [second]: block } } });
  const before = await initial;

  const changed = { ...block, pos: 'W', text: { s: 'new', marks: [] } };
  const incremental = fold.run(command, true);
  expect(worker.postMessage).toHaveBeenLastCalledWith({
    id: 2,
    command: { ...command, blockBase: 1 },
  });
  worker.onmessage({
    data: {
      id: 2,
      ...page,
      blockPatch: { base: 1, changes: { [first]: changed, [second]: null } },
    },
  });
  expect((await incremental).blocks).toEqual({ [first]: changed });
  expect(before.blocks).toEqual({ [first]: block, [second]: block });

  const stale = fold.run(command, true);
  const rejection = expect(stale).rejects.toThrow('Decoder failed');
  worker.onmessage({ data: { id: 3, ...page, blockPatch: { base: 1, changes: {} } } });
  await rejection;
  expect(worker.terminate).toHaveBeenCalledOnce();
});
