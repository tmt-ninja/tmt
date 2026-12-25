import { expect, it, vi } from 'vite-plus/test';
import { KeptPages, type KeptPage } from '../src/kept-pages.js';

const state = (bytes = 1, epoch = '1') => {
  const close = vi.fn();
  const left = vi.fn();
  const held = {
    state: { fold: { close }, objects: { epoch }, bytes },
    texts: { close: left },
    last: { diagrams: new Map() },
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
  // 600 blocks of long text are 1.25 MiB of updates and were measured at 40 MiB: two fit.
  const [a, b, c, huge] = [state(1.25 * MIB), state(1.25 * MIB), state(1.25 * MIB), state(5 * MIB)];
  kept.keep('a', a.held);
  kept.keep('b', b.held);
  expect(a.close).not.toHaveBeenCalled();
  kept.keep('c', c.held);
  expect(a.close).toHaveBeenCalledOnce();
  expect(a.left).toHaveBeenCalledOnce();
  expect(b.close).not.toHaveBeenCalled();
  kept.keep('huge', huge.held);
  for (const one of [b, c, huge]) expect(one.close).toHaveBeenCalledOnce();
});

it('counts the decoder of each page, so many small pages are bounded too', () => {
  const kept = new KeptPages();
  const pages = Array.from({ length: 26 }, () => state());
  pages.forEach(({ held }, at) => kept.keep(`${at}`, held));
  expect(pages[0]!.close).toHaveBeenCalledOnce();
  for (const one of pages.slice(1)) expect(one.close).not.toHaveBeenCalled();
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

it('releases a page that was still being left when all were cleared, once it is stored', async () => {
  const kept = new KeptPages();
  const [a, next] = [state(), state()];
  const answer = Promise.withResolvers<KeptPage>();
  kept.leaving('a', answer.promise);
  kept.clear();
  const left = kept.left('a');
  expect(a.close).not.toHaveBeenCalled();
  answer.resolve(a.held);
  await left;
  expect(kept.take('a')).toBeUndefined();
  expect(a.close).toHaveBeenCalledOnce();
  expect(a.left).toHaveBeenCalledOnce();
  kept.leaving('a', Promise.resolve(next.held));
  await kept.left('a');
  expect(kept.take('a')).toBe(next.held);
});

it('lets a return wait for a page that is still being left, and give up waiting', async () => {
  const kept = new KeptPages();
  const a = state();
  const answer = Promise.withResolvers<KeptPage>();
  kept.leaving('a', answer.promise);
  await kept.left('b');
  const gone = new AbortController();
  const given = kept.left('a', gone.signal);
  gone.abort();
  await given;
  const taken = kept.left('a').then(() => kept.take('a'));
  answer.resolve(a.held);
  expect(await taken).toBe(a.held);
});

it.each(['first', 'second'] as const)(
  'keeps the state of the later of two leaves when the %s is done first',
  async (order) => {
    const kept = new KeptPages();
    const [early, late] = [state(), state()];
    const answers = [Promise.withResolvers<KeptPage>(), Promise.withResolvers<KeptPage>()];
    for (const { promise } of answers) kept.leaving('a', promise);
    const left = kept.left('a');
    const finish = [() => answers[0]!.resolve(early.held), () => answers[1]!.resolve(late.held)];
    if (order === 'second') finish.reverse();
    for (const one of finish) {
      one();
      await new Promise((resolve) => setTimeout(resolve));
    }
    await left;
    expect(kept.take('a')).toBe(late.held);
    expect(late.close).not.toHaveBeenCalled();
    expect(early.close).toHaveBeenCalledOnce();
    expect(early.left).toHaveBeenCalledOnce();
  },
);

it('a leave that is kept at once counts before one still on its way', async () => {
  const kept = new KeptPages();
  const [early, late] = [state(), state()];
  const answer = Promise.withResolvers<KeptPage>();
  kept.leaving('a', answer.promise);
  kept.keep('a', late.held);
  answer.resolve(early.held);
  await vi.waitFor(() => expect(early.close).toHaveBeenCalledOnce());
  expect(kept.take('a')).toBe(late.held);
});
