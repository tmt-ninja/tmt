import { expect, it } from 'vite-plus/test';
import { advance, HOLD_MS, TRAIL_MS, type Visit } from '../src/block-lock-visits.js';

const holder = { id: 'a', name: 'gui-claude' };
const lock = (...blocks: string[]) => [{ id: 'lock', holder, blocks }];
const none: ReadonlyMap<string, Visit> = new Map();

it('holds a released frame for a moment', () => {
  const start = advance(none, lock('a', 'b'), 0);
  expect(start).toMatchObject({ left: [], next: undefined });
  const released = advance(start.visits, [], 100);
  expect(released).toMatchObject({ left: [], next: 100 + HOLD_MS });
  expect([...released.visits.get('a')!.blocks.keys()]).toEqual(['a', 'b']);
  const ended = advance(released.visits, [], 100 + HOLD_MS);
  expect(ended.visits.size).toBe(0);
  expect(ended.left).toEqual([{ holder, blocks: ['a', 'b'] }]);
});

it('joins quick changes into one visit that ends as one', () => {
  let step = advance(none, lock('a'), 0);
  step = advance(step.visits, [], 100);
  step = advance(step.visits, lock('b'), 500);
  expect([...step.visits.get('a')!.blocks.keys()]).toEqual(['a', 'b']);
  step = advance(step.visits, [], 900);
  // The first block waits for the last one.
  expect(advance(step.visits, [], 100 + HOLD_MS).left).toEqual([]);
  expect(advance(step.visits, [], 900 + HOLD_MS).left).toEqual([{ holder, blocks: ['a', 'b'] }]);
});

it('lets old blocks go while the agent holds another', () => {
  let step = advance(none, lock('a'), 0);
  step = advance(step.visits, lock('b'), 10);
  expect(step.next).toBe(10 + TRAIL_MS);
  step = advance(step.visits, lock('b'), 10 + TRAIL_MS);
  expect([...step.visits.get('a')!.blocks.keys()]).toEqual(['b']);
  expect(step.left).toEqual([{ holder, blocks: ['a'] }]);
});
