import { readFileSync } from 'node:fs';
import { expect, it, vi } from 'vite-plus/test';
import * as c from '@tmt/colab-client';
import {
  JoinedEnvelope,
  Objects,
  receivedEnvelope,
  UPDATE_ENVELOPE_BYTES,
  type ObjectEntry,
} from '../src/objects.js';
import { ResumeRejected } from '../src/connection-state.js';
import { Frames } from '../src/frames.js';
import type { Admission } from '../src/admission.js';
const v = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/model-v1.json', import.meta.url), 'utf8'),
);
const hex = (s: string) => Uint8Array.from(s.match(/../g) ?? [], (n) => parseInt(n, 16));
async function fixture() {
  const context = c.decodeHeader(hex(v.header)).context;
  context.streamSeq = '1';
  context.prevHash = new Uint8Array(32);
  const root = await crypto.subtle.importKey('raw', hex(v.master), 'HKDF', false, ['deriveBits']);
  const signer = await crypto.subtle.importKey(
    'pkcs8',
    c.concat(hex('302e020100300506032b657004220420'), hex(v.seed)),
    'Ed25519',
    false,
    ['sign'],
  );
  const admission = {
    ...context,
    root,
    readRoot: (epoch: string) => {
      c.requireValue(epoch === context.epoch && admission.root !== null);
      return admission.root!;
    },
    readAuthor: () => ({ key: hex(v.public), ownerDevice: true }),
    cuts: () => [],
  } as unknown as Admission;
  const seal = (ctx = context, bytes = new Uint8Array([1, 2])) =>
    c.Envelope.seal(ctx, root, signer, bytes);
  const entry = async (envelope: c.Envelope): Promise<ObjectEntry> => ({
    seq: c.decodeHeader(envelope.header()).context.streamSeq,
    envelopeHash: c.encodeBinary(await envelope.hash()),
    envelope: c.encodeBinary(envelope.toBytes()),
  });
  return { context, admission, seal, entry };
}
it('tracks authenticated non-owner content for the current epoch', async () => {
  const f = await fixture();
  const owner = new Objects(f.admission);
  await owner.admit(f.context.authorDevice, await f.entry(await f.seal()));
  expect(owner.ownerOnlyContent).toBe(true);

  vi.spyOn(f.admission, 'readAuthor').mockReturnValue({
    key: hex(v.public),
    ownerDevice: false,
  });
  const shared = new Objects(f.admission);
  const entry = await f.entry(await f.seal());
  await shared.admit(f.context.authorDevice, entry);
  expect(shared.ownerOnlyContent).toBe(false);
  expect(await shared.admit(f.context.authorDevice, entry)).toBeNull();
  expect(shared.ownerOnlyContent).toBe(false);
});
it('proves a prior cut only with the matching owner-signed retained update', async () => {
  const f = await fixture();
  const objects = new Objects(f.admission, '2');
  const envelope = await f.seal();
  const entry = await f.entry(envelope);
  const cut = {
    streamId: f.context.authorDevice,
    namespace: 'content',
    checkpointHash: null,
    checkpointSeq: '0',
    tailHeadSeq: '1',
    tailHeadHash: await envelope.hash(),
  };
  Object.assign(f.admission, {
    priorContentCuts: () => [{ epoch: '1', cut }],
    invalidatePriorEpochProof: vi.fn(),
  });
  expect(objects.priorCutVerified('1', cut)).toBe(false);
  expect(
    await objects.admitPriorEvidence([
      {
        streamId: cut.streamId,
        namespace: 'content',
        checkpoint: null,
        anchor: entry,
        tail: [],
      },
    ]),
  ).toBe(true);
  expect(objects.priorCutVerified('1', cut)).toBe(true);
  expect(await objects.verifyPriorCutAnchor('1', cut, entry)).toBe(true);
  const own = await f.seal({ ...f.context, namespace: 'own' });
  const ownCut = { ...cut, tailHeadHash: await own.hash() };
  expect(await objects.verifyPriorCutAnchor('1', ownCut, await f.entry(own))).toBe(true);
  const checkpoint = await f.seal({ ...f.context, kind: 'checkpoint' });
  const checkpointCut = {
    ...cut,
    checkpointHash: await checkpoint.hash(),
    checkpointSeq: '1',
    tailHeadHash: new Uint8Array(32),
  };
  expect(await objects.verifyPriorCutAnchor('1', checkpointCut, await f.entry(checkpoint))).toBe(
    true,
  );
  // A checkpoint may be larger than an update; prior evidence uses the same checkpoint cap.
  const largeCheckpoint = await f.seal(
    { ...f.context, kind: 'checkpoint' },
    new Uint8Array(UPDATE_ENVELOPE_BYTES),
  );
  const largeCut = { ...checkpointCut, checkpointHash: await largeCheckpoint.hash() };
  expect(await objects.verifyPriorCutAnchor('1', largeCut, await f.entry(largeCheckpoint))).toBe(
    true,
  );
  vi.spyOn(f.admission, 'priorContentCuts').mockReturnValue([{ epoch: '1', cut: largeCut }]);
  expect(
    await objects.admitPriorEvidence([
      {
        streamId: largeCut.streamId,
        namespace: 'content',
        checkpoint: await f.entry(largeCheckpoint),
        tail: [],
      },
    ]),
  ).toBe(true);
  expect(objects.priorCutVerified('1', largeCut)).toBe(true);
  vi.spyOn(f.admission, 'priorContentCuts').mockReturnValue([{ epoch: '1', cut }]);
  expect(
    await objects.verifyPriorCutAnchor('1', { ...cut, tailHeadHash: new Uint8Array(32) }, entry),
  ).toBe(false);
  vi.spyOn(f.admission, 'readAuthor').mockReturnValue({
    key: new Uint8Array(32),
    ownerDevice: true,
  });
  expect(await objects.verifyPriorCutAnchor('1', cut, entry)).toBe(false);
  vi.spyOn(f.admission, 'readAuthor').mockReturnValue({ key: hex(v.public), ownerDevice: false });
  expect(await objects.verifyPriorCutAnchor('1', cut, entry)).toBe(false);
  expect(
    await objects.admitPriorEvidence([
      {
        streamId: cut.streamId,
        namespace: 'content',
        checkpoint: null,
        anchor: entry,
        tail: [],
      },
    ]),
  ).toBe(true);
  expect(f.admission.invalidatePriorEpochProof).toHaveBeenCalled();
});
it('verifies scope/signature/hash and chain continuity; exact replay applies nothing', async () => {
  const f = await fixture(),
    objects = new Objects(f.admission),
    one = await f.seal(),
    row = await f.entry(one);
  expect(await objects.admit(f.context.authorDevice, row)).toEqual({
    namespace: 'content',
    writer: f.context.authorDevice,
    update: new Uint8Array([1, 2]),
  });
  expect(await objects.admit(f.context.authorDevice, row)).toBeNull();
  await expect(
    objects.admit(f.context.authorDevice, {
      ...row,
      envelopeHash: c.encodeBinary(new Uint8Array(32)),
    }),
  ).rejects.toThrow();
  const wrong = await f.seal({ ...f.context, streamSeq: '2', prevHash: new Uint8Array(32) });
  await expect(objects.admit(f.context.authorDevice, await f.entry(wrong))).rejects.toThrow();
  const two = await f.seal({ ...f.context, streamSeq: '2', prevHash: await one.hash() });
  expect(await objects.admit(f.context.authorDevice, await f.entry(two))).toEqual({
    namespace: 'content',
    writer: f.context.authorDevice,
    update: new Uint8Array([1, 2]),
  });
  const conflict = await f.seal(
    { ...f.context, streamSeq: '2', prevHash: await one.hash() },
    new Uint8Array([3]),
  );
  await expect(objects.admit(f.context.authorDevice, await f.entry(conflict))).rejects.toThrow();
  const forged = JSON.parse(c.decodeText(one.toJson()));
  forged.signature = c.encodeBinary(new Uint8Array(64));
  const envelope = c.Envelope.fromJson(c.text(JSON.stringify(forged)));
  await expect(
    new Objects(f.admission).admit(f.context.authorDevice, await f.entry(envelope)),
  ).rejects.toThrow();
});
it('checks the signature once per admission, including replays with a changed author key', async () => {
  const f = await fixture();
  const objects = new Objects(f.admission);
  const row = await f.entry(await f.seal());
  const verify = vi.spyOn(crypto.subtle, 'verify');
  try {
    await objects.admit(f.context.authorDevice, row);
    expect(verify).toHaveBeenCalledOnce();
    expect(await objects.admit(f.context.authorDevice, row)).toBeNull();
    expect(verify).toHaveBeenCalledTimes(2);
    vi.spyOn(f.admission, 'readAuthor').mockReturnValue({
      key: new Uint8Array(32),
      ownerDevice: true,
    });
    await expect(objects.admit(f.context.authorDevice, row)).rejects.toThrow();
    expect(objects.head(f.context.authorDevice).seq).toBe(1n);
  } finally {
    verify.mockRestore();
  }
});

