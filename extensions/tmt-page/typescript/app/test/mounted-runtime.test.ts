// @vitest-environment jsdom
import { beforeEach, expect, onTestFinished, test, vi } from 'vite-plus/test';
import { startMounted } from '../src/mounted-runtime.js';

const colab = vi.hoisted(() => ({
  answers: true,
  opens: 0,
  error: undefined as Error | undefined,
}));
vi.mock('../src/mount-probe.js', () => ({ mountAnswers: async () => colab.answers }));
vi.mock('../src/bootstrap.js', () => ({
  mountUrl: () => new URL('http://localhost/r/abcdefghijklmnop/x/colab/'),
}));
vi.mock('../src/app-build.js', () => ({ buildWatch: { check: vi.fn() } }));
vi.mock('../src/router.js', () => ({
  createAppRouter: () => ({ history: { destroy: vi.fn() } }),
}));
vi.mock('../src/mounted.js', () => ({
  sharedMountedTransport: vi.fn(),
  async mountedTransport() {
    colab.opens++;
    if (colab.error) throw colab.error;
    return { close: vi.fn() };
  },
}));

beforeEach(() => {
  Object.assign(colab, { answers: true, opens: 0, error: undefined });
  vi.useFakeTimers();
  onTestFinished(() => void vi.useRealTimers());
});
function start(error: Error) {
  colab.error = error;
  const runtime = startMounted();
  onTestFinished(runtime.close);
  return runtime;
}

test('an app whose own code fails stops waiting while Colab answers (#9434)', async () => {
  const runtime = start(new TypeError('undefined is not a function'));
  await vi.advanceTimersByTimeAsync(0);
  expect(runtime.snapshot()).toMatchObject({ state: 'failed', waiting: true });
  await vi.advanceTimersByTimeAsync(600_000);
  expect(colab.opens).toBe(5);
  expect(runtime.snapshot()).toMatchObject({ state: 'failed', stays: true });
  expect(runtime.snapshot()).not.toHaveProperty('waiting');
});

test('an app opens by itself after long stops, however many (#9434)', async () => {
  colab.answers = false;
  const runtime = start(new TypeError('Failed to fetch'));
  for (let stop = 1; stop <= 8; stop++) {
    await vi.advanceTimersByTimeAsync(600_000);
    expect(runtime.snapshot()).toMatchObject({ state: 'failed', waiting: true });
    const opens = colab.opens;
    colab.answers = true;
    await vi.advanceTimersByTimeAsync(30_000);
    expect(colab.opens).toBeGreaterThan(opens);
    colab.answers = false;
  }
  colab.error = undefined;
  colab.answers = true;
  await vi.advanceTimersByTimeAsync(30_000);
  expect(runtime.snapshot().state).toBe('ready');
});

test('a refusal that passes is waited out while Colab answers (#9434)', async () => {
  const runtime = start(new Error('REMOTE_RATE_LIMITED'));
  await vi.advanceTimersByTimeAsync(600_000);
  expect(colab.opens).toBeGreaterThan(10);
  expect(runtime.snapshot()).toMatchObject({ state: 'failed', waiting: true });
});
