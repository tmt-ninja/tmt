import { afterEach, expect, it, test, vi } from 'vite-plus/test';
import { attachment, decodeText, digest, Envelope } from '@tmt/colab-client';
import {
  AttachmentObjectChannel,
  type AttachmentObjectOutcome,
  type AttachmentObjectRequest,
} from '../src/attachment-channel.js';
import {
  AttachmentService,
  AttachmentStaleError,
  AttachmentUploadError,
} from '../src/attachment-service.js';
import {
  AdmittedAttachmentRead,
  attachmentNamespace,
  readFailure,
  type CommittedObjectVerifier,
} from '../src/attachments.js';
import type { Connection } from '../src/connection.js';

const space = 'a'.repeat(32);
const page = '11111111-1111-4111-8111-111111111111';
const device = '22222222-2222-4222-8222-222222222222';
const messageId = '33333333-3333-4333-8333-333333333333';

type Script = (request: AttachmentObjectRequest, calls: AttachmentObjectRequest[]) => unknown;
const hex = (n: number) => 'ab'.repeat(32).slice(0, n);

async function fixture(
  options: {
    script?: Script;
    revision?: () => string;
    contentRevision?: () => string;
    payloadBytes?: number;
    /** What a connection reopened for the object channel answers; none offers no reopen. */
    replacement?: Script;
  } = {},
) {
  const signer = (await crypto.subtle.generateKey('Ed25519', false, [
    'sign',
    'verify',
  ])) as CryptoKeyPair;
  const first = connect(signer, options, options.script);
  const reopened: Connection[] = [];
  const replacement = options.replacement
    ? connect(signer, options, options.replacement)
    : undefined;
  // As in the live page, the connection asked for after a reopen is the replacement.
  let current = first.connection;
  const service = new AttachmentService({
    connection: async () => current,
    line: () => current,
    available: () => true,
    sharing: 'private',
    ...(replacement && {
      reopen: async (from: Connection) => {
        reopened.push(from);
        return (current = replacement.connection);
      },
    }),
  });
  const { calls, admission, deadlines } = first;
  return { service, calls, admission, deadlines, reopened, replacement };
}
function connect(
  signer: CryptoKeyPair,
  options: { revision?: () => string; contentRevision?: () => string; payloadBytes?: number },
  script: Script | undefined,
) {
  const calls: AttachmentObjectRequest[] = [];
  /** The deadline each request carried, in order. */
  const deadlines: [AttachmentObjectRequest['method'], number][] = [];
  let received = 0;
  const channel = new AttachmentObjectChannel(
    async (request, deadline): Promise<AttachmentObjectOutcome> => {
      calls.push(structuredClone(request));
      deadlines.push([request.method, deadline]);
      const scripted = script?.(request, calls);
      if (scripted !== undefined) {
        if (scripted instanceof Error) throw scripted;
        return scripted as AttachmentObjectOutcome;
      }
      switch (request.method) {
        case 'config':
          return {
            ok: {
              result: 'config',
              projection: 'browser',
              backend: { id: 'local', source: 'x', editable: false },
              capabilities: { immutableCreate: true, chunkedRead: true, recoverByOriginalId: true },
              limits: { payloadBytes: options.payloadBytes ?? 12 * 1024 * 1024, chunkBytes: 32768 },
            },
          };
        case 'begin':
          received = 0;
          return { ok: { result: 'pending', nextIndex: 0, received: 0 } };
        case 'part':
          received = request.index + 1;
          return { ok: { result: 'progress', nextIndex: request.index + 1, received } };
        case 'commit': {
          const begin = calls.find((c) => c.method === 'begin' || c.method === 'status') as {
            descriptor: attachment.AttachmentDescriptor;
          };
          return {
            ok: {
              result: 'committed',
              opaqueKey: Array.from({ length: 32 }, () => 1).reduce(
                (s, v) => s + String.fromCharCode(v),
                '',
              ),
              payloadSha256: begin.descriptor.payloadSha256,
              payloadBytes: Number(begin.descriptor.payloadBytes),
            },
          };
        }
        default:
          throw new Error(`unscripted ${request.method}`);
      }
    },
  );
  const admission = {
    reader: undefined,
    head: { revision: 1n, hash: new Uint8Array(32) },
    pageHead: { revision: 1n, hash: new Uint8Array(32) },
    root: {},
    space,
    page,
    epoch: '1',
    registration: { deviceId: device, keys: { sign: signer.privateKey } },
    validatePage() {},
    author() {},
    readRoot: () => new Uint8Array(32),
  };
  const connection = {
    active: true,
    admission,
    attachmentObjects: channel,
    objects: { hasUnseenCut: () => false },
    attachmentSnapshot: async () => ({
      admission,
      revision: options.revision?.() ?? `v1:${hex(64)}`,
      contentRevision: options.contentRevision?.() ?? `v1:${hex(64)}`,
    }),
  } as unknown as Connection;
  return { connection, calls, admission, deadlines };
}
const input = (size = 100 * 1024) => ({
  filename: 'notes.bin',
  mediaType: 'application/octet-stream',
  bytes: Uint8Array.from({ length: size }, (_, i) => (i * 31 + 7) & 0xff),
});