it('opens consecutive authenticated broadcasts concurrently and commits their cursors in order', async () => {
  const f = await fixture();
  const objects = new Objects(f.admission);
  const one = await f.seal();
  const two = await f.seal(
    { ...f.context, streamSeq: '2', prevHash: await one.hash() },
    new Uint8Array([3, 4]),
  );
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const original = crypto.subtle.decrypt.bind(crypto.subtle);
  const decrypt = vi.spyOn(crypto.subtle, 'decrypt').mockImplementationOnce(async (...args) => {
    await held;
    return original(...args);
  });
  const stop = new AbortController();
  try {
    const first = await objects.prepareBroadcast(
      f.context.authorDevice,
      await f.entry(one),
      stop.signal,
    );
    const second = await objects.prepareBroadcast(
      f.context.authorDevice,
      await f.entry(two),
      stop.signal,
    );
    await expect.poll(() => decrypt.mock.calls.length).toBe(2);
    expect(objects.cursors()).toEqual([]);
    release();
    expect((await first!()).update).toEqual(new Uint8Array([1, 2]));
    expect(objects.cursors()).toMatchObject([{ seq: '1' }]);
    expect((await second!()).update).toEqual(new Uint8Array([3, 4]));
    expect(objects.cursors()).toMatchObject([{ seq: '2' }]);
  } finally {
    stop.abort();
    release();
    decrypt.mockRestore();
  }
});

