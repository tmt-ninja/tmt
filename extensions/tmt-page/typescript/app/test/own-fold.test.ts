import { readFileSync } from 'node:fs';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import * as Y from 'yjs';
import { binary, digest, frame, text } from '@tmt/colab-client';
import { UPDATE_BYTES } from '../src/fold-protocol.js';
import type { FoldCommand, FoldResult } from '../src/fold-protocol.js';
import { pageUpdate } from './update-fixtures.js';
const v = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/own-v1.json', import.meta.url), 'utf8'),
);
const a = '00000000-0000-4000-8000-000000000001';
const b = '00000000-0000-4000-8000-000000000002';
const bytes = (raw: string) => binary(raw, 4 * 1024 * 1024);

it('uses the shared metadata grammar and refuses replacement or removal of terminal receipts', async () => {
  const vectors = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/editor-metadata-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const run = await worker();
  for (const c of [...vectors.requests, ...vectors.results]) {
    const prepare = run({
      type: 'prepare-own',
      writer: a,
      records: [{ root: c.root, key: c.key, value: c.record }],
    });
    if (c.valid)
      expect((await prepare).own[a][c.root as 'messages' | 'intents'][c.key], c.name).toEqual(
        c.record,
      );
    else await expect(prepare, c.name).rejects.toThrow();
  }
  const first = vectors.results[0];
  for (const remove of [false, true]) {
    const run = await worker();
    const prepared = await run({
      type: 'prepare-own',
      writer: a,
      records: [{ root: first.root, key: first.key, value: first.record }],
    });
    const before = await run({
      type: 'apply',
      updates: [],
      own: [{ writer: a, update: prepared.update }],
    });
    const doc = new Y.Doc();
    Y.applyUpdate(doc, prepared.update);
    const vector = Y.encodeStateVector(doc);
    if (remove) doc.getMap('messages').delete(first.key);
    else
      doc.getMap('messages').set(first.key, {
        ...first.record,
        result: { ...first.record.result, revision: `v1:${'1'.repeat(64)}` },
      });
    await expect(
      run({
        type: 'apply',
        updates: [],
        own: [{ writer: a, update: Y.encodeStateAsUpdate(doc, vector) }],
      }),
    ).rejects.toThrow('Rejected content update');
    expect((await run({ type: 'apply', updates: [] })).own).toEqual(before.own);
    // This complete changed document is valid on its own. Only changing an already admitted
    // immutable key is refused; the assertion is not satisfied by malformed test bytes.
    const fresh = await worker();
    const admitted = await fresh({
      type: 'apply',
      updates: [],
      own: [{ writer: a, update: Y.encodeStateAsUpdate(doc) }],
    });
    expect(admitted.own[a].messages).toEqual(doc.getMap('messages').toJSON());
    doc.destroy();
  }
});
afterEach(() => vi.unstubAllGlobals());
async function worker() {
  vi.resetModules();
  let result: FoldResult & { error?: string };
  const host = {
    onmessage: null as unknown as (event: unknown) => Promise<void>,
    postMessage(value: typeof result) {
      result = structuredClone(value);
    },
  };
  vi.stubGlobal('self', host);
  await import('../src/fold.worker.js');
  let id = 0;
  return async (command: FoldCommand) => {
    await host.onmessage({ data: { id: ++id, command } });
    if (result.error) throw new Error(result.error);
    return result;
  };
}
it('matches native raw own projections and isolates colliding keys and client IDs by writer', async () => {
  const run = await worker();
  await run({ type: 'checkpoint', writer: a, update: bytes(v.checkpoint) });
  const prefix = await run({
    type: 'apply',
    updates: [],
    own: [{ writer: b, update: bytes(v.checkpoint) }],
  });
  expect(prefix.own[a]).toEqual(v.expectedPrefix);
  expect(prefix.own[b]).toEqual(v.expectedPrefix);
  const final = await run({
    type: 'apply',
    updates: [],
    own: [{ writer: a, update: bytes(v.tail) }],
  });
  expect(final.own[a]).toEqual(v.expected);
  expect(final.own[b]).toEqual(v.expectedPrefix);
  expect(final.source).toBe('');
  const content = await run({ type: 'apply', updates: [pageUpdate('content only')] });
  expect(content.source).toBe('content only');
  expect(content.own).toEqual(final.own);
});
it('checks do not commit own drafts and failed combined candidates change no committed document', async () => {
  const run = await worker();
  await run({ type: 'check', updates: [], own: [{ writer: a, update: bytes(v.checkpoint) }] });
  const unchanged = await run({ type: 'apply', updates: [] });
  expect(unchanged.own).toEqual({});
  await expect(
    run({
      type: 'apply',
      updates: [pageUpdate('must not commit')],
      own: [{ writer: a, update: bytes(v.negative[0].update) }],
    }),
  ).rejects.toThrow();
  const committed = await run({ type: 'apply', updates: [] });
  expect(committed.source).toBe('');
  expect(committed.own).toEqual({});
});
it('preserves pending structs and delete sets across unpublished steps; final checks reject missing dependencies', async () => {
  const run = await worker();
  await run({ type: 'checkpoint', writer: a, update: bytes(v.tail) });
  await run({ type: 'checkpoint', writer: b, update: bytes(v.checkpoint) });
  await run({ type: 'checkpoint', writer: a, update: bytes(v.checkpoint) });
  const final = await run({ type: 'apply', updates: [] });
  expect(final.own[a]).toEqual(v.expected);
  const empty = await worker();
  await empty({ type: 'checkpoint', writer: a, update: bytes(v.tail) });
  await expect(empty({ type: 'apply', updates: [] })).rejects.toThrow();
});
it('shared negatives reject with positive controls and UTF-8 body boundary passes', async () => {
  const run = await worker();
  await run({ type: 'apply', updates: [], own: [{ writer: a, update: bytes(v.bodyBoundary) }] });
  for (const negative of v.negative) {
    const fresh = await worker();
    await expect(
      fresh({ type: 'apply', updates: [], own: [{ writer: a, update: bytes(negative.update) }] }),
      negative.name,
    ).rejects.toThrow();
  }
  const fresh = await worker();
  await expect(fresh({ type: 'apply', updates: [bytes(v.checkpoint)] })).rejects.toThrow();
});
it('page thread cap counts colliding writer maps separately at 1000 and rejects 1001', async () => {
  const run = await worker();
  const at = await run({
    type: 'apply',
    updates: [],
    own: [a, b].map((writer) => ({ writer, update: bytes(v.threadBatch) })),
  });
  expect(Object.keys(at.own[a].threads).length + Object.keys(at.own[b].threads).length).toBe(1000);
  await expect(
    run({ type: 'apply', updates: [], own: [{ writer: a, update: bytes(v.extraThread) }] }),
  ).rejects.toThrow();
  expect((await run({ type: 'apply', updates: [] })).own).toEqual(at.own);
});

