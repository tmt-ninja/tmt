// @vitest-environment jsdom
import { afterEach, beforeEach, expect, test, vi } from 'vite-plus/test';
import { WATCH_ANSWER_MS, WATCH_EVERY_MS, watchMachine } from '../src/machine-watch.js';
import { setSuspended } from '../src/page-visibility.js';

beforeEach(() => void vi.useFakeTimers());
afterEach(() => {
  setSuspended(false);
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