it('opens own ciphertext only after admission, and rejects author substitution and gaps', async () => {
  const f = await fixture(),
    objects = new Objects(f.admission);
  const gap = await f.seal({ ...f.context, streamSeq: '3' });
  await expect(objects.admit(f.context.authorDevice, await f.entry(gap))).rejects.toThrow();
  const own = await f.seal({ ...f.context, namespace: 'own' });
  const root = f.admission.root;
  f.admission.root = null;
  await expect(objects.admit(f.context.authorDevice, await f.entry(own))).rejects.toThrow();
  expect(objects.head(f.context.authorDevice).seq).toBe(0n);
  f.admission.root = root;
  expect(await objects.admit(f.context.authorDevice, await f.entry(own))).toEqual({
    namespace: 'own',
    writer: f.context.authorDevice,
    update: new Uint8Array([1, 2]),
  });
  expect(objects.ownData).toBe(true);
  expect(objects.head(f.context.authorDevice).seq).toBe(1n);
  await expect(
    objects.streams([
      { streamId: f.context.authorDevice, namespace: 'content', checkpoint: {}, tail: [] },
    ]),
  ).rejects.toThrow();
  await expect(
    objects.admit('00000000-0000-4000-8000-000000000123', await f.entry(await f.seal())),
  ).rejects.toThrow();
});
/** A chunked object comes out joined and parsed once: the exact envelope bytes, never a
 * base64url copy of them for admission to decode again. */
function expectJoined(value: unknown, envelope: string) {
  expect(value).toBeInstanceOf(JoinedEnvelope);
  const joined = value as JoinedEnvelope;
  expect(c.encodeBinary(joined.envelope.toBytes())).toBe(envelope);
  expect(joined.bytes).toBe(c.binary(envelope, Number.MAX_SAFE_INTEGER).length);
}