it('bounds aggregate content and all own state rather than allocating 24 MiB per writer', async () => {
  const run = await worker(),
    doc = new Y.Doc();
  doc.clientID = 1264;
  doc.getMap('replies').set('large', 'x'.repeat(12 * 1024 * 1024 + 64));
  const update = Y.encodeStateAsUpdate(doc);
  doc.destroy();
  await run({ type: 'checkpoint', writer: a, update });
  await expect(run({ type: 'checkpoint', writer: b, update })).rejects.toThrow();
  const after = await run({ type: 'apply', updates: [] });
  expect(Object.keys(after.own)).toEqual([a]);
  expect(after.own[a].replies.large).toHaveLength(12 * 1024 * 1024 + 64);
});

it('prepares immutable own records without publishing until the durable append is admitted', async () => {
  const run = await worker();
  const value = {
    version: 1,
    kind: 'ask-state',
    operationId: a,
    revision: '1',
    state: 'dispatching',
    requestId: null,
    reason: null,
  };
  const prepared = await run({
    type: 'prepare-own',
    writer: a,
    records: [{ root: 'messages', key: `${a}:1`, value }],
  });
  expect(prepared.own[a].messages[`${a}:1`]).toEqual(value);
  expect((await run({ type: 'apply', updates: [] })).own).toEqual({});
  const admitted = await run({
    type: 'apply',
    updates: [],
    own: [{ writer: a, update: prepared.update }],
  });
  expect(admitted.own[a].messages[`${a}:1`]).toEqual(value);
  // A held key refuses the write with an empty answer; the document and the decoder stay (#8174).
  const held = await run({
    type: 'prepare-own',
    writer: a,
    records: [{ root: 'messages', key: `${a}:1`, value: { ...value, state: 'accepted' } }],
  });
  expect(held.update).toHaveLength(0);
  expect((await run({ type: 'apply', updates: [] })).own).toEqual(admitted.own);
});

