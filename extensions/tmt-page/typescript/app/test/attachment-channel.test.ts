import { describe, expect, it, vi } from 'vite-plus/test';
import { attachment, binary, digest, encodeBinary, strictJson, text } from '@tmt/colab-client';
import corpus from '../../../contracts/vectors/attachment-v1.json';
import { text as chromeText } from '../src/strings.js';
import {
  AttachmentObjectChannel,
  FrozenAttachmentUpload,
  objectOutcome,
  readPolicy,
  uploadPolicy,
  type AttachmentObjectCall,
} from '../src/attachment-channel.js';

describe('capacity accounting projection', () => {
  const usage = {
    state: 'known' as const,
    chargedBytes: 2048,
    entries: 1,
    activeUploads: 2,
    retainedIdentities: 3,
  };
  it('retains all four fields and presents a conservative charge', () => {
    expect(
      objectOutcome({ error: { code: 'capacity', limit: 'namespace-bytes', usage } }, 'begin'),
    ).toEqual({ error: { code: 'capacity', limit: 'namespace-bytes', usage } });
    expect(chromeText.storageFull(usage)).toBe(
      'Storage is full. Charged 2 KB (1 file, 2 uploading, small fixed records). This is a conservative allocation, not disk or billing bytes.',
    );
    expect(
      chromeText.storageFull({ ...usage, entries: 0, activeUploads: 0, retainedIdentities: 0 }),
    ).toBe(
      'Storage is full. Charged 2 KB. This is a conservative allocation, not disk or billing bytes.',
    );
  });
  it('shows no guessed count when unavailable and keeps the supplied v1 hint', () => {
    expect(chromeText.storageFull({ state: 'unknown' })).toBe(
      'Storage is full. Usage details are unavailable right now.',
    );
    expect(chromeText.storageFull({ state: 'unsupported', hint: 'EXACT HINT' })).toBe(
      'Storage is full. Usage details are unavailable.\nEXACT HINT',
    );
  });
  it('takes a capacity refusal of an earlier serve that names no limit (#9339)', () => {
    expect(objectOutcome({ error: { code: 'capacity' } }, 'begin')).toEqual({
      error: { code: 'capacity' },
    });
    expect(() =>
      objectOutcome({ error: { code: 'denied', limit: 'requests' } }, 'begin'),
    ).toThrow();
  });
  it('refuses malformed counts and accounting outside a capacity refusal', () => {
    for (const chargedBytes of [-1, Infinity, 1.5, Number.MAX_SAFE_INTEGER + 1])
      expect(() =>
        objectOutcome(
          {
            error: {
              code: 'capacity',
              limit: 'namespace-bytes',
              usage: { ...usage, chargedBytes },
            },
          },
          'begin',
        ),
      ).toThrow();
    expect(() => objectOutcome({ error: { code: 'denied', usage } }, 'begin')).toThrow();
    expect(() =>
      objectOutcome(
        {
          error: {
            code: 'capacity',
            limit: 'namespace-bytes',
            usage: { ...usage, entries: 0x1_0000_0000 },
          },
        },
        'begin',
      ),
    ).toThrow();
  });
});

describe('frozen attachment object-channel bindings', () => {
  for (const answer of corpus.channelPolicies) {
    it(`${answer.name} uses the exact shared minimal policy and immutable ciphertext`, async () => {
      const value = corpus.cases.find((c) => c.name === `${answer.name}-asset`)!;
      const descriptor = attachment.attachmentDescriptor(strictJson(text(value.input), 2048));
      expect(await uploadPolicy(descriptor)).toEqual(text(answer.upload));
      expect(
        readPolicy(descriptor, answer.peerEpoch, attachment.attachmentSelector(answer.reference)),
      ).toEqual(text(answer.read));
      const bytes = binary(
        'payload' in value ? value.payload! : '',
        attachment.ATTACHMENT_PAYLOAD_BYTES,
      );
      const frozen = await FrozenAttachmentUpload.capture(
        descriptor,
        `v1:${'ab'.repeat(32)}`,
        '11111111-1111-4111-8111-111111111111',
        bytes,
      );
      const first = frozen.policy();
      first.fill(0);
      expect(frozen.policy()).toEqual(text(answer.upload));
      descriptor.filename = 'changed draft';
      const copy = frozen.descriptor;
      copy.objectId = 'ef'.repeat(32);
      expect(frozen.descriptor.filename).toBe('cat 🐈.bin');
      expect(frozen.descriptor.objectId).not.toBe(copy.objectId);
      const part = frozen.part(0);
      expect(part).toEqual(bytes);
      part.fill(0);
      expect(frozen.part(0)).toEqual(bytes);
      expect(() => frozen.part(1)).toThrow();
      expect(() => frozen.part(-1)).toThrow();
      expect(() => frozen.part(0.5)).toThrow();
      const bad = bytes.slice();
      bad[0] ^= 1;
      await expect(
        FrozenAttachmentUpload.capture(frozen.descriptor, frozen.base, frozen.transferId, bad),
      ).rejects.toThrow();
      bytes.fill(0);
      expect(frozen.part(0)).not.toEqual(bytes);
    });
  }
});

