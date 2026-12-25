import { describe, expect, it } from 'vite-plus/test';
import { anchorNow, nearBlocks, type BlockPlaces } from '../src/block-places.js';

const order = ['a', 'b', 'c', 'd', 'e'];
const places = (id: string, top: number): BlockPlaces => ({
  order,
  sizes: new Map(order.map((id) => [id, [100, 80] as const])),
  anchor: { id, top },
});
const without =
  (...gone: string[]) =>
  (id: string) =>
    order.includes(id) && !gone.includes(id);

describe('the block a return holds on to (#9038)', () => {
  it('is the one that stood at the top of the window, at the same offset', () => {
    expect(anchorNow(places('c', -30), without('a', 'b'))).toEqual({ id: 'c', top: -30 });
  });
  it('is the next one when that one is gone, in its place', () => {
    expect(anchorNow(places('c', -30), without('c'))).toEqual({ id: 'd', top: 0 });
    expect(anchorNow(places('c', 12), without('c', 'd'))).toEqual({ id: 'e', top: 12 });
  });
  it('is the one before it when nothing after it is left', () => {
    expect(anchorNow(places('d', 40), without('d', 'e'))).toEqual({ id: 'c', top: -60 });
  });
  it('is none on a page that lost them all', () => {
    expect(anchorNow(places('c', 0), () => false)).toBeUndefined();
  });
});

it('the blocks near the window are counted from the anchor both ways', () => {
  const ids = Array.from({ length: 50 }, (_, n) => `${n}`);
  const near = nearBlocks(ids, () => 100, 20, -50, 400);
  // 200 above the window and 600 from its top down.
  expect([...near].map(Number).sort((a, b) => a - b)).toEqual([18, 19, 20, 21, 22, 23, 24, 25, 26]);
  expect(nearBlocks(ids, () => 100, 0, 0, 400).size).toBe(6);
});