it('an edit request is one own update within the cap, and the fold admits and refuses what the vectors list', async () => {
  const corpus = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/edit-request-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const expand = (value: unknown): unknown => {
    if (Array.isArray(value)) return value.map(expand);
    if (value !== null && typeof value === 'object') {
      const map = value as Record<string, unknown>;
      if (Object.keys(map).length === 2 && 'fill' in map && 'count' in map)
        return (map.fill as string).repeat(map.count as number);
      return Object.fromEntries(Object.entries(map).map(([k, x]) => [k, expand(x)]));
    }
    return value;
  };
  const run = await worker();
  for (const c of corpus.cases) {
    const prepare = run({
      type: 'prepare-own',
      writer: a,
      records: [{ root: c.root, key: c.key, value: expand(c.record) as never }],
    });
    if (!c.valid && !c.digestOnly) {
      await expect(prepare, c.name).rejects.toThrow();
      continue;
    }
    if (c.digestOnly) {
      await prepare;
      continue;
    }
    const prepared = await prepare;
    // The largest request is exactly one update of at most the decoder's cap.
    expect(prepared.update.length, c.name).toBeLessThanOrEqual(UPDATE_BYTES);
    expect(prepared.own[a].intents[c.key], c.name).toEqual(expand(c.record));
  }
  // A stored request cannot be replaced by a later update of its writer.
  const first = corpus.cases[0];
  const kept = await run({
    type: 'prepare-own',
    writer: b,
    records: [{ root: first.root, key: first.key, value: first.record }],
  });
  await run({ type: 'apply', updates: [], own: [{ writer: b, update: kept.update }] });
  const other = expand(corpus.cases[2].record);
  const held = await run({
    type: 'prepare-own',
    writer: b,
    records: [{ root: first.root, key: first.key, value: other as never }],
  });
  expect(held.update).toHaveLength(0);
  // Nor can a later update of that writer's stream replace or remove it.
  for (const replace of [true, false]) {
    const doc = new Y.Doc();
    Y.applyUpdate(doc, kept.update);
    const before = Y.encodeStateVector(doc);
    const intents = doc.getMap('intents');
    if (replace) intents.set(first.key, other);
    else intents.delete(first.key);
    await expect(
      run({
        type: 'apply',
        updates: [],
        own: [{ writer: b, update: Y.encodeStateAsUpdate(doc, before) }],
      }),
    ).rejects.toThrow();
  }
});

it('thread creation prepares one atomic typed batch; malformed and conflicting candidates preserve committed state', async () => {
  const fixture = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/discussion-v1.json', import.meta.url), 'utf8'),
  );
  const run = await worker();
  const records = [
    { root: 'threads' as const, key: `${fixture.thread.threadId}:1`, value: fixture.thread },
    {
      root: 'messages' as const,
      key: `${fixture.comment.messageId}:1`,
      value: { ...fixture.comment, senderDevice: fixture.thread.senderDevice },
    },
  ];
  const draft = await run({ type: 'prepare-own', writer: fixture.thread.senderDevice, records });
  expect((await run({ type: 'apply', updates: [] })).own).toEqual({});
  const committed = await run({
    type: 'apply',
    updates: [],
    own: [{ writer: fixture.thread.senderDevice, update: draft.update }],
  });
  expect(Object.keys(committed.own[fixture.thread.senderDevice].threads)).toHaveLength(1);
  expect(Object.keys(committed.own[fixture.thread.senderDevice].messages)).toHaveLength(1);
  const held = await run({
    type: 'prepare-own',
    writer: fixture.thread.senderDevice,
    records: [records[0], { ...records[1], value: { ...records[1].value, body: 'conflicting' } }],
  });
  expect(held.update).toHaveLength(0);
  await expect(
    run({
      type: 'prepare-own',
      writer: fixture.thread.senderDevice,
      records: [{ ...records[0], root: 'replies' }],
    }),
  ).rejects.toThrow();
  expect((await run({ type: 'apply', updates: [] })).own).toEqual(committed.own);
});