it('admits a joined envelope as it admits the same envelope inline, under the same byte bound', async () => {
  const f = await fixture(),
    env = await f.seal(),
    row = await f.entry(env),
    bytes = env.toBytes();
  const joined = {
    ...row,
    envelope: new JoinedEnvelope(c.Envelope.fromBytes(bytes), bytes.length),
  };
  expect(await new Objects(f.admission).admit(f.context.authorDevice, joined)).toEqual(
    await new Objects(f.admission).admit(f.context.authorDevice, row),
  );
  // The bound is the one the inline string has: a joined update past it is refused.
  expect(receivedEnvelope(joined.envelope, bytes.length)).toBe(joined.envelope.envelope);
  expect(() => receivedEnvelope(joined.envelope, bytes.length - 1)).toThrow();
  expect(() =>
    receivedEnvelope(
      new JoinedEnvelope(joined.envelope.envelope, UPDATE_ENVELOPE_BYTES + 1),
      UPDATE_ENVELOPE_BYTES,
    ),
  ).toThrow();
});

it('reassembles exact bounded chunks, binds referenced ID and waits as long as the parts take', async () => {
  const f = await fixture(),
    frames = new Frames(f.admission),
    env = await f.seal(f.context, new Uint8Array(50_000)),
    row = await f.entry(env);
  const scope = {
      version: 1,
      space: f.context.space,
      page: f.context.page,
      epoch: f.context.epoch,
    },
    id = c.decodeHeader(env.header()).objectId;
  const reference = {
    ...scope,
    type: 'broadcast',
    streamId: f.context.authorDevice,
    ...row,
    envelope: { objectId: id },
  };
  expect(frames.receive(JSON.stringify(reference))).toBeNull();
  const bytes = env.toBytes(),
    count = Math.ceil(bytes.length / 32768);
  const part = (index: number) =>
    JSON.stringify({
      ...scope,
      type: 'chunk',
      objectId: id,
      envelopeHash: row.envelopeHash,
      index,
      count,
      bytes: c.encodeBinary(bytes.slice(index * 32768, (index + 1) * 32768)),
    });
  let complete: Record<string, unknown> | null = null;
  for (let index = 0; index < count; index++) complete = frames.receive(part(index));
  expectJoined(complete?.envelope, row.envelope);
  // colab-sync-v2 carries the same parts as binary messages (#5876): kind 0, the envelope hash,
  // index and count as big-endian u32, then the bytes. A wrong hash or kind is refused.
  const binaryPart = (index: number, kind = 0, hash = c.binary(row.envelopeHash, 32, 32)) => {
    const chunk = bytes.slice(index * 32768, (index + 1) * 32768);
    const out = new Uint8Array(41 + chunk.length);
    const view = new DataView(out.buffer);
    out[0] = kind;
    out.set(hash, 1);
    view.setUint32(33, index);
    view.setUint32(37, count);
    out.set(chunk, 41);
    return out;
  };
  frames.receive(JSON.stringify(reference));
  let viaBinary: Record<string, unknown> | null = null;
  for (let index = 0; index < count; index++) viaBinary = frames.receive(binaryPart(index));
  expectJoined(viaBinary?.envelope, row.envelope);
  frames.receive(JSON.stringify(reference));
  expect(() => frames.receive(binaryPart(0, 2))).toThrow();
  frames.receive(JSON.stringify(reference));
  expect(() => frames.receive(binaryPart(0, 0, new Uint8Array(32)))).toThrow();
  // There is no deadline: parts that arrive a minute apart still assemble.
  vi.useFakeTimers();
  try {
    frames.receive(JSON.stringify(reference));
    let slow: Record<string, unknown> | null = null;
    for (let index = 0; index < count; index++) {
      await vi.advanceTimersByTimeAsync(60_000);
      slow = frames.receive(part(index));
    }
    expectJoined(slow?.envelope, row.envelope);
    // A violation still fails (an index out of order), and so does a part after the acquisition
    // was closed, which is what the connection closing does.
    frames.receive(JSON.stringify(reference));
    expect(() => frames.receive(part(1))).toThrow();
    frames.receive(JSON.stringify(reference));
    frames.close();
    expect(() => frames.receive(part(0))).toThrow();
  } finally {
    frames.close();
    vi.useRealTimers();
  }
});