it('historical paging keeps one original deadline and cancels on consumer exit', async () => {
  const calls: { request: unknown; deadline: number }[] = [];
  const channel = new AttachmentObjectChannel(async (request, deadline) => {
    calls.push({ request: structuredClone(request), deadline });
    if (request.method === 'historycancel') return { ok: { result: 'history-end' } };
    return { ok: { result: 'history', frame: { page: 'ciphertext-only' }, more: true } };
  });
  const deadline = performance.now() + 15_000;
  const iterator = channel.historySource().frames('1', deadline)[Symbol.asyncIterator]();
  expect(await iterator.next()).toEqual({
    value: JSON.stringify({ page: 'ciphertext-only' }),
    done: false,
  });
  await iterator.next();
  await iterator.return?.();
  const first = calls[0].request as { historyId: string };
  expect(calls.map((call) => call.deadline)).toEqual([deadline, deadline, deadline]);
  expect(calls.map((call) => call.request)).toEqual([
    { method: 'history', epoch: '1', historyId: first.historyId },
    { method: 'historynext', historyId: first.historyId },
    { method: 'historycancel', historyId: first.historyId },
  ]);
});

it('a completed history releases naturally and a late history reply never yields data', async () => {
  const calls: string[] = [];
  const finished = new AttachmentObjectChannel(async (request) => {
    calls.push(request.method);
    return { ok: { result: 'history', frame: { more: false }, more: false } };
  });
  const values: string[] = [];
  for await (const frame of finished.historySource().frames('1', performance.now() + 15_000))
    values.push(frame);
  expect(values).toEqual([JSON.stringify({ more: false })]);
  expect(calls).toEqual(['history']);
  let now = 10;
  const clock = vi.spyOn(performance, 'now').mockImplementation(() => now);
  try {
    const late = new AttachmentObjectChannel(async () => {
      now = 21;
      return { ok: { result: 'history', frame: { secret: 'late' }, more: false } };
    });
    const iterator = late.historySource().frames('1', 20)[Symbol.asyncIterator]();
    await expect(iterator.next()).rejects.toThrow();
  } finally {
    clock.mockRestore();
  }
});

it('rejects method/result confusion, extra authority and noncanonical object replies', () => {
  for (const raw of [
    { ok: { result: 'read', offset: 0, totalBytes: 1, bytes: 'AA' } },
    { error: { code: 'unknown', retry: true } },
    { error: { code: 'capacity', limit: 'unbounded' } },
    { ok: { result: 'pending', nextIndex: 0, received: 0, committed: true } },
  ])
    expect(() => objectOutcome(raw, 'begin')).toThrow();
  expect(() => objectOutcome({ error: { code: 'unknown' } }, 'read')).toThrow();
  expect(() => objectOutcome({ error: { code: 'not-found' } }, 'begin')).toThrow();
  expect(objectOutcome({ error: { code: 'unknown' } }, 'commit')).toEqual({
    error: { code: 'unknown' },
  });
  expect(
    objectOutcome(
      { ok: { result: 'pending', nextIndex: 0, received: 0, expiresAtMs: 12 } },
      'status',
    ),
  ).toHaveProperty('ok');
});