it('admitted discussion updates cannot overwrite or remove existing immutable keys', async () => {
  const fixture = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/discussion-v1.json', import.meta.url), 'utf8'),
  );
  for (const remove of [false, true]) {
    const run = await worker(),
      doc = new Y.Doc(),
      key = `${fixture.thread.threadId}:1`;
    doc.getMap('threads').set(key, fixture.thread);
    const first = Y.encodeStateAsUpdate(doc),
      vector = Y.encodeStateVector(doc);
    const before = await run({
      type: 'apply',
      updates: [],
      own: [{ writer: fixture.thread.senderDevice, update: first }],
    });
    if (remove) doc.getMap('threads').delete(key);
    else doc.getMap('threads').set(key, { ...fixture.thread, resolved: true });
    await expect(
      run({
        type: 'apply',
        updates: [],
        own: [{ writer: fixture.thread.senderDevice, update: Y.encodeStateAsUpdate(doc, vector) }],
      }),
    ).rejects.toThrow();
    expect((await run({ type: 'apply', updates: [] })).own).toEqual(before.own);
    doc.destroy();
  }
});

it('flags an update that sets an own key already holding a different value, whichever client wrote first', async () => {
  const key = `${a}:2`;
  const record = (state: string) => ({
    version: 1,
    kind: 'ask-state',
    operationId: a,
    revision: '2',
    state,
    requestId: null,
    reason: null,
  });
  /** One tab's update for `key`: its own Yjs client, as the tab's own fold would make it. */
  const tab = (client: number, name: string, value: unknown) => {
    const doc = new Y.Doc();
    doc.clientID = client;
    for (const root of ['threads', 'messages', 'intents', 'replies']) doc.getMap(root);
    const before = Y.encodeStateVector(doc);
    doc.getMap('messages').set(name, value);
    return Y.encodeStateAsUpdate(doc, before);
  };
  for (const [admittedClient, rivalClient] of [
    [100, 200],
    [200, 100],
  ]) {
    const run = await worker();
    const none = await run({
      type: 'own-conflict',
      writer: a,
      update: tab(rivalClient, key, record('uncertain')),
    });
    expect(none.update.length, 'nothing held yet').toBe(0);
    // The parent admits an answer only if it names exactly the writers it asked about.
    expect(Object.keys(none.own), 'a writer not yet admitted is still named').toEqual([a]);
    await run({
      type: 'apply',
      updates: [],
      own: [{ writer: a, update: tab(admittedClient, key, record('accepted')) }],
    });
    const held = (await run({ type: 'apply', updates: [] })).own;
    // A different value for the held key is a conflict, a plain answer and not a rejection.
    const conflict = await run({
      type: 'own-conflict',
      writer: a,
      update: tab(rivalClient, key, record('uncertain')),
    });
    expect(conflict.update.length).toBeGreaterThan(0);
    // The same bytes from another client are already present; a new key is no conflict.
    for (const same of [
      tab(rivalClient, key, record('accepted')),
      tab(rivalClient, `${a}:3`, record('uncertain')),
    ])
      expect((await run({ type: 'own-conflict', writer: a, update: same })).update.length).toBe(0);
    // Another writer's stream never conflicts with this one's keys.
    expect(
      (await run({ type: 'own-conflict', writer: b, update: tab(rivalClient, key, record('x')) }))
        .update.length,
    ).toBe(0);
    // Asking commits nothing.
    expect((await run({ type: 'apply', updates: [] })).own).toEqual(held);
    expect(held[a].messages[key]).toEqual(record('accepted'));
  }
});

