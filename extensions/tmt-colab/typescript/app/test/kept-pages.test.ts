import { expect, it, vi } from 'vite-plus/test';
import { KeptPages, type KeptPage } from '../src/kept-pages.js';

const state = (bytes = 1, epoch = '1') => {
  const close = vi.fn();
  const left = vi.fn();
  const held = {
    state: { fold: { close }, objects: { epoch }, bytes },
    texts: { close: left },
  } as unknown as KeptPage;
  return { close, left, held };
};
const MIB = 1024 * 1024;

it('hands a page its state once and leaves closing it to the taker', () => {
  const kept = new KeptPages();
  const a = state();
  kept.keep('a', a.held);
  expect(kept.take('a')).toBe(a.held);
  expect(kept.take('a')).toBeUndefined();
  kept.close();
  expect(a.close).not.toHaveBeenCalled();
});

it('keeps the latest state of each page, however many small ones there are', () => {
  const kept = new KeptPages();
  const [first, again, ...others] = Array.from({ length: 12 }, () => state());
  kept.keep('a', first!.held);
  others.forEach(({ held }, at) => kept.keep(`other ${at}`, held));
  kept.keep('a', again!.held);
  expect(first!.close).toHaveBeenCalledOnce();
  for (const one of [again!, ...others]) expect(one.close).not.toHaveBeenCalled();
  kept.clear();
  for (const one of [again!, ...others]) {
    expect(one.close).toHaveBeenCalledOnce();
    expect(one.left).toHaveBeenCalledOnce();
  }
});

it('bounds the memory of all kept pages together, and lets go of the one left longest ago', () => {
  const kept = new KeptPages();
  const [a, b, c, huge] = [state(50 * MIB), state(50 * MIB), state(24 * MIB), state(200 * MIB)];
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

it('keeps nothing once the session has ended', () => {
  const kept = new KeptPages();
  const [a, late] = [state(), state()];
  kept.keep('a', a.held);
  kept.close();
  expect(a.close).toHaveBeenCalledOnce();
  kept.keep('b', late.held);
  expect(late.close).toHaveBeenCalledOnce();
  expect(kept.take('b')).toBeUndefined();
});

it('lets a return wait for a page that is still being left', async () => {
  const kept = new KeptPages();
  const a = state();
  const answer = Promise.withResolvers<void>();
  kept.leaving(
    'a',
    answer.promise.then(() => kept.keep('a', a.held)),
  );
  const taken = kept.left('a').then(() => kept.take('a'));
  await kept.left('b');
  answer.resolve();
  expect(await taken).toBe(a.held);
});
