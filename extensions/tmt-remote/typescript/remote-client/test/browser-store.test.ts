import assert from 'node:assert/strict';
import { afterEach, test, vi } from 'vite-plus/test';
import { readDevice, writeDevice } from '../src/browser-store.js';

/** An IndexedDB stand-in that counts connections and commits only when told to. */
function storage(outcome: 'commit' | 'abort') {
  const counts = { opened: 0, closed: 0 };
  let commit: (() => void) | undefined;
  const database = {
    close: () => void counts.closed++,
    transaction: () => {
      const transaction: Record<string, unknown> = { error: null };
      const objects = {
        transaction,
        get: () => {
          const pending: { result: unknown; onsuccess?: () => void } = { result: 'stored' };
          queueMicrotask(() => pending.onsuccess?.());
          return pending;
        },
        put: () => {
          commit = () =>
            (outcome === 'commit'
              ? (transaction.oncomplete as () => void)
              : (transaction.onabort as () => void))();
        },
      };
      return { objectStore: () => objects };
    },
  };
  vi.stubGlobal('indexedDB', {
    open: () => {
      counts.opened++;
      const opening: { result: unknown; onsuccess?: () => void } = { result: database };
      queueMicrotask(() => opening.onsuccess?.());
      return opening;
    },
  });
  return { counts, commit: () => commit?.() };
}
afterEach(() => vi.unstubAllGlobals());

test('device reads and writes close their connection', async () => {
  const fake = storage('commit');
  for (let i = 0; i < 5; i++) assert.equal(await readDevice('device'), 'stored');
  assert.deepEqual(fake.counts, { opened: 5, closed: 5 });
});

test('a device write reports success only after its transaction commits', async () => {
  const fake = storage('commit');
  let saved = false;
  const writing = writeDevice('device', { key: 1 }).then(() => (saved = true));
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.equal(saved, false, 'the put request alone is not durable');
  fake.commit();
  await writing;
  assert.deepEqual(fake.counts, { opened: 1, closed: 1 });
});

test('an aborted device write fails and still closes its connection', async () => {
  const fake = storage('abort');
  const writing = writeDevice('device', { key: 1 });
  await new Promise((resolve) => setTimeout(resolve, 10));
  fake.commit();
  await assert.rejects(writing, /Device storage failed/);
  assert.deepEqual(fake.counts, { opened: 1, closed: 1 });
});