it('reads the ranges of one object several at once and puts each in its place (#9339)', async () => {
  const value = corpus.cases.find((c) => c.name === `${corpus.channelPolicies[0].name}-asset`)!;
  const raw = Uint8Array.from({ length: 12 * 32768 + 5 }, (_, at) => (at * 31 + (at >> 15)) & 255);
  const descriptor = {
    ...attachment.attachmentDescriptor(strictJson(text(value.input), 2048)),
    payloadBytes: String(raw.length),
    payloadSha256: Buffer.from(await digest(raw)).toString('hex'),
  };
  const read = (lost?: number) => {
    let out = 0;
    let most = 0;
    let asked = 0;
    const channel = new AttachmentObjectChannel(async (request) => {
      if (request.method !== 'verify') throw new Error(request.method);
      const { offset, count } = request;
      asked++;
      most = Math.max(most, ++out);
      await new Promise((resolve) => setTimeout(resolve, 2));
      out--;
      if (offset === lost) return { error: { code: 'unavailable' } };
      const bytes = encodeBinary(raw.slice(offset, offset + count));
      return { ok: { result: 'read', offset, totalBytes: raw.length, bytes } };
    });
    const original = {
      descriptor,
      transferId: 't',
      base: 'b',
    } as unknown as FrozenAttachmentUpload;
    const key = Uint8Array.from(Buffer.from(descriptor.objectId, 'hex'));
    const bytes = import('../src/attachments.js')
      .then(({ attachmentNamespace }) => attachmentNamespace(descriptor.space, descriptor.page))
      .then((namespace) => channel.verifier(original).readCommitted(namespace, key, Infinity));
    return { bytes, most: () => most, asked: () => asked };
  };
  const whole = read();
  expect(await whole.bytes).toEqual(raw);
  expect(whole.most()).toBe(5);
  const cut = read(2 * 32768);
  await expect(cut.bytes).rejects.toThrow();
  expect(cut.asked()).toBeLessThan(13);
});

it('status preserves the original and unknown never retries; committed reads check every range and digest', async () => {
  const value = corpus.cases.find((c) => c.name === `${corpus.channelPolicies[0].name}-asset`)!;
  const descriptor = attachment.attachmentDescriptor(strictJson(text(value.input), 2048));
  const raw = binary('payload' in value ? value.payload! : '', attachment.ATTACHMENT_PAYLOAD_BYTES);
  const original = await FrozenAttachmentUpload.capture(
    descriptor,
    `v1:${'ab'.repeat(32)}`,
    '11111111-1111-4111-8111-111111111111',
    raw,
  );
  const calls: unknown[] = [];
  const channel = new AttachmentObjectChannel(async (request) => {
    calls.push(structuredClone(request));
    if (request.method === 'verify')
      return {
        ok: {
          result: 'read',
          offset: request.offset,
          totalBytes: raw.length,
          bytes: encodeBinary(raw.slice(request.offset, request.offset + request.count)),
        },
      };
    return { error: { code: 'unknown' } };
  });
  const deadline = performance.now() + 15_000;
  expect(await channel.begin(original, deadline)).toEqual({ error: { code: 'unknown' } });
  expect(calls).toHaveLength(1);
  await channel.status(original, deadline);
  expect(calls[0]).toEqual({
    method: 'begin',
    transferId: original.transferId,
    descriptor: original.descriptor,
    base: original.base,
  });
  expect(calls[1]).toEqual({
    method: 'status',
    transferId: original.transferId,
    descriptor: original.descriptor,
    base: original.base,
  });
  const namespace = await (
    await import('../src/attachments.js')
  ).attachmentNamespace(descriptor.space, descriptor.page);
  const key = Uint8Array.from(descriptor.objectId.match(/../g)!, (byte) => parseInt(byte, 16));
  expect(await channel.verifier(original).readCommitted(namespace, key, deadline)).toEqual(raw);
  for (const corrupt of [
    { result: 'read', offset: 1, totalBytes: raw.length, bytes: encodeBinary(raw) },
    { result: 'read', offset: 0, totalBytes: raw.length + 1, bytes: encodeBinary(raw) },
    {
      result: 'read',
      offset: 0,
      totalBytes: raw.length,
      bytes: encodeBinary(new Uint8Array(raw.length)),
    },
  ]) {
    const bad = new AttachmentObjectChannel(async () => ({ ok: corrupt }));
    await expect(bad.verifier(original).readCommitted(namespace, key, deadline)).rejects.toThrow();
  }
  await expect(
    channel.verifier(original).readCommitted(new Uint8Array(32), key, deadline),
  ).rejects.toThrow();
});