it('reassembles an anchor frame as the single object it is, and refuses one that is not alone', async () => {
  const f = await fixture(),
    frames = new Frames(f.admission),
    env = await f.seal(f.context, new Uint8Array(50_000)),
    row = await f.entry(env);
  const scope = {
      version: 1,
      space: f.context.space,
      page: f.context.page,
      epoch: f.context.epoch,
    },
    id = c.decodeHeader(env.header()).objectId;
  const anchor = (entry: object, more: Record<string, unknown> = {}) =>
    JSON.stringify({
      ...scope,
      type: 'catchup',
      streams: [
        {
          streamId: f.context.authorDevice,
          namespace: 'content',
          checkpoint: null,
          anchor: entry,
          tail: [],
          ...more,
        },
      ],
      more: true,
    });
  // A small anchor arrives whole; a large one is referenced and then assembled from its parts.
  const small = await f.entry(await f.seal(f.context, new Uint8Array(100)));
  expect(frames.receive(anchor(small))).not.toBeNull();
  expect(frames.receive(anchor({ ...row, envelope: { objectId: id } }))).toBeNull();
  const bytes = env.toBytes(),
    count = Math.ceil(bytes.length / 32768);
  let complete: Record<string, unknown> | null = null;
  for (let index = 0; index < count; index++)
    complete = frames.receive(
      JSON.stringify({
        ...scope,
        type: 'chunk',
        objectId: id,
        envelopeHash: row.envelopeHash,
        index,
        count,
        bytes: c.encodeBinary(bytes.slice(index * 32768, (index + 1) * 32768)),
      }),
    );
  const streams = complete?.streams as { anchor: { envelope: unknown } }[];
  expectJoined(streams[0].anchor.envelope, row.envelope);
  // The anchor is alone in its frame: no checkpoint, no tail and no key of another shape.
  expect(() => frames.receive(anchor(small, { checkpoint: small }))).toThrow();
  expect(() => frames.receive(anchor(small, { tail: [small] }))).toThrow();
  expect(() => frames.receive(anchor(small, { extra: 1 }))).toThrow();
  expect(() => frames.receive(anchor({ ...small, extra: 1 }))).toThrow();
});

