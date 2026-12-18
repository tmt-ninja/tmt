import { afterEach, expect, it, vi } from 'vite-plus/test';
import { encodeBinary } from '@tmt/colab-client';
import type { Connection } from '../src/connection.js';
import { classify, RECEIPT_TIMED_OUT } from '../src/connection-state.js';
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
const late = () =>
  new Promise<void>((_, reject) => {
    setTimeout(() => reject(new Error(RECEIPT_TIMED_OUT)), 10_000);
  });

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
  const first = connection(before, late);
  const next = connection({ seq: 5n, hash }, async () => {});
  expect(await write(first, next)).toBe('recorded');
  expect(first.append).toHaveBeenCalledOnce();
  expect(next.append).not.toHaveBeenCalled();
  expect(next.waitForOwnRecords).toHaveBeenCalledOnce();
});

it('sends the same bytes once when the append did not land', async () => {
  const before = { seq: 4n, hash: new Uint8Array(32) };
  const first = connection(before, late);
  const next = connection(before, async () => {});
  expect(await write(first, next)).toBe('recorded');
  expect(next.append).toHaveBeenCalledOnce();
  expect(next.append.mock.calls[0]).toEqual(first.append.mock.calls[0]);
});

it('fails the write when the replacement loses the receipt too', async () => {
  const before = { seq: 4n, hash: new Uint8Array(32) };
  const next = connection(before, late);
  expect(await write(connection(before, late), next)).not.toBe('recorded');
  expect(next.append).toHaveBeenCalledOnce();
});