it('a wire error on a read becomes the reason the person can act on, never a generic failure', async () => {
  const value = corpus.cases.find((c) => c.name === `${corpus.channelPolicies[0].name}-asset`)!;
  const descriptor = attachment.attachmentDescriptor(strictJson(text(value.input), 2048));
  const { attachmentNamespace } = await import('../src/attachments.js');
  const namespace = await attachmentNamespace(descriptor.space, descriptor.page);
  const key = Uint8Array.from(descriptor.objectId.match(/../g)!, (byte) => parseInt(byte, 16));
  const selector = attachment.attachmentSelector(corpus.channelPolicies[0].reference);
  const deadline = performance.now() + 15_000;
  for (const [code, reason] of [
    ['denied', 'denied'],
    ['not-found', 'not-found'],
    ['conflict', 'changed'],
    ['unavailable', 'unavailable'],
    ['capacity', 'unavailable'],
  ] as const) {
    const channel = new AttachmentObjectChannel(async () => ({ error: { code } }));
    await expect(
      channel.read(selector, descriptor).readCommitted(namespace, key, deadline),
    ).rejects.toMatchObject({ reason });
  }
});

it('uses only explicit HTTP capability absence to select authenticated legacy ranges', async () => {
  const policy = corpus.channelPolicies.find(
    (entry) => entry.reference.kind === 'document-current',
  )!;
  const value = corpus.cases.find((entry) => entry.name === `${policy.name}-asset`)!;
  const descriptor = attachment.attachmentDescriptor(strictJson(text(value.input), 2048));
  const raw = binary('payload' in value ? value.payload! : '', attachment.ATTACHMENT_PAYLOAD_BYTES);
  const namespace = await (
    await import('../src/attachments.js')
  ).attachmentNamespace(descriptor.space, descriptor.page);
  const key = Uint8Array.from(descriptor.objectId.match(/../g)!, (byte) => parseInt(byte, 16));
  const reference = attachment.attachmentSelector(policy.reference);
  const signal = new AbortController().signal;
  const mount = new URL('http://127.0.0.1:1/private/x/colab/');
  const fetch = vi.fn(() =>
    Promise.resolve(
      new Response(raw.slice(), {
        headers: {
          'content-type': 'application/octet-stream',
          'content-length': String(raw.length),
          etag: `"${descriptor.payloadSha256}"`,
        },
      }),
    ),
  );
  const reader = (call: AttachmentObjectCall) =>
    new AttachmentObjectChannel(call, { mount, signal }).read(reference, descriptor);
  const open = (channel: ReturnType<typeof reader>) =>
    channel.readCommitted(namespace, key, performance.now() + 5_000);
  vi.stubGlobal('fetch', fetch);
  vi.stubGlobal('location', { origin: mount.origin });
  try {
    const denied = vi.fn<AttachmentObjectCall>(async () => ({ error: { code: 'denied' } }));
    await expect(open(reader(denied))).rejects.toThrow('denied');
    expect(denied.mock.calls.map(([request]) => request.method)).toEqual(['httpread']);
    expect(fetch).not.toHaveBeenCalled();

    const legacy = vi.fn<AttachmentObjectCall>(async (request) =>
      request.method === 'httpread'
        ? { ok: { result: 'http-unavailable' } }
        : { ok: { result: 'read', offset: 0, totalBytes: raw.length, bytes: encodeBinary(raw) } },
    );
    const legacyReader = reader(legacy);
    expect(await open(legacyReader)).toEqual(raw);
    expect(await open(legacyReader)).toEqual(raw);
    expect(legacy.mock.calls.map(([request]) => request.method)).toEqual([
      'httpread',
      'read',
      'read',
    ]);
    expect(fetch).not.toHaveBeenCalled();

    const id = '11111111-1111-4111-8111-111111111111';
    const proof = '22222222-2222-4222-8222-222222222222';
    const mint = vi.fn<AttachmentObjectCall>(async () => ({
      ok: { result: 'minted-read', id, proof },
    }));
    expect(await open(reader(mint))).toEqual(raw);
    expect(mint.mock.calls.map(([request]) => request.method)).toEqual(['httpread']);
    expect(fetch).toHaveBeenCalledWith(
      new URL(`objects/read/${id}`, mount),
      expect.objectContaining({
        mode: 'same-origin',
        redirect: 'error',
        headers: { 'tmt-object-proof': proof },
      }),
    );
    fetch.mockResolvedValueOnce(new Response(null, { status: 404 }));
    await expect(open(reader(mint))).rejects.toThrow('unavailable');
    expect(mint.mock.calls.map(([request]) => request.method)).toEqual(['httpread', 'httpread']);

    const malformed = vi.fn<AttachmentObjectCall>(async () => ({ ok: { result: 'read' } }));
    await expect(open(reader(malformed))).rejects.toThrow();
    expect(malformed.mock.calls.map(([request]) => request.method)).toEqual(['httpread']);

    const later = attachment.attachmentSelector({
      ...reference,
      contentRevision: `v1:${'9'.repeat(64)}`,
    });
    let emit: Parameters<AttachmentObjectCall>[2];
    let complete: (() => void) | undefined;
    const batch = vi.fn<AttachmentObjectCall>((request, _deadline, progress) => {
      expect(request).toEqual({ method: 'httpreadbatch', selectors: [reference, later] });
      emit = progress;
      return new Promise((resolve) => {
        complete = () => resolve(objectOutcome({ ok: { result: 'mint-end' } }, 'httpreadbatch'));
      });
    });
    const prepared = new AttachmentObjectChannel(batch, { mount, signal, batchMint: () => true });
    prepared.prepareMints([reference, later, reference], performance.now() + 5_000);
    const first = open(prepared.read(reference, descriptor));
    emit?.(0, objectOutcome({ ok: { result: 'minted-read', id, proof } }, 'httpread'));
    expect(await first).toEqual(raw);
    const second = open(prepared.read(later, descriptor));
    emit?.(1, { error: { code: 'denied' } });
    complete?.();
    await expect(second).rejects.toThrow('denied');
    expect(batch).toHaveBeenCalledTimes(1);

    const mixed = vi.fn<AttachmentObjectCall>(async (request, _deadline, progress) => {
      if (request.method === 'httpreadbatch') {
        progress?.(0, { error: { code: 'denied' } });
        return { ok: { result: 'mint-end' } };
      }
      if (request.method === 'httpread') return { ok: { result: 'http-unavailable' } };
      return {
        ok: { result: 'read', offset: 0, totalBytes: raw.length, bytes: encodeBinary(raw) },
      };
    });
    const partialBatch = new AttachmentObjectChannel(mixed, {
      mount,
      signal,
      batchMint: () => true,
    });
    partialBatch.prepareMints([reference], performance.now() + 5_000);
    // A separate read learned the carrier lacks HTTP. A retained indexed denial still wins.
    expect(await open(partialBatch.read(later, descriptor))).toEqual(raw);
    await expect(open(partialBatch.read(reference, descriptor))).rejects.toThrow('denied');
    expect(mixed.mock.calls.map(([request]) => request.method)).toEqual([
      'httpreadbatch',
      'httpread',
      'read',
    ]);

    const legacyBatch = vi.fn<AttachmentObjectCall>(async (request) =>
      request.method === 'httpreadbatch'
        ? { ok: { result: 'http-unavailable' } }
        : { ok: { result: 'read', offset: 0, totalBytes: raw.length, bytes: encodeBinary(raw) } },
    );
    const fallback = new AttachmentObjectChannel(legacyBatch, {
      mount,
      signal,
      batchMint: () => true,
    });
    fallback.prepareMints([reference], performance.now() + 5_000);
    expect(await open(fallback.read(reference, descriptor))).toEqual(raw);
    expect(legacyBatch.mock.calls.map(([request]) => request.method)).toEqual([
      'httpreadbatch',
      'read',
    ]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it('mints an exact message revision or reads only its bounded ranges on an older carrier', async () => {
  const policy = corpus.channelPolicies.find((entry) => entry.reference.kind === 'message')!;
  const value = corpus.cases.find((entry) => entry.name === `${policy.name}-asset`)!;
  const descriptor = attachment.attachmentDescriptor(strictJson(text(value.input), 2048));
  const raw = binary('payload' in value ? value.payload! : '', attachment.ATTACHMENT_PAYLOAD_BYTES);
  const reference = attachment.attachmentSelector(policy.reference);
  const namespace = await (
    await import('../src/attachments.js')
  ).attachmentNamespace(descriptor.space, descriptor.page);
  const key = Uint8Array.from(descriptor.objectId.match(/../g)!, (byte) => parseInt(byte, 16));
  const mount = new URL('http://127.0.0.1:1/private/x/colab/');
  const id = '11111111-1111-4111-8111-111111111111';
  const proof = '22222222-2222-4222-8222-222222222222';
  const fetch = vi.fn(
    async () =>
      new Response(raw.slice(), {
        headers: {
          'content-type': 'application/octet-stream',
          'content-length': String(raw.length),
          etag: `"${descriptor.payloadSha256}"`,
        },
      }),
  );
  const controller = new AbortController();
  const open = (call: AttachmentObjectCall) =>
    new AttachmentObjectChannel(call, { mount, signal: controller.signal })
      .read(reference, descriptor)
      .readCommitted(namespace, key, performance.now() + 5_000);
  vi.stubGlobal('fetch', fetch);
  vi.stubGlobal('location', { origin: mount.origin });
  try {
    const mint = vi.fn<AttachmentObjectCall>(async () => ({
      ok: { result: 'minted-read', id, proof },
    }));
    expect(await open(mint)).toEqual(raw);
    expect(mint.mock.calls.map(([request]) => request)).toEqual([
      { method: 'httpread', selector: reference },
    ]);
    expect(fetch).toHaveBeenCalledTimes(1);

    const older = vi.fn<AttachmentObjectCall>(async (request) =>
      request.method === 'httpread'
        ? { ok: { result: 'http-unavailable' } }
        : { ok: { result: 'read', offset: 0, totalBytes: raw.length, bytes: encodeBinary(raw) } },
    );
    expect(await open(older)).toEqual(raw);
    expect(older.mock.calls.map(([request]) => request)).toEqual([
      { method: 'httpread', selector: reference },
      { method: 'read', selector: reference, offset: 0, count: raw.length },
    ]);
    const stale = vi.fn<AttachmentObjectCall>(async () => ({ error: { code: 'conflict' } }));
    await expect(open(stale)).rejects.toThrow('changed');
    expect(stale.mock.calls.map(([request]) => request.method)).toEqual(['httpread']);

    const disconnected = vi.fn<AttachmentObjectCall>(async () => {
      controller.abort();
      return { ok: { result: 'http-unavailable' } };
    });
    await expect(open(disconnected)).rejects.toThrow();
    expect(disconnected.mock.calls.map(([request]) => request.method)).toEqual(['httpread']);
    expect(fetch).toHaveBeenCalledTimes(1);
  } finally {
    vi.unstubAllGlobals();
  }
});

// Synthetic size spread for #6973. The sum matches the reported alpha.533 plaintext total.
const attachmentMeasurementSizes = [
  200_000, 260_000, 329_000, 401_000, 475_000, 520_000, 600_000, 645_000, 751_000, 895_000,
  1_200_798,
];

function attachmentMeasurementBytes(size: number): Uint8Array {
  const bytes = new Uint8Array(size);
  let state = size;
  for (let index = 0; index < size; index++) {
    state ^= state << 13;
    state ^= state >>> 17;
    state ^= state << 5;
    bytes[index] = state;
  }
  return bytes;
}

it('reads the #6973 synthetic size spread within the existing bounded range protocol', async () => {
  const policy = corpus.channelPolicies.find((entry) => entry.reference.kind === 'message')!;
  const value = corpus.cases.find((entry) => entry.name === `${policy.name}-asset`)!;
  const template = attachment.attachmentDescriptor(strictJson(text(value.input), 2048));
  const selector = attachment.attachmentSelector(policy.reference);
  const namespace = await (
    await import('../src/attachments.js')
  ).attachmentNamespace(template.space, template.page);
  const key = Uint8Array.from(template.objectId.match(/../g)!, (byte) => parseInt(byte, 16));
  let plainBytes = 0;
  let rangeBytes = 0;
  for (const size of attachmentMeasurementSizes) {
    const raw = attachmentMeasurementBytes(size);
    const descriptor = {
      ...template,
      plaintextBytes: String(size),
      payloadBytes: String(size),
      payloadSha256: Buffer.from(await digest(raw)).toString('hex'),
    };
    let offset = 0;
    const reader = new AttachmentObjectChannel(async (request) => {
      if (request.method !== 'read') throw new Error('range expected');
      expect(request.selector).toEqual(selector);
      expect(request.offset).toBe(offset);
      expect(request.count).toBe(Math.min(32_768, size - offset));
      const bytes = encodeBinary(raw.subarray(offset, offset + request.count));
      offset += request.count;
      rangeBytes += bytes.length;
      return { ok: { result: 'read', offset: request.offset, totalBytes: size, bytes } };
    }).read(selector, descriptor);
    expect((await reader.readCommitted(namespace, key, performance.now() + 5_000)).length).toBe(
      size,
    );
    expect(offset).toBe(size);
    plainBytes += size;
  }
  expect(plainBytes).toBe(6_276_798);
  expect(rangeBytes / plainBytes).toBeCloseTo(4 / 3, 4);
});
