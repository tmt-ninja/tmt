// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import { endTypingPause, MOST_MS, PAUSE_MS, typingPause } from '../src/typing-pause.js';

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] });
  endTypingPause();
});
afterEach(() => vi.useRealTimers());

const type = () => document.body.dispatchEvent(new Event('input', { bubbles: true }));
const watch = () => {
  const shown = vi.fn();
  void typingPause()?.then(shown);
  return shown;
};

it('does not wait while nobody types', async () => {
  expect(typingPause()).toBeUndefined();
  type();
  await vi.advanceTimersByTimeAsync(PAUSE_MS);
  expect(typingPause()).toBeUndefined();
});

it('waits for a pause in the typing', async () => {
  type();
  const shown = watch();
  await vi.advanceTimersByTimeAsync(PAUSE_MS - 100);
  type();
  await vi.advanceTimersByTimeAsync(PAUSE_MS - 1);
  expect(shown).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(1);
  expect(shown).toHaveBeenCalledOnce();
});

it('shows the changes to someone who types on and on', async () => {
  type();
  const shown = watch();
  for (let at = 0; at < MOST_MS; at += 100) {
    expect(shown).not.toHaveBeenCalled();
    type();
    await vi.advanceTimersByTimeAsync(100);
  }
  expect(shown).toHaveBeenCalledOnce();
});

it.each([
  ['Enter ends the wait', { key: 'Enter' }, 1],
  ['a letter does not', { key: 'a' }, 0],
  ['nor does Enter that ends a composition', { key: 'Enter', isComposing: true }, 0],
])('%s', async (_, init, times) => {
  type();
  const shown = watch();
  document.body.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, ...init }));
  await vi.advanceTimersByTimeAsync(0);
  expect(shown).toHaveBeenCalledTimes(times);
});

it('a click ends the wait', async () => {
  type();
  const shown = watch();
  document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }));
  await vi.advanceTimersByTimeAsync(0);
  expect(shown).toHaveBeenCalledOnce();
});
