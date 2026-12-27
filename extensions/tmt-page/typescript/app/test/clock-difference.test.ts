import { afterEach, expect, test, vi } from 'vite-plus/test';
import { clockDifference, clockRefused, watchClock } from '../src/clock-difference.js';
import { text } from '../src/strings.js';

const mount = new URL('http://127.0.0.1:4179/r/mount/x/colab/');
const answer = (headers: HeadersInit, status = 200) =>
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response('entry', { status, headers })),
  );
const measure = () => clockDifference(mount, new AbortController().signal);
afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

test('the difference is told from the time on an answer, whichever way it goes (#9382)', async () => {
  vi.useFakeTimers({ now: Date.UTC(2026, 11, 26, 12, 0, 0, 500), toFake: ['Date'] });
  answer({ Date: 'Sat, 26 Dec 2026 12:03:00 GMT' });
  expect(await measure()).toBe(-180_000);
  answer({ Date: 'Sat, 26 Dec 2026 11:57:00 GMT' });
  expect(await measure()).toBe(180_000);
});

test('no answer, or one without a time, says nothing about the clock (#9382)', async () => {
  answer({});
  expect(await measure()).toBeUndefined();
  answer({ Date: 'soon' });
  expect(await measure()).toBeUndefined();
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      throw new TypeError('Failed to fetch');
    }),
  );
  expect(await measure()).toBeUndefined();
});

test('a clock inside the limit is never the reason (#9382)', () => {
  for (const difference of [undefined, 0, 40_000, -58_000])
    expect(clockRefused(difference)).toBe(false);
  for (const difference of [61_000, -61_000]) expect(clockRefused(difference)).toBe(true);
});

test('the sentence names the difference in a unit a person reads (#9382)', () => {
  expect(text.clockBody(-180_000)).toContain('clock is 3 minutes behind the clock of the machine');
  expect(text.clockBody(75_000)).toContain('clock is 75 seconds ahead of the clock of the machine');
  expect(text.clockBody(-3 * 3_600_000)).toContain('3 hours behind');
  expect(text.clockBody(400 * 86_400_000)).toContain('400 days ahead');
});

test('a clock that is set is told of until somebody could check it (#9382)', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval', 'performance'] });
  vi.stubGlobal('window', globalThis);
  const answers = [false, true];
  const moved = vi.fn(async () => answers.shift()!);
  const stop = watchClock(moved);
  await vi.advanceTimersByTimeAsync(10_000);
  expect(moved).not.toHaveBeenCalled();
  vi.setSystemTime(Date.now() + 180_000);
  await vi.advanceTimersByTimeAsync(10_000);
  expect(moved).toHaveBeenCalledTimes(2);
  stop();
  vi.setSystemTime(Date.now() + 180_000);
  await vi.advanceTimersByTimeAsync(10_000);
  expect(moved).toHaveBeenCalledTimes(2);
});