const creationPreference = {
  machineId: '40000000-0000-4000-8000-000000000001',
  agentId: '50000000-0000-1000-8000-000000000001',
};
it('Worker check preserves creation preference or true absence without committing', async () => {
  for (const preference of [undefined, creationPreference]) {
    const run = await worker();
    const doc = new Y.Doc();
    try {
      doc.getText('html').insert(0, 'old');
      doc.getMap('meta').set('title', 'T');
      if (preference) doc.getMap('meta').set('creationRecipient', preference);
      const seed = Y.encodeStateAsUpdate(doc);
      const admitted = await run({ type: 'apply', updates: [seed] });
      const checked = await run({ type: 'check', updates: [pageUpdate('new', seed)] });
      expect(checked.source).toBe('new');
      expect(checked.creationRecipient).toEqual(preference);
      expect(Object.hasOwn(checked, 'creationRecipient')).toBe(!!preference);
      const committed = await run({ type: 'apply', updates: [] });
      expect(committed.source).toBe(admitted.source);
      expect(committed.title).toBe(admitted.title);
      expect(committed.own).toEqual(admitted.own);
      expect(committed.creationRecipient).toEqual(admitted.creationRecipient);
      expect(Object.hasOwn(committed, 'creationRecipient')).toBe(!!preference);
    } finally {
      doc.destroy();
    }
  }
});
it('preserves attachment descriptors through source changes and checkpoints without binaries', async () => {
  const corpus = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/attachment-v1.json', import.meta.url), 'utf8'),
  );
  const c = corpus.cases.find((c: { name: string }) => c.name === 'projection-document');
  const projection = JSON.parse(c.input);
  const doc = new Y.Doc();
  doc.getText('html').insert(0, projection.html);
  for (const [key, value] of Object.entries(projection.meta)) doc.getMap('meta').set(key, value);
  const run = await worker();
  const initial = await run({ type: 'apply', updates: [Y.encodeStateAsUpdate(doc)] });
  expect(initial.attachments).toEqual(projection.meta.attachments);
  const changed = pageUpdate('changed source', Y.encodeStateAsUpdate(doc));
  const committed = await run({ type: 'apply', updates: [changed] });
  expect(committed.source).toBe('changed source');
  expect(committed.attachments).toEqual(initial.attachments);
  Y.applyUpdate(doc, changed);
  const checkpoint = Y.encodeStateAsUpdate(doc);
  const restored = await (await worker())({ type: 'checkpoint', update: checkpoint });
  expect(restored.attachments).toEqual(initial.attachments);
  expect(restored.source).toBe('changed source');
  const baseline = await (
    await worker()
  )({
    type: 'baseline',
    update: checkpoint,
    title: restored.title,
    sourceDigest: await digest(text(restored.source)),
    commitment: await digest(
      frame(text('tmt-colab-baseline-v1'), text('1'), text(restored.source), checkpoint),
    ),
  });
  expect(baseline.attachments).toEqual(initial.attachments);
  expect(baseline.source).toBe(restored.source);
  doc.destroy();
});

