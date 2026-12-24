import { afterEach, expect, it, vi } from 'vite-plus/test';
import type { RetainedFold } from '../src/connection.js';
import { STATE_BYTES } from '../src/fold-protocol.js';
import { KeptPages } from '../src/kept-pages.js';

const state = (bytes = 1, epoch = '1') => {
  const close = vi.fn();
  return { close, held: { fold: { close }, objects: { epoch }, bytes } as unknown as RetainedFold };
};
afterEach(() => vi.useRealTimers());

it('hands a page its state once and leaves closing it to the taker', () => {
  const kept = new KeptPages();
  const a = state();
  kept.keep('a', a.held);
  expect(kept.take('a')).toBe(a.held);
  expect(kept.take('a')).toBeNull();
  kept.close();
  expect(a.close).not.toHaveBeenCalled();
});

it('keeps the three pages left last, and the latest state of each', () => {
  const kept = new KeptPages();
  const [first, again, b, c, d] = Array.from({ length: 5 }, () => state());
  kept.keep('a', first!.held);
  kept.keep('b', b!.held);
  kept.keep('a', again!.held);
  expect(first!.close).toHaveBeenCalledOnce();
  kept.keep('c', c!.held);
  kept.keep('d', d!.held);
  expect(b!.close).toHaveBeenCalledOnce();
  for (const one of [again, c, d]) expect(one!.close).not.toHaveBeenCalled();
  kept.clear();
  for (const one of [again, c, d]) expect(one!.close).toHaveBeenCalledOnce();
});

it('bounds the bytes of all kept pages together', () => {
  const kept = new KeptPages();
  const half = STATE_BYTES / 2;
  const [a, b, c, huge] = [state(half), state(half), state(1), state(STATE_BYTES + 1)];
  kept.keep('a', a.held);
  kept.keep('b', b.held);
  expect(a.close).not.toHaveBeenCalled();
  kept.keep('c', c.held);
  expect(a.close).toHaveBeenCalledOnce();
  expect(b.close).not.toHaveBeenCalled();
  kept.keep('huge', huge.held);
  for (const one of [b, c, huge]) expect(one.close).toHaveBeenCalledOnce();
});

it('drops a page the verified list no longer has, or has under a new key', () => {
  const kept = new KeptPages();
  const [same, gone, rekeyed] = [state(), state(), state()];
  kept.keep('same', same.held);
  kept.keep('gone', gone.held);
  kept.keep('rekeyed', rekeyed.held);
  kept.only([
    { pageId: 'same', epoch: '1' },
    { pageId: 'rekeyed', epoch: '2' },
  ]);
  expect(gone.close).toHaveBeenCalledOnce();
  expect(rekeyed.close).toHaveBeenCalledOnce();
  expect(kept.take('same')).toBe(same.held);
});

it('lets a page go after five minutes, and keeps nothing once the session has ended', () => {
  vi.useFakeTimers();
  const kept = new KeptPages();
  const a = state();
  const late = state();
  kept.keep('a', a.held);
  vi.advanceTimersByTime(5 * 60_000 - 1);
  expect(a.close).not.toHaveBeenCalled();
  vi.advanceTimersByTime(1);
  expect(a.close).toHaveBeenCalledOnce();
  expect(kept.take('a')).toBeNull();
  kept.close();
  kept.keep('b', late.held);
  expect(late.close).toHaveBeenCalledOnce();
  expect(kept.take('b')).toBeNull();
});