it('a read of the page has no deadline, while an upload request keeps its own bound', async () => {
  const { service, deadlines } = await fixture();
  await service.limits();
  expect(deadlines).toEqual([['config', Number.POSITIVE_INFINITY]]);
  deadlines.length = 0;
  await service.upload(input(), { kind: 'message', messageId }, () => {});
  expect(deadlines.map(([method]) => method)).toContain('commit');
  for (const [method, deadline] of deadlines.filter(([method]) => method !== 'config'))
    expect(Number.isFinite(deadline), method).toBe(true);
});

it('uploads one frozen original in order and binds it to the preallocated message', async () => {
  const { service, calls } = await fixture();
  const progress: number[] = [];
  const stored = await service.upload(input(), { kind: 'message', messageId }, (sent) =>
    progress.push(sent),
  );
  const methods = calls.map((c) => c.method);
  expect(methods[0]).toBe('config');
  expect(methods[1]).toBe('begin');
  expect(methods.at(-1)).toBe('commit');
  const parts = calls.filter((c) => c.method === 'part') as { index: number; transferId: string }[];
  expect(parts.map((p) => p.index)).toEqual([...parts.keys()]);
  expect(
    new Set(
      calls.filter((c) => 'transferId' in c).map((c) => (c as { transferId: string }).transferId),
    ).size,
  ).toBe(1);
  const d = stored.original.descriptor;
  const raw = Buffer.concat(parts.map(({ index }) => stored.original.part(index)));
  expect(decodeText(raw.subarray(0, 4))).toBe('TCOB');
  expect(raw[4]).toBe(2);
  expect(Number(d.payloadBytes)).toBe(raw.length);
  expect(d.payloadSha256).toBe(Buffer.from(await digest(raw)).toString('hex'));
  const legacy = Envelope.fromBytes(raw).toJson();
  expect(raw.length / Number(d.plaintextBytes)).toBeLessThan(1.01);
  expect(legacy.length / Number(d.plaintextBytes)).toBeGreaterThan(1.33);
  expect(d.source).toEqual({ kind: 'message', writerId: device, messageId, messageRevision: '1' });
  expect(d.filename).toBe('notes.bin');
  expect(d.mediaType).toBe('application/octet-stream');
  expect(progress.at(-1)).toBe(parts.length);
});

