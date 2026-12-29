import { afterEach, expect, it, vi } from 'vite-plus/test';
import { encodeBinary } from '@tmt/colab-client';
import type { Connection } from '../src/connection.js';
import { OwnCheckpointRefused } from '../src/own-publication.js';
import { Writer, memoryRecords } from '../src/writer.js';

// The serve's owner fold can already hold a checkpoint of this device's stream at its head. This
// device's own checkpoint there is then refused with `CONFLICT`: it was never stored, so it must
// not stay in the saved writer state to be replayed (and refused again) before every later write,
// and the combine must not report success (#4275).
vi.mock('@tmt/colab-client', async (original) => ({
  ...(await original<typeof import('@tmt/colab-client')>()),
  Envelope: {
    seal: async () => ({ hash: async () => new Uint8Array(32), toBytes: () => new Uint8Array() }),
  },
}));
vi.mock('../src/own-seal.js', () => ({
  sealOwnUpdate: async (_a: unknown, head: { seq: bigint }, update: Uint8Array) => ({
    seq: String(head.seq + 1n),
    envelopeHash: 'hash',
    envelope: 'envelope',
    update: update.slice(),
  }),
  sealedRevision: () => 1,
  // The fixture entries carry their kind where a sealed envelope would.
  sealedKind: (entry: { envelope: string }) => entry.envelope,
  currentEntry: <T>(entry: T) => entry,
}));
const device = '00000000-0000-4000-8000-000000000004';
const stream = 'own-stream';

class Channel {
  onmessage: ((event: { data: unknown }) => void) | null = null;
  postMessage() {}
  close() {}
}
afterEach(() => vi.unstubAllGlobals());

function leader(
  options: {
    refuse?: () => Error;
    saved?: ReturnType<typeof saved>;
    lands?: boolean;
    finishes?: boolean;
  } = {},
) {
  vi.stubGlobal('BroadcastChannel', Channel);
  vi.stubGlobal('navigator', {
    locks: { request: (_key: string, _options: unknown, fn: () => unknown) => fn() },
  });
  const appended: { seq: string }[] = [];
  let conflict = !options.lands;
  const refusal = options.refuse ?? (() => new OwnCheckpointRefused());
  const connection = {
    ready: Promise.resolve(),
    active: true,
    admission: {
      registration: { deviceId: device, keys: { sign: new Uint8Array(32) } },
      root: new Uint8Array(32),
      head: { revision: 1n },
      pageHead: { revision: 1n },
      space: 's',
      page: 'p',
      epoch: '1',
      ownAuthor: async () => {},
    },
    objects: {
      head: () => ({ seq: 12n, hash: new Uint8Array(32) }),
      tail: () => 12,
    },
    run: (fn: () => Promise<unknown>) => fn(),
    fold: {
      run: async (command: { type: string }) => ({
        // `own-conflict` answers with no held update; `encode-own` and `check` answer as the
        // worker would for this stream.
        update: new Uint8Array(command.type === 'encode-own' ? [1] : []),
      }),
    },
    waitForOwnRecords: async () => {},
    append: async (entry: { seq: string }) => {
      appended.push(entry);
      // The serve answers the checkpoint at the folded head with CONFLICT; later appends land.
      if (conflict && appended.length === 1) throw refusal();
      conflict = false;
    },
  };
  const records = memoryRecords();
  if (options.saved) void records(stream, options.saved);
  const writer = new Writer(
    stream,
    async () => connection as unknown as Connection,
    records,
    undefined,
    async () => options.finishes === true,
  );
  return { writer, records, appended };
}

it('drops a checkpoint the serve refused with CONFLICT, reports it not combined, and seals the next write', async () => {
  const { writer, records, appended } = leader();
  try {
    await Promise.resolve();
    // The combine does not succeed silently, and does not throw into the caller.
    await expect(writer.compact()).resolves.toEqual({ outcome: 'not-combined' });
    // Nothing is left to replay before a later write.
    const saved = await records<{ pending: unknown }>(stream);
    expect(saved?.pending).toBeNull();
    // The next write is sealed on its own and lands once; the refused checkpoint is not resent.
    await writer.submit(new Uint8Array([9]));
    expect(appended).toHaveLength(2);
    expect(appended[1]!.seq).toBe('13');
  } finally {
    writer.close();
  }
});

