import { expect, it, vi } from 'vite-plus/test';
import { HomeTitleHints } from '../src/home-titles.js';
import type { TitleReadBudget } from '../src/transport.js';

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

it('reads visible missing rows one at a time and publishes their verified titles', async () => {
  const first = deferred<string>(),
    second = deferred<string>();
  const read = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
  const publish = vi.fn(),
    queue = new HomeTitleHints(read, publish);
  queue.enqueue('first', () => true);
  queue.enqueue('second', () => true);
  expect(read).toHaveBeenCalledTimes(1);
  first.resolve('First title');
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(2));
  expect(publish).toHaveBeenCalledExactlyOnceWith('first', 'First title');
  second.resolve('Second title');
  await vi.waitFor(() => expect(publish).toHaveBeenCalledTimes(2));
  await queue.close();
});

it('rechecks delayed visibility, deduplicates rows and never retries a failed row in the generation', async () => {
  const gate = deferred<string>();
  const read = vi.fn().mockReturnValueOnce(gate.promise).mockRejectedValue(new Error('Unreadable'));
  const queue = new HomeTitleHints(read, vi.fn());
  let visible = true;
  queue.enqueue('first', () => true);
  queue.enqueue('scrolled-away', () => visible);
  queue.enqueue('failed', () => true);
  queue.enqueue('failed', () => true);
  visible = false;
  gate.resolve('First');
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(2));
  expect(read.mock.calls.map(([id]) => id)).toEqual(['first', 'failed']);
  queue.enqueue('failed', () => true);
  await queue.close();
  expect(read).toHaveBeenCalledTimes(2);
});

it('caps a Home generation at 24 attempted pages even when every read fails', async () => {
  const read = vi.fn(async () => {
    throw new Error('No title');
  });
  const queue = new HomeTitleHints(read, vi.fn());
  for (let id = 0; id < 34; id++) queue.enqueue(`${id}`, () => true);
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(24));
  await queue.close();
  expect(read).toHaveBeenCalledTimes(24);
});

it('shares the byte budget across failures and admits no further page when it is exhausted', async () => {
  const read = vi.fn(async (_id: string, budget: TitleReadBudget) => {
    expect(budget.remainingBytes).toBe(16 * 1024 * 1024);
    budget.remainingBytes = 0;
    throw new Error('Limit reached');
  });
  const queue = new HomeTitleHints(read, vi.fn());
  queue.enqueue('large', () => true);
  queue.enqueue('next', () => true);
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(1));
  await queue.close();
  expect(read).toHaveBeenCalledTimes(1);
});

it('cancels and joins the in-flight read without late publication or a successor', async () => {
  const gate = deferred<string>(),
    publish = vi.fn();
  const read = vi.fn((_id: string, _budget: TitleReadBudget, signal: AbortSignal) => {
    expect(signal.aborted).toBe(false);
    return gate.promise;
  });
  const queue = new HomeTitleHints(read, publish);
  queue.enqueue('first', () => true);
  queue.enqueue('next', () => true);
  let joined = false;
  const closing = queue.close().then(() => {
    joined = true;
  });
  expect(read.mock.calls[0][2].aborted).toBe(true);
  await Promise.resolve();
  expect(joined).toBe(false);
  gate.resolve('Late title');
  await closing;
  expect(publish).not.toHaveBeenCalled();
  expect(read).toHaveBeenCalledTimes(1);
  queue.enqueue('after-close', () => true);
  expect(read).toHaveBeenCalledTimes(1);
});

it('starts a row added while an empty drain is settling', async () => {
  const read = vi.fn(async () => 'Title'),
    publish = vi.fn();
  const queue = new HomeTitleHints(read, publish);
  queue.enqueue('hidden', () => false);
  queue.enqueue('visible', () => true);
  await vi.waitFor(() => expect(publish).toHaveBeenCalledExactlyOnceWith('visible', 'Title'));
  await queue.close();
});

it('lets a newer list ask only for titles that were not read (#9407)', async () => {
  const gate = deferred<string>();
  const read = vi.fn((id: string) =>
    id === 'slow' ? gate.promise : Promise.resolve(id === 'none' ? undefined : `Title ${id}`),
  );
  const publish = vi.fn();
  const known = new Set<string>();
  const first = new HomeTitleHints(read, publish, known);
  for (const id of ['read', 'none', 'slow', 'waiting']) first.enqueue(id, () => true);
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(3));
  // The list is read again while a title is on its way.
  const ended = first.retire();
  const next = new HomeTitleHints(read, publish, known);
  for (const id of ['read', 'none', 'slow', 'waiting']) next.enqueue(id, () => true);
  await vi.waitFor(() => expect(publish).toHaveBeenCalledWith('waiting', 'Title waiting'));
  gate.resolve('Title slow');
  await ended;
  await next.close();
  expect(read.mock.calls.map(([id]) => id)).toEqual(['read', 'none', 'slow', 'none', 'waiting']);
  expect(publish.mock.calls.map(([id]) => id)).toEqual(['read', 'waiting', 'slow']);
});