it('a lost part leaves the same original unknown, and status continues it without replay', async () => {
  let failed = false;
  const { service, calls } = await fixture({
    script: (request) => {
      if (request.method === 'part' && request.index === 2 && !failed) {
        failed = true;
        return { error: { code: 'unknown' } };
      }
      if (request.method === 'status')
        return { ok: { result: 'pending', nextIndex: 2, received: 2 * 32768, expiresAtMs: 5 } };
      return undefined;
    },
  });
  const failure = await service
    .upload(input(), { kind: 'message', messageId }, () => {})
    .catch((e) => e);
  expect(failure).toBeInstanceOf(AttachmentUploadError);
  expect(failure.failure.kind).toBe('unknown');
  const original = failure.failure.original;
  const begins = calls.filter((c) => c.method === 'begin').length;
  const stored = await service.resume(
    original,
    { filename: 'notes.bin', size: 100 * 1024 },
    () => {},
  );
  expect(stored.original).toBe(original);
  // No begin again and no new transfer identity: status asks about the same original.
  expect(calls.filter((c) => c.method === 'begin')).toHaveLength(begins);
  const status = calls.find((c) => c.method === 'status') as { transferId: string };
  expect(status.transferId).toBe(original.transferId);
  const resumed = calls.slice(calls.findIndex((c) => c.method === 'status') + 1);
  expect((resumed[0] as { index: number }).index).toBe(2);
  expect(resumed.at(-1)!.method).toBe('commit');
});

const PATIENT = { timeout: 4_000 };
afterEach(() => void vi.restoreAllMocks());
/** Holds every part until the test answers it, in any order. */
async function heldParts(size: number) {
  // The page's clock stands still unless a test moves it: a busy computer is not a slow line.
  const clock = { now: 1_000 };
  vi.spyOn(performance, 'now').mockImplementation(() => clock.now);
  const waiting = new Map<number, (outcome?: unknown) => void>();
  const asked: number[] = [];
  let most = 0;
  const made = await fixture({
    script: (request) => {
      if (request.method !== 'part') return undefined;
      const { index } = request;
      asked.push(index);
      return new Promise((resolve) => {
        waiting.set(index, (outcome) => {
          waiting.delete(index);
          resolve(
            outcome ?? { ok: { result: 'progress', nextIndex: index + 1, received: index + 1 } },
          );
        });
        most = Math.max(most, waiting.size);
      });
    },
  });
  const progress: number[] = [];
  const upload = made.service
    .upload(input(size), { kind: 'message', messageId }, (sent) => progress.push(sent))
    .catch((error) => error);
  return { ...made, clock, waiting, asked, progress, upload, most: () => most };
}

it('sends up to five parts at once, in order, and its progress never goes back (#9339)', async () => {
  const { waiting, asked, progress, upload, calls, most } = await heldParts(20 * 32768);
  const total = 21;
  for (let index = 0; index < total; index++) {
    await vi.waitFor(() => expect(waiting.has(index)).toBe(true), PATIENT);
    waiting.get(index)!();
  }
  expect(await upload).not.toBeInstanceOf(Error);
  expect(asked).toEqual(Array.from({ length: total }, (_, index) => index));
  expect(most()).toBe(5);
  expect(progress).toEqual(Array.from({ length: total + 1 }, (_, index) => index));
  expect(calls.at(-1)!.method).toBe('commit');
});

it('sends one part at a time while the answers are slow (#9339)', async () => {
  const { waiting, upload, most, clock } = await heldParts(6 * 32768);
  for (let index = 0; index < 7; index++) {
    await vi.waitFor(() => expect(waiting.has(index)).toBe(true), PATIENT);
    clock.now += 6_000;
    waiting.get(index)!();
  }
  expect(await upload).not.toBeInstanceOf(Error);
  expect(most()).toBe(1);
});

for (const { code, failure } of [
  { code: 'capacity', failure: { kind: 'refused', reason: 'capacity' } },
  { code: 'unknown', failure: { kind: 'unknown' } },
])
  test(`a part answered ${code} ends the upload though later parts are on their way`, async () => {
    const { waiting, asked, upload, calls } = await heldParts(20 * 32768);
    for (let index = 0; index < 4; index++) {
      await vi.waitFor(() => expect(waiting.has(index)).toBe(true), PATIENT);
      waiting.get(index)!();
    }
    await vi.waitFor(() => expect(waiting.size).toBe(5), PATIENT);
    waiting.get(4)!({ error: code === 'capacity' ? { code, limit: 'namespace-bytes' } : { code } });
    expect((await upload).failure).toMatchObject(failure);
    const before = asked.length;
    for (const answer of waiting.values()) answer({ error: { code: 'conflict' } });
    await new Promise((resolve) => setTimeout(resolve));
    // No part leaves after it, and nothing is committed: the store keeps no half file.
    expect(asked).toHaveLength(before);
    expect(calls.some(({ method }) => method === 'commit')).toBe(false);
  });

