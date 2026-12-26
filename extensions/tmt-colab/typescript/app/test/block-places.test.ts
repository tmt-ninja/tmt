import { describe, expect, it } from 'vite-plus/test';
import {
  anchorNow,
  guessStep,
  measuredShare,
  nearBlocks,
  type BlockPlaces,
} from '../src/block-places.js';
import type { BlockRecord } from '../src/block-model.js';
import type { BlockTree } from '../src/block-tree.js';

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

it('the room of a block that nobody drew yet follows its kind and the column', () => {
  const block = (type: string, text = '', id = type) =>
    ({ id, type, parent: '', pos: '', props: {}, text, deleted: false }) as unknown as BlockRecord;
  const tree = {
    children: (id: string) => (id === 'card' ? [block('paragraph', 'In it')] : []),
  } as unknown as BlockTree;
  const step = (record: BlockRecord, column = 720) => guessStep(tree, record, column);
  expect(step(block('paragraph', 'x'.repeat(300)), 350)).toBeGreaterThan(
    step(block('paragraph', 'x'.repeat(300))),
  );
  expect(step(block('paragraph', '\u4e00'.repeat(200)))).toBe(
    step(block('paragraph', 'x'.repeat(400))),
  );
  expect(step(block('card'))).toBeGreaterThan(step(block('paragraph', 'In it')));
});

it('blocks already measured tell the room of the others, by kind, and rather too little', () => {
  const share = measuredShare([
    { type: 'paragraph', guessed: 100, real: 50 },
    { type: 'paragraph', guessed: 100, real: 70 },
    { type: 'heading', guessed: 50, real: 100 },
  ]);
  expect(share('paragraph')).toBeCloseTo(0.6 * 0.97);
  expect(share('heading')).toBeCloseTo(2 * 0.97);
  expect(share('image')).toBeCloseTo(0.88 * 0.97);
  expect(measuredShare([])('paragraph')).toBe(1);
});