it('paired checkpoints bind one prefix and preserve the cross-namespace tail chain', async () => {
  const f = await fixture(),
    objects = new Objects(f.admission),
    prefix = new Uint8Array(32).fill(4);
  const cp = await f.seal({ ...f.context, kind: 'checkpoint', streamSeq: '4', prevHash: prefix });
  const own = await f.seal({
    ...f.context,
    kind: 'checkpoint',
    namespace: 'own',
    streamSeq: '4',
    prevHash: prefix,
  });
  expect(
    await objects.admit(f.context.authorDevice, await f.entry(cp), 'checkpoint', 'content'),
  ).toEqual({
    namespace: 'content',
    writer: f.context.authorDevice,
    update: new Uint8Array([1, 2]),
  });
  expect(
    await objects.admit(f.context.authorDevice, await f.entry(own), 'checkpoint', 'own'),
  ).toEqual({ namespace: 'own', writer: f.context.authorDevice, update: new Uint8Array([1, 2]) });
  expect(objects.head(f.context.authorDevice).hash).toEqual(prefix);
  const tailOwn = await f.seal({
    ...f.context,
    namespace: 'own',
    streamSeq: '5',
    prevHash: prefix,
  });
  const tailContent = await f.seal({
    ...f.context,
    streamSeq: '6',
    prevHash: await tailOwn.hash(),
  });
  expect(await objects.admit(f.context.authorDevice, await f.entry(tailOwn))).toEqual({
    namespace: 'own',
    writer: f.context.authorDevice,
    update: new Uint8Array([1, 2]),
  });
  expect(await objects.admit(f.context.authorDevice, await f.entry(tailContent))).toEqual({
    namespace: 'content',
    writer: f.context.authorDevice,
    update: new Uint8Array([1, 2]),
  });
  expect(objects.cursors().map((x) => [x.namespace, x.seq])).toEqual([
    ['content', '6'],
    ['own', '5'],
  ]);
  objects.finish();
});
it('a resumed view gives way to a checkpoint of updates it had applied one by one (#8716)', async () => {
  const f = await fixture(),
    stream = f.context.authorDevice,
    before = new Objects(f.admission),
    update = await f.seal(),
    checkpoint = async (
      streamSeq: string,
      prevHash: Uint8Array,
      namespace: 'content' | 'own' = 'own',
    ) =>
      f.entry(await f.seal({ ...f.context, kind: 'checkpoint', namespace, streamSeq, prevHash }));
  await before.admit(stream, await f.entry(update));
  // The serve combined the stream and restarted. The tab names its content position, so the
  // serve sends the one checkpoint of a namespace the tab has no position in.
  const own = await checkpoint('1', await update.hash());
  await expect(
    before.continueWith(f.admission).admit(stream, own, 'checkpoint', 'own'),
  ).rejects.toBeInstanceOf(ResumeRejected);
  // A forged one is still refused as such, and a view that was not resumed takes neither.
  const forged = { ...own, envelopeHash: c.encodeBinary(new Uint8Array(32)) };
  for (const [view, entry] of [
    [before.continueWith(f.admission), forged],
    [before, own],
  ] as const) {
    const refused = await view.admit(stream, entry, 'checkpoint', 'own').catch((e: unknown) => e);
    expect(refused).toBeInstanceOf(Error);
    expect(refused).not.toBeInstanceOf(ResumeRejected);
  }
  // A stream that is new to the resumed view arrives as its checkpoints, as in a first load.
  const resumed = new Objects(f.admission).continueWith(f.admission),
    prefix = new Uint8Array(32).fill(4);
  for (const namespace of ['content', 'own'] as const)
    expect(
      await resumed.admit(
        stream,
        await checkpoint('4', prefix, namespace),
        'checkpoint',
        namespace,
      ),
    ).toMatchObject({ namespace });
});
it('a notice of a stored checkpoint is unseen until catch-up admits that checkpoint', async () => {
  const f = await fixture(),
    stream = f.context.authorDevice,
    objects = new Objects(f.admission),
    prefix = new Uint8Array(32).fill(4),
    cp = await f.seal({ ...f.context, kind: 'checkpoint', streamSeq: '4', prevHash: prefix }),
    notice = { seq: '4', envelopeHash: c.encodeBinary(await cp.hash()) };
  expect(objects.hasUnseenCut()).toBe(false);
  // The notice grants nothing: no cursor moves, no head and no cut.
  objects.noteCut(stream, 'content', notice);
  expect(objects.hasUnseenCut()).toBe(true);
  expect(objects.cursors()).toEqual([]);
  expect(objects.head(stream).seq).toBe(0n);
  // The same notice again is still the one unseen cut.
  objects.noteCut(stream, 'content', notice);
  expect(objects.hasUnseenCut()).toBe(true);
  // A catch-up admits the checkpoint, which verifies it, and the notice is settled.
  await objects.admit(stream, await f.entry(cp), 'checkpoint', 'content');
  expect(objects.hasUnseenCut()).toBe(false);
  // A notice of a checkpoint already held changes nothing.
  objects.noteCut(stream, 'content', notice);
  expect(objects.hasUnseenCut()).toBe(false);
});
it('a stale or forged notice changes nothing', async () => {
  const f = await fixture(),
    stream = f.context.authorDevice,
    objects = new Objects(f.admission),
    cp = await f.seal({
      ...f.context,
      kind: 'checkpoint',
      streamSeq: '4',
      prevHash: new Uint8Array(32).fill(4),
    });
  await objects.admit(stream, await f.entry(cp), 'checkpoint', 'content');
  // Behind the cut this view holds: stale.
  objects.noteCut(stream, 'content', {
    seq: '3',
    envelopeHash: c.encodeBinary(new Uint8Array(32).fill(7)),
  });
  expect(objects.hasUnseenCut()).toBe(false);
  // Not a notice at all: nothing is recorded, and the connection would be closed.
  for (const [id, bad] of [
    [stream, { seq: '0', envelopeHash: c.encodeBinary(new Uint8Array(32)) }],
    [stream, { seq: '05', envelopeHash: c.encodeBinary(new Uint8Array(32)) }],
    [stream, { seq: '5', envelopeHash: c.encodeBinary(new Uint8Array(31)) }],
    ['not-an-id', { seq: '5', envelopeHash: c.encodeBinary(new Uint8Array(32)) }],
  ] as const)
    expect(() => objects.noteCut(id, 'content', bad)).toThrow();
  expect(objects.hasUnseenCut()).toBe(false);
  // At the cut but another checkpoint than the one held: unseen, and a catch-up settles it.
  objects.noteCut(stream, 'content', {
    seq: '4',
    envelopeHash: c.encodeBinary(new Uint8Array(32).fill(7)),
  });
  expect(objects.hasUnseenCut()).toBe(true);
});
it('rejects checkpoint prefix/namespace substitutions and replacement envelopes', async () => {
  const f = await fixture();
  for (const change of [{ streamSeq: '3' }, { prevHash: new Uint8Array(32).fill(9) }]) {
    const objects = new Objects(f.admission),
      cp = await f.seal({
        ...f.context,
        kind: 'checkpoint',
        streamSeq: '4',
        prevHash: new Uint8Array(32).fill(4),
      });
    await objects.admit(f.context.authorDevice, await f.entry(cp), 'checkpoint', 'content');
    const wrong = await f.seal({
      ...f.context,
      kind: 'checkpoint',
      namespace: 'own',
      streamSeq: '4',
      prevHash: new Uint8Array(32).fill(4),
      ...change,
    });
    await expect(
      objects.admit(f.context.authorDevice, await f.entry(wrong), 'checkpoint', 'own'),
    ).rejects.toThrow();
  }
  const objects = new Objects(f.admission),
    cp = await f.seal({ ...f.context, kind: 'checkpoint' });
  await expect(
    objects.admit(f.context.authorDevice, await f.entry(cp), 'checkpoint', 'own'),
  ).rejects.toThrow();
  await objects.admit(f.context.authorDevice, await f.entry(cp), 'checkpoint', 'content');
  const replacement = await f.seal({ ...f.context, kind: 'checkpoint' });
  await expect(
    objects.admit(f.context.authorDevice, await f.entry(replacement), 'checkpoint', 'content'),
  ).rejects.toThrow();
});
it("records a device's own checkpoint so its cut is what admitting it at catch-up gives", async () => {
  const f = await fixture(),
    me = f.context.authorDevice,
    own = { ...f.context, namespace: 'own' as const },
    objects = new Objects(f.admission);
  const one = await f.seal({ ...own, streamSeq: '1' });
  await objects.admit(me, await f.entry(one));
  const two = await f.seal({ ...own, streamSeq: '2', prevHash: await one.hash() });
  await objects.admit(me, await f.entry(two));
  expect(objects.tail(me)).toBe(2);
  const head = await two.hash();
  const checkpoint = await f.entry(
    await f.seal(
      { ...own, kind: 'checkpoint', streamSeq: '2', prevHash: head },
      new Uint8Array([9, 9]),
    ),
  );
  objects.recordCheckpoint(me, checkpoint, head);
  expect(objects.tail(me)).toBe(0);
  const late = new Objects(f.admission);
  await late.admit(me, checkpoint, 'checkpoint', 'own');
  expect(objects.cursors()).toEqual(late.cursors());
  expect(objects.head(me)).toEqual(late.head(me));
  expect(late.tail(me)).toBe(0);
  // The same checkpoint again changes nothing; one that is not at the head is refused.
  objects.recordCheckpoint(me, checkpoint, head);
  expect(objects.cursors()).toEqual(late.cursors());
  const first = await one.hash();
  expect(() => objects.recordCheckpoint(me, { ...checkpoint, seq: '1' }, first)).toThrow();
  // Updates after it continue the chain, and the next combine covers only those.
  const three = await f.seal({ ...own, streamSeq: '3', prevHash: head });
  await objects.admit(me, await f.entry(three));
  expect(objects.tail(me)).toBe(1);
});