it('resumes though parts of the earlier connection came in after the status answer (#9339)', async () => {
  let late = 0;
  const { service, calls } = await fixture({
    script: (request) => {
      if (request.method === 'part' && !late) return { error: { code: 'unknown' } };
      if (request.method === 'status') {
        late = 3;
        return { ok: { result: 'pending', nextIndex: 0, received: 0, expiresAtMs: 5 } };
      }
      // The store answers a part that it holds with how far it is.
      if (request.method === 'part') {
        const nextIndex = Math.max(late, request.index + 1);
        return { ok: { result: 'progress', nextIndex, received: nextIndex } };
      }
      return undefined;
    },
  });
  const failure = await service
    .upload(input(), { kind: 'message', messageId }, () => {})
    .catch((e) => e);
  const { original } = failure.failure;
  await service.resume(original, { filename: 'notes.bin', size: 100 * 1024 }, () => {});
  expect(calls.at(-1)!.method).toBe('commit');
});

it('a thrown request after the first one left is unknown, never refused', async () => {
  const { service } = await fixture({
    script: (request) => (request.method === 'part' ? new Error('socket closed') : undefined),
  });
  const failure = await service
    .upload(input(), { kind: 'message', messageId }, () => {})
    .catch((e) => e);
  expect(failure.failure.kind).toBe('unknown');
});

it('a denied begin is a refusal that sent no part', async () => {
  const { service, calls } = await fixture({
    script: (request) => (request.method === 'begin' ? { error: { code: 'denied' } } : undefined),
  });
  const failure = await service
    .upload(input(), { kind: 'message', messageId }, () => {})
    .catch((e) => e);
  expect(failure.failure).toEqual({ kind: 'refused', reason: 'denied' });
  expect(calls.some((c) => c.method === 'part')).toBe(false);
});

it('a status answer that the original is gone is reported as gone', async () => {
  const { service } = await fixture({
    script: (request) =>
      request.method === 'status' ? { ok: { result: 'state', state: 'expired' } } : undefined,
  });
  const stored = await service.upload(input(10), { kind: 'message', messageId }, () => {});
  const failure = await service
    .resume(stored.original, { filename: 'notes.bin', size: 10 }, () => {})
    .catch((e) => e);
  expect(failure.failure).toEqual({ kind: 'gone' });
});

it('refuses before sealing when the backend cannot recover by original id or the payload is too large', async () => {
  const none = await fixture({
    script: (request) =>
      request.method === 'config'
        ? {
            ok: {
              result: 'config',
              projection: 'browser',
              backend: { id: 'x', source: 'x', editable: false },
              capabilities: {
                immutableCreate: true,
                chunkedRead: true,
                recoverByOriginalId: false,
              },
              limits: { payloadBytes: 1024, chunkBytes: 32768 },
            },
          }
        : undefined,
  });
  const a = await none.service
    .upload(input(10), { kind: 'message', messageId }, () => {})
    .catch((e) => e);
  expect(a.failure).toEqual({ kind: 'refused', reason: 'unavailable' });
  expect(none.calls.map((c) => c.method)).toEqual(['config']);
  const small = await fixture({ payloadBytes: 1024 });
  const b = await small.service
    .upload(input(4096), { kind: 'message', messageId }, () => {})
    .catch((e) => e);
  expect(b.failure).toEqual({ kind: 'refused', reason: 'too-large' });
  expect(small.calls.map((c) => c.method)).toEqual(['config']);
});

it('a document attachment is fenced by the content revision, not the page revision', async () => {
  let revision = `v1:${hex(64)}`,
    contentRevision = revision;
  const { service } = await fixture({
    revision: () => revision,
    contentRevision: () => contentRevision,
  });
  const source = 'Page source';
  const stored = await service.upload(input(10), { kind: 'document', source }, () => {});
  // A comment or an agent's answer moves the page revision alone (#8151).
  revision = `v1:${'cd'.repeat(32)}`;
  const commented = await service.publication([stored], source).catch((e) => e);
  expect(commented).not.toBeInstanceOf(AttachmentStaleError);
  contentRevision = `v1:${'ef'.repeat(32)}`;
  const edited = await service.publication([stored], source).catch((e) => e);
  expect(edited).toBeInstanceOf(AttachmentStaleError);
});