it('preserves attachment creation proofs through checkpoints and refuses mutation, deletion or wrong roots', async () => {
  const corpus = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/attachment-v1.json', import.meta.url), 'utf8'),
  );
  const publication = JSON.parse(
    corpus.cases.find((v: { name: string }) => v.name === 'publication-document').input,
  );
  const writer = publication.senderDevice,
    key = publication.attachmentId;
  for (const remove of [false, true]) {
    const run = await worker(),
      doc = new Y.Doc();
    doc.getMap('intents').set(key, publication);
    const checkpoint = Y.encodeStateAsUpdate(doc),
      vector = Y.encodeStateVector(doc);
    const before = await run({ type: 'checkpoint', writer, update: checkpoint });
    expect(before.own[writer].intents[key]).toEqual(publication);
    if (remove) doc.getMap('intents').delete(key);
    else doc.getMap('intents').set(key, { ...publication, descriptorHash: '00'.repeat(32) });
    await expect(
      run({
        type: 'apply',
        updates: [],
        own: [{ writer, update: Y.encodeStateAsUpdate(doc, vector) }],
      }),
    ).rejects.toThrow();
    expect((await run({ type: 'apply', updates: [] })).own).toEqual(before.own);
    doc.destroy();
  }
  for (const [root, key] of [
    ['messages', publication.attachmentId],
    ['intents', 'wrong-key'],
  ]) {
    const run = await worker(),
      doc = new Y.Doc();
    doc.getMap(root).set(key, publication);
    await expect(
      run({ type: 'apply', updates: [], own: [{ writer, update: Y.encodeStateAsUpdate(doc) }] }),
    ).rejects.toThrow();
    doc.destroy();
  }
});
it("encodes a device's own document as a checkpoint only when the encoding decodes back identically", async () => {
  const run = await worker();
  await run({
    type: 'apply',
    updates: [],
    own: v.updates.map((update: string) => ({ writer: a, update: bytes(update) })),
  });
  const encoded = await run({ type: 'encode-own', writer: a });
  // Frozen: native decodes these exact bytes to the same projection (own_vectors.rs).
  expect(encoded.update).toEqual(bytes(v.stateEncoding));
  expect(encoded.update.length).toBeLessThan(bytes(v.checkpoint).length);
  expect(encoded.own[a]).toEqual(v.expectedPrefix);
  // Reads only: nothing was committed or changed by asking.
  const again = await run({ type: 'apply', updates: [] });
  expect(again.own[a]).toEqual(v.expectedPrefix);
  // A fresh device reading checkpoint then tail ends where the original updates end.
  const fresh = await worker();
  await fresh({ type: 'checkpoint', writer: b, update: encoded.update });
  const after = await fresh({
    type: 'apply',
    updates: [],
    own: [{ writer: b, update: bytes(v.tail) }],
  });
  expect(after.own[b]).toEqual(v.expected);
  // A writer with no admitted updates has nothing to checkpoint.
  expect((await run({ type: 'encode-own', writer: b })).update).toHaveLength(0);
});
it('publishes no checkpoint for an own document that does not fit one update', async () => {
  const run = await worker();
  const doc = new Y.Doc();
  for (const name of ['threads', 'messages', 'intents', 'replies']) doc.getMap(name);
  for (let index = 0; index < 20; index++)
    doc.getMap('messages').set(`m${index}`, {
      id: `m${index}`,
      thread: 't',
      body: String(index % 10).repeat(16 * 1024),
    });
  await run({
    type: 'apply',
    updates: [],
    own: [{ writer: a, update: Y.encodeStateAsUpdate(doc) }],
  });
  expect((await run({ type: 'encode-own', writer: a })).update).toHaveLength(0);
});
it('encodes a stream whose updates came from different Yjs clients, whatever order its keys arrived in', async () => {
  const run = await worker();
  // The Worker prepares each own update on a fresh document rebuilt from the state so far, so
  // every update has its own Yjs client: the order a decode of the whole state yields (by client)
  // is not the order the updates arrived in.
  const updates: Uint8Array[] = [];
  let state: Uint8Array = new Uint8Array();
  for (const key of ['m7', 'm3', 'm5', 'm1', 'm6', 'm2', 'm4', 'm0']) {
    const doc = new Y.Doc();
    for (const name of ['threads', 'messages', 'intents', 'replies']) doc.getMap(name);
    if (state.length) Y.applyUpdate(doc, state);
    const vector = Y.encodeStateVector(doc);
    doc.getMap('messages').set(key, { id: key, thread: 't', body: `body ${key}` });
    updates.push(Y.encodeStateAsUpdate(doc, vector));
    state = Y.encodeStateAsUpdate(doc);
  }
  for (const update of updates)
    await run({ type: 'apply', updates: [], own: [{ writer: a, update }] });
  const encoded = await run({ type: 'encode-own', writer: a });
  expect(encoded.update.length).toBeGreaterThan(0);
  const fresh = await worker();
  await fresh({ type: 'checkpoint', writer: b, update: encoded.update });
  const after = await fresh({ type: 'apply', updates: [] });
  expect(after.own[b]).toEqual(encoded.own[a]);
});