/** A new writer has looked for an unfinished write by then. */
const opened = () => new Promise((resolve) => setTimeout(resolve));
const saved = (kind: 'checkpoint' | 'update') => ({
  pending: {
    id: '00000000-0000-4000-8000-0000000000a1',
    entry: { seq: '12', envelopeHash: encodeBinary(new Uint8Array(32).fill(7)), envelope: kind },
  },
  completed: [] as string[],
});

it('drops a checkpoint saved before the fix when its replay is refused, and seals the write that found it', async () => {
  const { writer, records, appended } = leader();
  try {
    await records(stream, saved('checkpoint'));
    await writer.submit(new Uint8Array([9]));
    // The replay was refused once and not offered again; the write landed at head + 1.
    expect(appended.map((entry) => entry.seq)).toEqual(['12', '13']);
    expect((await records<{ pending: unknown }>(stream))?.pending).toBeNull();
  } finally {
    writer.close();
  }
});

it('never drops a saved update, whatever the refusal says', async () => {
  for (const refuse of [() => new Error('CONFLICT'), () => new OwnCheckpointRefused()]) {
    const { writer, records, appended } = leader({ refuse });
    try {
      await records(stream, saved('update'));
      await expect(writer.submit(new Uint8Array([9]))).rejects.toThrow();
      // Only the replay was offered; the saved update is still there for the next try.
      expect(appended.map((entry) => entry.seq)).toEqual(['12']);
      expect(
        (await records<{ pending: { entry: { seq: string } } }>(stream))?.pending.entry.seq,
      ).toBe('12');
    } finally {
      writer.close();
    }
  }
});

it('finishes a write that an earlier page left, without another write (#9795)', async () => {
  const { writer, records, appended } = leader({
    saved: saved('update'),
    finishes: true,
    refuse: () => new Error('lost'),
  });
  try {
    await opened();
    // The line broke again: the exact bytes stay.
    expect(appended.map((entry) => entry.seq)).toEqual(['12']);
    expect((await records<{ pending: unknown }>(stream))?.pending).not.toBeNull();
    expect(writer.unfinished).toBe(true);
  } finally {
    writer.close();
  }
  const next = leader({ saved: saved('update'), lands: true, finishes: true });
  try {
    await opened();
    expect(next.appended).toEqual([saved('update').pending.entry]);
    expect(await next.records(stream)).toEqual({
      pending: null,
      completed: [saved('update').pending.id],
    });
    expect(next.writer.unfinished).toBe(false);
  } finally {
    next.writer.close();
  }
});

it.each([
  ['no write was left', undefined, true],
  ['the write that was left waits for the next one', saved('update'), false],
])('sends nothing at the start when %s (#9795)', async (_when, left, finishes) => {
  const { writer, records, appended } = leader({ saved: left, finishes });
  try {
    await opened();
    expect(appended).toEqual([]);
    expect(await records(stream)).toEqual(left);
  } finally {
    writer.close();
  }
});

it('drops a refused checkpoint that an earlier page left, and the next write lands (#9795)', async () => {
  const { writer, records, appended } = leader({ saved: saved('checkpoint'), finishes: true });
  try {
    await opened();
    expect(appended.map((entry) => entry.seq)).toEqual(['12']);
    expect((await records<{ pending: unknown }>(stream))?.pending).toBeNull();
    await writer.submit(new Uint8Array([9]));
    expect(appended.map((entry) => entry.seq)).toEqual(['12', '13']);
  } finally {
    writer.close();
  }
});

it('knows a write of this page that the line left, not one of an earlier page (#9795)', async () => {
  const lost = leader({ refuse: () => new Error('lost') });
  const earlier = leader({ saved: saved('update') });
  try {
    await expect(lost.writer.submit(new Uint8Array([9]))).rejects.toThrow();
    expect(lost.writer.unfinished).toBe(true);
    await opened();
    expect(earlier.writer.unfinished).toBe(false);
  } finally {
    lost.writer.close();
    earlier.writer.close();
  }
});