it('an upload to a page far behind the log cites the page head, which the serve compares (#8178)', async () => {
  const { service, admission } = await fixture();
  // Outside the append window a write cites the log head; an upload never does.
  admission.head = { revision: 300n, hash: new Uint8Array(32).fill(9) };
  const { original } = await service.upload(input(), { kind: 'message', messageId }, () => {});
  expect(original.descriptor.membershipRevision).toBe('1');
  expect(original.base).toBe(
    await attachment.messageFence({
      space,
      page,
      epoch: '1',
      membershipRevision: '1',
      membershipHash: new Uint8Array(32),
      author: device,
    }),
  );
});

it('a message attachment is fenced by the page head, not the page revision', async () => {
  let revision = `v1:${hex(64)}`;
  const fx = await fixture({ revision: () => revision });
  const { service, admission } = fx;
  const stored = await service.upload(input(10), { kind: 'message', messageId }, () => {});
  // A foreign write moves the page revision: the fence does not, so it is not stale.
  revision = `v1:${'cd'.repeat(32)}`;
  const moved = await service.publication([stored]).catch((e) => e);
  expect(moved).not.toBeInstanceOf(AttachmentStaleError);
  // A membership change does.
  admission.pageHead = { revision: 2n, hash: new Uint8Array(32) };
  const failure = await service.publication([stored]).catch((e) => e);
  expect(failure).toBeInstanceOf(AttachmentStaleError);
  expect(failure.attachmentIds).toEqual([stored.original.descriptor.attachmentId]);
});

it('the message fence is not a page revision and changes with epoch or membership hash', async () => {
  const { service, admission } = await fixture();
  const stored = await service.upload(input(10), { kind: 'message', messageId }, () => {});
  expect(stored.original.base).toMatch(/^v1:[0-9a-f]{64}$/);
  expect(stored.original.base).not.toBe(`v1:${hex(64)}`);
  admission.pageHead = { revision: 1n, hash: Uint8Array.from({ length: 32 }, () => 7) };
  const hashMoved = await service.publication([stored]).catch((e) => e);
  expect(hashMoved).toBeInstanceOf(AttachmentStaleError);
});

it('a status question that cannot be answered leaves the original unknown, not refused', async () => {
  const { service } = await fixture({
    script: (request) => (request.method === 'status' ? new Error('socket closed') : undefined),
  });
  const stored = await service.upload(input(10), { kind: 'message', messageId }, () => {});
  const failure = await service
    .resume(stored.original, { filename: 'notes.bin', size: 10 }, () => {})
    .catch((e) => e);
  expect(failure.failure.kind).toBe('unknown');
  expect(failure.failure.original).toBe(stored.original);
});

it('a status state of unavailable or unknown keeps the original unknown; expired, discarded and notObserved are gone', async () => {
  let state = 'unavailable';
  const { service } = await fixture({
    script: (request) =>
      request.method === 'status' ? { ok: { result: 'state', state } } : undefined,
  });
  const stored = await service.upload(input(10), { kind: 'message', messageId }, () => {});
  const ask = () =>
    service
      .resume(stored.original, { filename: 'notes.bin', size: 10 }, () => {})
      .catch((e) => e.failure);
  for (state of ['unavailable', 'unknown'])
    expect(await ask()).toMatchObject({ kind: 'unknown', original: stored.original });
  for (state of ['expired', 'discarded', 'notObserved'])
    expect(await ask()).toEqual({ kind: 'gone' });
});

const sha256Hex = async (value: string) =>
  [...new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value)))]
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');

it('a document upload is a content asset bound to the digest of the source being written', async () => {
  const { service } = await fixture();
  const stored = await service.upload(
    input(10),
    { kind: 'document', source: '<h1>a</h1>' },
    () => {},
  );
  const d = stored.original.descriptor;
  expect(d.namespace).toBe('content');
  expect(d.source).toEqual({ kind: 'document', sourceDigest: await sha256Hex('<h1>a</h1>') });
});

