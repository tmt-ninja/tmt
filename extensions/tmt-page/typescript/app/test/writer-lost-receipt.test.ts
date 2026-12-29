import { afterEach, expect, it, vi } from 'vite-plus/test';
import { encodeBinary } from '@tmt/colab-client';
import type { Connection } from '../src/connection.js';
import { classify, RECEIPT_TIMED_OUT } from '../src/connection-state.js';
import { OwnAppendRefused } from '../src/own-publication.js';
import { Writer, memoryRecords } from '../src/writer.js';

// The serve can hold an append whose receipt came too late (a page whose images kept its socket
// busy). The connection is replaced and the write is settled there, so the answer that was being
// recorded is recorded once and its sender is told so.
const hash = new Uint8Array(32).fill(7);
vi.mock('../src/own-seal.js', () => ({
  sealOwnUpdate: async (_a: unknown, head: { seq: bigint }) => ({
    seq: String(head.seq + 1n),
    envelopeHash: encodeBinary(hash),
    envelope: 'update',
  }),
  sealedRevision: () => 1,
  sealedKind: (entry: { envelope: string }) => entry.envelope,
  currentEntry: <T>(entry: T) => entry,
}));
class Channel {
  onmessage: ((event: { data: unknown }) => void) | null = null;
  postMessage() {}
  close() {}
}
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const records = [{ root: 'messages' as const, key: 'answer', value: { text: 'Yes' } }];
function connection(head: { seq: bigint; hash: Uint8Array }, append: () => Promise<void>) {
  return {
    ready: Promise.resolve(),
    active: true,
    admission: {
      registration: { deviceId: 'owner' },
      head: { revision: 1n },
      pageHead: { revision: 1n },
      ownAuthor: async () => {},
    },
    objects: { head: () => head },
    run: (fn: () => Promise<unknown>) => fn(),
    fold: {
      run: async ({ type }: { type: string }) => ({
        update: new Uint8Array(type === 'prepare-own' ? [1] : []),
      }),
    },
    waitForOwnRecords: vi.fn(async () => {}),
    append: vi.fn(append),
  };
}
/** A connection whose receipt never comes: it closes itself after 10 seconds. */
function late(head: { seq: bigint; hash: Uint8Array }) {
  const c = connection(
    head,
    () =>
      new Promise<void>((_, reject) => {
        setTimeout(() => {
          c.active = false;
          reject(new Error(RECEIPT_TIMED_OUT));
        }, 10_000);
      }),
  );
  return c;
}

async function write(first: ReturnType<typeof connection>, next: ReturnType<typeof connection>) {
  vi.useFakeTimers();
  vi.stubGlobal('BroadcastChannel', Channel);
  vi.stubGlobal('navigator', {
    locks: { request: (_key: string, _options: unknown, fn: () => unknown) => fn() },
  });
  const started = Date.now();
  const writer = new Writer(
    'own-stream',
    async () => (Date.now() - started < 10_000 ? first : next) as unknown as Connection,
    memoryRecords(),
  );
  const outcome = writer.submitOwnRecords(structuredClone(records)).then(
    () => 'recorded',
    (error: Error) => error.message,
  );
  await vi.advanceTimersByTimeAsync(31_000);
  writer.close();
  return outcome;
}

it('replaces the connection of a late receipt instead of ending the page', () => {
  expect(classify(new Error(RECEIPT_TIMED_OUT)).recovery).toBe('resync');
});

it('sends nothing again when the catch-up shows the append landed', async () => {
  const before = { seq: 4n, hash: new Uint8Array(32) };
  const first = late(before);
  const next = connection({ seq: 5n, hash }, async () => {});
  expect(await write(first, next)).toBe('recorded');
  expect(first.append).toHaveBeenCalledOnce();
  expect(next.append).not.toHaveBeenCalled();
  expect(next.waitForOwnRecords).toHaveBeenCalledOnce();
});

it('sends the same bytes once when the append did not land', async () => {
  const before = { seq: 4n, hash: new Uint8Array(32) };
  const first = late(before);
  const next = connection(before, async () => {});
  expect(await write(first, next)).toBe('recorded');
  expect(next.append).toHaveBeenCalledOnce();
  expect(next.append.mock.calls[0]).toEqual(first.append.mock.calls[0]);
});

it('fails the write when the replacement loses the receipt too', async () => {
  const before = { seq: 4n, hash: new Uint8Array(32) };
  const next = late(before);
  expect(await write(late(before), next)).not.toBe('recorded');
  expect(next.append).toHaveBeenCalledOnce();
});

