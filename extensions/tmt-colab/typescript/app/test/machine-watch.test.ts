// @vitest-environment jsdom
import { afterEach, beforeEach, expect, test, vi } from 'vite-plus/test';
import { WATCH_ANSWER_MS, WATCH_EVERY_MS, watchMachine } from '../src/machine-watch.js';
import { setSuspended } from '../src/page-visibility.js';

beforeEach(() => void vi.useFakeTimers());
afterEach(() => {
  setSuspended(false);
  vi.restoreAllMocks();
  vi.useRealTimers();
});

/** A machine that never answers; the request ends as a fetch does when its signal aborts. */
const silent = (signal: AbortSignal) =>
  new Promise<never>((_, reject) => {
    signal.addEventListener('abort', () => reject(signal.reason as Error));
    setTimeout(() => reject(new Error('timed out')), WATCH_ANSWER_MS);
  });

test('a machine that gives no answer in time is lost, and any answer is enough', async () => {
  const lost = vi.fn();
  let ask: (signal: AbortSignal) => Promise<unknown> = () => Promise.resolve({ status: 404 });
  const stop = watchMachine((signal) => ask(signal), lost);
  await vi.advanceTimersByTimeAsync(WATCH_EVERY_MS * 3);
  expect(lost).not.toHaveBeenCalled();
  ask = silent;
  await vi.advanceTimersByTimeAsync(WATCH_EVERY_MS + WATCH_ANSWER_MS);
  expect(lost).toHaveBeenCalledOnce();
  stop();
});

test('it asks at once when the network changes or the page comes back, never out of sight', async () => {
  const ask = vi.fn(() => Promise.resolve());
  const stop = watchMachine(ask, vi.fn());
  window.dispatchEvent(new Event('offline'));
  await vi.advanceTimersByTimeAsync(0);
  expect(ask).toHaveBeenCalledTimes(1);
  setSuspended(true);
  await vi.advanceTimersByTimeAsync(WATCH_EVERY_MS * 4);
  expect(ask).toHaveBeenCalledTimes(1);
  setSuspended(false);
  await vi.advanceTimersByTimeAsync(0);
  expect(ask).toHaveBeenCalledTimes(2);
  stop();
});

test('a watch that ended asks no more and reports no loss', async () => {
  const lost = vi.fn();
  const ask = vi.fn(silent);
  const stop = watchMachine(ask, lost);
  await vi.advanceTimersByTimeAsync(WATCH_EVERY_MS);
  stop();
  await vi.advanceTimersByTimeAsync(WATCH_EVERY_MS * 4);
  expect(ask).toHaveBeenCalledOnce();
  expect(lost).not.toHaveBeenCalled();
});

/** The document leaves the sight or comes back. */
function sight(state: 'hidden' | 'visible') {
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue(state);
  document.dispatchEvent(new Event('visibilitychange'));
}

test('every tab follows the pairing when it comes back', async () => {
  let answer = () => {};
  const cover = vi.fn();
  const lost = vi.fn();
  const stop = watchMachine(
    (signal) =>
      new Promise<void>((resolve, reject) => {
        answer = resolve;
        signal.addEventListener('abort', () => reject(signal.reason as Error));
      }),
    lost,
    cover,
  );
  await vi.advanceTimersByTimeAsync(WATCH_EVERY_MS);
  const before = answer;
  sight('hidden');
  expect(cover).toHaveBeenLastCalledWith(true);
  // What was asked before says nothing about now.
  before();
  await vi.advanceTimersByTimeAsync(0);
  sight('visible');
  await vi.advanceTimersByTimeAsync(0);
  expect(cover).toHaveBeenLastCalledWith(true);
  answer();
  await vi.advanceTimersByTimeAsync(0);
  expect(cover).toHaveBeenLastCalledWith(false);
  expect(lost).not.toHaveBeenCalled();
  stop();
});

test('every tab follows the pairing, and without an answer it reconnects', async () => {
  const order: string[] = [];
  const stop = watchMachine(
    () => Promise.reject(new Error('offline')),
    () => order.push('lost'),
    (covered) => order.push(covered ? 'covered' : 'shown'),
  );
  sight('hidden');
  sight('visible');
  await vi.advanceTimersByTimeAsync(0);
  expect(order).toEqual(['covered', 'covered', 'lost', 'shown']);
  stop();
});

test('every tab follows the pairing on its own route alone', async () => {
  const cover = vi.fn();
  const stop = watchMachine(() => Promise.resolve(), vi.fn(), cover);
  setSuspended(true);
  expect(cover).toHaveBeenLastCalledWith(false);
  sight('hidden');
  sight('visible');
  expect(cover).toHaveBeenLastCalledWith(false);
  setSuspended(false);
  expect(cover).toHaveBeenLastCalledWith(true);
  await vi.advanceTimersByTimeAsync(0);
  expect(cover).toHaveBeenLastCalledWith(false);
  stop();
});