it('document publication refuses a file bound to a source other than the one being written', async () => {
  const { service } = await fixture();
  const stored = await service.upload(input(10), { kind: 'document', source: 'one' }, () => {});
  const failure = await service.publication([stored], 'two').catch((e) => e);
  expect(failure).toBeInstanceOf(AttachmentStaleError);
  expect(failure.attachmentIds).toEqual([stored.original.descriptor.attachmentId]);
});

// A connection upgraded without an origin has no object channel: Remote's setup missed its budget
// (#4297). The serve says so, and an attachment reconnects once for it.
const noChannel = { error: { code: 'no-object-channel' } };
const COOLDOWN = 1_000;

it('reopens once, no earlier than the cool-down, when the connection has no object channel', async () => {
  vi.useFakeTimers();
  try {
    const { service, reopened, replacement } = await fixture({
      script: () => noChannel,
      replacement: () => undefined,
    });
    let settled = false;
    const stored = service
      .upload(input(10), { kind: 'message', messageId }, () => {})
      .finally(() => (settled = true));
    await vi.advanceTimersByTimeAsync(COOLDOWN - 1);
    expect(reopened).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(1);
    expect(reopened).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(20_000);
    await stored;
    // The replacement connection carried the whole upload, and nothing reopened twice.
    expect(replacement!.calls.map((call) => call.method)).toEqual([
      'config',
      'begin',
      'part',
      'commit',
    ]);
    expect(settled).toBe(true);
    expect(reopened).toHaveLength(1);
  } finally {
    vi.useRealTimers();
  }
});

it('a repeat of no object channel is a typed refusal after exactly one reopen', async () => {
  vi.useFakeTimers();
  try {
    const { service, reopened, replacement } = await fixture({
      script: () => noChannel,
      replacement: () => noChannel,
    });
    const failure = service
      .upload(input(10), { kind: 'message', messageId }, () => {})
      .catch((e) => e.failure);
    await vi.advanceTimersByTimeAsync(COOLDOWN * 5);
    expect(await failure).toEqual({ kind: 'refused', reason: 'no-object-channel' });
    expect(reopened).toHaveLength(1);
    expect(replacement!.calls).toHaveLength(1);
    // A later attempt is its own attempt: it may reopen once more.
    const again = service
      .upload(input(10), { kind: 'message', messageId }, () => {})
      .catch((e) => e.failure);
    await vi.advanceTimersByTimeAsync(COOLDOWN * 5);
    expect(await again).toEqual({ kind: 'refused', reason: 'no-object-channel' });
    expect(reopened).toHaveLength(2);
  } finally {
    vi.useRealTimers();
  }
});

it('without a way to reopen, no object channel is the same typed refusal and nothing waits', async () => {
  const { service } = await fixture({ script: () => noChannel });
  const failure = await service
    .upload(input(10), { kind: 'message', messageId }, () => {})
    .catch((e) => e.failure);
  expect(failure).toEqual({ kind: 'refused', reason: 'no-object-channel' });
});

it('only no object channel reopens: every other refusal stays what it was', async () => {
  for (const code of ['unavailable', 'denied', 'capacity', 'invalid']) {
    const { service, reopened } = await fixture({
      script: () => ({ error: { code, ...(code === 'capacity' ? { limit: 'x' } : {}) } }),
      replacement: () => undefined,
    });
    const failure = await service
      .upload(input(10), { kind: 'message', messageId }, () => {})
      .catch((e) => e.failure);
    expect(failure).toMatchObject({ kind: 'refused', reason: code });
    expect(reopened).toHaveLength(0);
  }
});