// The page asks why its line ended before it opens the next one, and has only the lost one until then.
it('waits for the connection after a lost line, and sends the same bytes there once (#7613)', async () => {
  vi.stubGlobal('BroadcastChannel', Channel);
  vi.stubGlobal('navigator', {
    locks: { request: (_key: string, _options: unknown, fn: () => unknown) => fn() },
  });
  const before = { seq: 4n, hash: new Uint8Array(32) };
  const lost: ReturnType<typeof connection> = connection(before, async () => {
    lost.active = false;
    throw new Error('Sync disconnected');
  });
  const next = connection(before, async () => {});
  let current = lost;
  const after = vi.fn(async () => {
    current = next;
    return next as unknown as Connection;
  });
  const writer = new Writer(
    'own-stream',
    async () => current as unknown as Connection,
    memoryRecords(),
    after,
  );
  await writer.submitOwnRecords(structuredClone(records));
  writer.close();
  expect(after).toHaveBeenCalledExactlyOnceWith(lost);
  expect(next.append).toHaveBeenCalledOnce();
  expect(next.append.mock.calls[0]).toEqual(lost.append.mock.calls[0]);
});

// Another page was created and then this one was edited: the page reopens on the new membership log
// while this device's write is out (#8126).
// Closing the connection wipes its keys, so a step caught halfway fails on whatever it reads next.
it.each(
  [
    new Error('Fresh membership catchup required'),
    new TypeError("Cannot read properties of null (reading 'type')"),
  ].flatMap((error) =>
    ['before anything was sealed', 'while its receipt was out', 'before the page showed it'].map(
      (name, step) => ({ name, step, error }),
    ),
  ),
)('finishes a write whose connection was replaced $name ($error.message)', async (given) => {
  const { step, error } = given;
  vi.stubGlobal('BroadcastChannel', Channel);
  vi.stubGlobal('navigator', {
    locks: { request: (_key: string, _options: unknown, fn: () => unknown) => fn() },
  });
  const before = { seq: 4n, hash: new Uint8Array(32) };
  let current: ReturnType<typeof connection>;
  const next = connection(before, async () => {});
  const replaced = async () => {
    first.active = false;
    current = next;
    throw error;
  };
  const first = connection(before, step === 1 ? replaced : async () => {});
  if (step === 0) first.run = replaced;
  if (step === 2) first.waitForOwnRecords.mockImplementation(replaced);
  current = first;
  const writer = new Writer(
    'own-stream',
    async () => current as unknown as Connection,
    memoryRecords(),
  );
  await writer.submitOwnRecords(structuredClone(records));
  writer.close();
  // One entry in the stream: sent once, or the same bytes again when the receipt was lost.
  expect(first.append).toHaveBeenCalledTimes(step === 0 ? 0 : 1);
  expect(next.append).toHaveBeenCalledTimes(step === 2 ? 0 : 1);
  if (step === 1) expect(next.append.mock.calls[0]).toEqual(first.append.mock.calls[0]);
  expect(next.waitForOwnRecords).toHaveBeenCalledOnce();
});

it.each([
  ['failed on a connection still in force', new Error('Refused'), true],
  // Someone else holding the same link wrote first: the serve's answer closes a link session.
  ['was refused, though that closed the connection', new OwnAppendRefused('CONFLICT'), false],
])('does not repeat a write that %s', async (_name, error, active) => {
  vi.stubGlobal('BroadcastChannel', Channel);
  vi.stubGlobal('navigator', {
    locks: { request: (_key: string, _options: unknown, fn: () => unknown) => fn() },
  });
  const before = { seq: 4n, hash: new Uint8Array(32) };
  let current: ReturnType<typeof connection>;
  const next = connection(before, async () => {});
  const first = connection(before, async () => {
    first.active = active;
    current = next;
    throw error;
  });
  current = first;
  const writer = new Writer(
    'own-stream',
    async () => current as unknown as Connection,
    memoryRecords(),
  );
  const outcome = await writer.submitOwnRecords(structuredClone(records)).catch((e: unknown) => e);
  writer.close();
  expect(outcome).toBeInstanceOf(Error);
  expect(outcome instanceof OwnAppendRefused).toBe(error instanceof OwnAppendRefused);
  expect(first.append).toHaveBeenCalledOnce();
  expect(next.append).not.toHaveBeenCalled();
});
