import assert from 'node:assert/strict';
import { test } from 'vite-plus/test';
import { sharedAttempt } from '../src/shared-attempt.js';

function fixture() {
  const calls = { start: 0, adopted: [] as number[], abandoned: [] as number[] };
  let finish: ((value: number) => void) | undefined;
  let startSignal: AbortSignal | undefined;
  const join = sharedAttempt<number>({
    start: (signal) => {
      calls.start++;
      startSignal = signal;
      // Like a session open, it completes even if its signal is aborted meanwhile.
      return new Promise((resolve) => (finish = resolve));
    },
    adopt: (value) => calls.adopted.push(value),
    abandon: (value) => calls.abandoned.push(value),
  });
  return { calls, join, finish: (value: number) => finish!(value), signal: () => startSignal! };
}

test('callers with different signals share one attempt', async () => {
  const f = fixture();
  const first = f.join(new AbortController().signal);
  const second = f.join(new AbortController().signal);
  f.finish(7);
  assert.deepEqual(await Promise.all([first, second]), [7, 7]);
  assert.equal(f.calls.start, 1);
  assert.deepEqual(f.calls.adopted, [7]);
});

test('one caller leaving rejects only that caller', async () => {
  const f = fixture();
  const leaving = new AbortController();
  const left = f.join(leaving.signal);
  const staying = f.join(new AbortController().signal);
  leaving.abort(new Error('left'));
  await assert.rejects(left, /left/);
  assert.equal(f.signal().aborted, false);
  f.finish(8);
  assert.equal(await staying, 8);
  assert.deepEqual(f.calls.adopted, [8]);
});

test('an attempt every caller left is abandoned and its late result is released', async () => {
  const f = fixture();
  const a = new AbortController();
  const b = new AbortController();
  const first = f.join(a.signal);
  const second = f.join(b.signal);
  a.abort(new Error('a'));
  b.abort(new Error('b'));
  await assert.rejects(first, /a/);
  await assert.rejects(second, /b/);
  assert.equal(f.signal().aborted, true);
  // The session it opened anyway is ended, never adopted.
  f.finish(9);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.deepEqual(f.calls.adopted, []);
  assert.deepEqual(f.calls.abandoned, [9]);
  // The next caller starts a fresh attempt.
  const next = f.join(new AbortController().signal);
  assert.equal(f.calls.start, 2);
  f.finish(10);
  assert.equal(await next, 10);
});

test('a caller without a signal keeps the attempt alive', async () => {
  const f = fixture();
  const leaving = new AbortController();
  const left = f.join(leaving.signal);
  const kept = f.join();
  leaving.abort(new Error('left'));
  await assert.rejects(left, /left/);
  assert.equal(f.signal().aborted, false);
  f.finish(11);
  assert.equal(await kept, 11);
});