it('a status question on a connection with no object channel reopens once too', async () => {
  vi.useFakeTimers();
  try {
    const uploaded = await fixture();
    const stored = await uploaded.service.upload(
      input(10),
      { kind: 'message', messageId },
      () => {},
    );
    const { service, reopened, replacement } = await fixture({
      script: () => noChannel,
      replacement: (request) =>
        request.method === 'status'
          ? { ok: { result: 'pending', nextIndex: 0, received: 0 } }
          : undefined,
    });
    const resumed = service.resume(stored.original, { filename: 'notes.bin', size: 10 }, () => {});
    await vi.advanceTimersByTimeAsync(COOLDOWN);
    await resumed;
    expect(reopened).toHaveLength(1);
    expect(replacement!.calls[0]!.method).toBe('status');
  } finally {
    vi.useRealTimers();
  }
});

// A read finds the same (#9560): a page opened just after Colab started has pictures to draw.
async function reading(script: Script, replacement?: Script) {
  const uploaded = await fixture();
  const { original } = await uploaded.service.upload(
    input(10),
    { kind: 'message', messageId },
    () => {},
  );
  const { descriptor } = original;
  const [bytes] = uploaded.calls.flatMap((call) => (call.method === 'part' ? [call.bytes] : []));
  // Who may read what is not the subject here. The channel and its refusals are the real ones.
  vi.spyOn(AdmittedAttachmentRead, 'capture').mockResolvedValue({
    descriptor,
    disclose: async (objects: CommittedObjectVerifier) =>
      objects.readCommitted(
        await attachmentNamespace(descriptor.space, descriptor.page),
        Uint8Array.from(descriptor.objectId.match(/../g)!, (byte) => parseInt(byte, 16)),
        Infinity,
      ),
  } as unknown as AdmittedAttachmentRead);
  const answers: Script = () => ({
    ok: {
      result: 'read',
      offset: 0,
      totalBytes: Number(descriptor.payloadBytes),
      bytes,
    },
  });
  const made = await fixture({ script, replacement: replacement ?? answers });
  const open = () =>
    made.service.open({ kind: 'document' }, descriptor).then(
      (read) => read.length,
      (error) => readFailure(error),
    );
  return { ...made, open, size: Number(descriptor.payloadBytes) };
}

/** Until a read waits for the cool-down: what comes before it is not on the clock. */
async function cooling() {
  while (!vi.getTimerCount()) await new Promise(setImmediate);
}

it('pictures read on a connection with no object channel share one reopening', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] });
  try {
    const { open, reopened, size } = await reading(() => noChannel);
    const all = Promise.all([open(), open(), open()]);
    await cooling();
    await vi.advanceTimersByTimeAsync(COOLDOWN - 1);
    expect(reopened).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(1);
    expect(await all).toEqual([size, size, size]);
    expect(reopened).toHaveLength(1);
    expect(await open()).toBe(size);
    expect(reopened).toHaveLength(1);
  } finally {
    vi.useRealTimers();
    vi.restoreAllMocks();
  }
});

it('pictures that the new connection refuses too do not reopen it again, a later Retry does', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] });
  try {
    const { open, reopened, replacement } = await reading(
      () => noChannel,
      () => noChannel,
    );
    const first = open();
    await cooling();
    await vi.advanceTimersByTimeAsync(COOLDOWN);
    expect(await first).toBe('unavailable');
    expect([await open(), await open()]).toEqual(['unavailable', 'unavailable']);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(reopened).toHaveLength(1);
    expect(replacement!.calls).toHaveLength(3);
    const retry = open();
    await cooling();
    await vi.advanceTimersByTimeAsync(COOLDOWN);
    expect(await retry).toBe('unavailable');
    expect(reopened).toHaveLength(2);
  } finally {
    vi.useRealTimers();
    vi.restoreAllMocks();
  }
});

it('a read refused for another reason reopens nothing', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] });
  try {
    for (const [code, reason] of [
      ['unavailable', 'unavailable'],
      ['denied', 'denied'],
      ['not-found', 'not-found'],
      ['conflict', 'changed'],
    ]) {
      const { open, reopened } = await reading(() => ({ error: { code } }));
      expect(await open()).toBe(reason);
      await vi.advanceTimersByTimeAsync(COOLDOWN * 5);
      expect(reopened).toHaveLength(0);
    }
  } finally {
    vi.useRealTimers();
    vi.restoreAllMocks();
  }
});
