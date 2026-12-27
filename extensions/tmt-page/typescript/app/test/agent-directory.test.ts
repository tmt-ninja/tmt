import { expect, it } from 'vite-plus/test';
import { DirectoryStore, type DirectorySource } from '../src/agent-directory.js';
import { ACTIVITY_READ_INTERVAL_MS } from '../src/ask-attempt.js';
import type { AgentDestination } from '../src/live-ask.js';

// One agent directory read per binding, shared by its composers (#7087).
const agent = (id: string) => ({ machine: 'm', agent: id, agentName: id }) as AgentDestination;
function source(options: { fresh?: () => boolean } = {}) {
  const pending: { resolve(agents: AgentDestination[]): void; reject(error: Error): void }[] = [];
  let changed: (() => void) | undefined;
  const fake: DirectorySource & { reads: number } = {
    reads: 0,
    destinations() {
      fake.reads++;
      return new Promise((resolve, reject) => pending.push({ resolve, reject }));
    },
    destinationsFresh: options.fresh,
    onDestinationsChanged(listener) {
      changed = listener;
      return () => (changed = undefined);
    },
  };
  const settle = async (agents: AgentDestination[], index = pending.length - 1) => {
    pending[index]!.resolve(agents);
    await Promise.resolve();
    await Promise.resolve();
  };
  const fail = async (error: Error, index = pending.length - 1) => {
    pending[index]!.reject(error);
    await Promise.resolve();
    await Promise.resolve();
  };
  return { fake, settle, fail, signal: () => changed?.() };
}

it('composers that mount on one binding share its read', async () => {
  const { fake, settle } = source({ fresh: () => true });
  const store = new DirectoryStore(fake);
  const stop = [store.subscribe(() => {}), store.subscribe(() => {})];
  store.mounted();
  store.mounted();
  expect(fake.reads).toBe(1);
  expect(store.snapshot()).toEqual({ state: 'loading' });
  await settle([agent('alpha')]);
  store.mounted();
  expect(fake.reads).toBe(1);
  expect(store.snapshot()).toEqual({ state: 'ready', agents: [agent('alpha')] });
  for (const end of stop) end();
});

it('Retry reads once for every composer and shows loading until it lands', async () => {
  const { fake, settle } = source({ fresh: () => true });
  const store = new DirectoryStore(fake);
  store.mounted();
  await settle([agent('alpha')]);
  store.retry();
  expect(fake.reads).toBe(2);
  expect(store.snapshot()).toEqual({ state: 'loading' });
  await settle([agent('beta')]);
  expect(store.snapshot()).toEqual({ state: 'ready', agents: [agent('beta')] });
});

it('a stale read or a change signal reads once more and keeps the list meanwhile', async () => {
  let fresh = true;
  let now = 0;
  const { fake, settle, signal } = source({ fresh: () => fresh });
  const store = new DirectoryStore(fake, () => now);
  const stop = store.subscribe(() => {});
  store.mounted();
  await settle([agent('alpha')]);
  fresh = false;
  // Within the interval of the last attempt, a mount does not read again.
  store.mounted();
  expect(fake.reads).toBe(1);
  now = ACTIVITY_READ_INTERVAL_MS;
  store.mounted();
  expect(fake.reads).toBe(2);
  expect(store.snapshot()).toEqual({ state: 'ready', agents: [agent('alpha')] });
  await settle([agent('alpha'), agent('beta')]);
  fresh = true;
  signal();
  expect(fake.reads).toBe(3);
  await settle([agent('beta')]);
  expect(store.snapshot()).toEqual({ state: 'ready', agents: [agent('beta')] });
  stop();
  // With no composer left, the signal has no listener.
  signal();
  expect(fake.reads).toBe(3);
});

it('composers that mount during a stale refresh share it, and a failed refresh keeps the list', async () => {
  let now = 0;
  const { fake, settle, fail } = source({ fresh: () => false });
  const store = new DirectoryStore(fake, () => now);
  store.mounted();
  await settle([agent('alpha')]);
  now = ACTIVITY_READ_INTERVAL_MS;
  store.mounted();
  now += ACTIVITY_READ_INTERVAL_MS;
  store.mounted();
  store.mounted();
  expect(fake.reads).toBe(2);
  await fail(new Error('door closed'));
  expect(store.snapshot()).toEqual({ state: 'ready', agents: [agent('alpha')] });
});

it('a failed first read is read again at most once per interval', async () => {
  let now = 0;
  const { fake, fail } = source({ fresh: () => false });
  const store = new DirectoryStore(fake, () => now);
  store.mounted();
  await fail(new Error('door closed'));
  expect(store.snapshot()).toEqual({ state: 'failed' });
  store.mounted();
  now = ACTIVITY_READ_INTERVAL_MS - 1;
  store.mounted();
  expect(fake.reads).toBe(1);
  now = ACTIVITY_READ_INTERVAL_MS;
  store.mounted();
  store.mounted();
  expect(fake.reads).toBe(2);
  expect(store.snapshot()).toEqual({ state: 'loading' });
});

it('a read that lands after a newer one started is ignored', async () => {
  const { fake, settle } = source();
  const store = new DirectoryStore(fake);
  store.mounted();
  store.retry();
  await settle([agent('newer')], 1);
  await settle([agent('older')], 0);
  expect(store.snapshot()).toEqual({ state: 'ready', agents: [agent('newer')] });
});
