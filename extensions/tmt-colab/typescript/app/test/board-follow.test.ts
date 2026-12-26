import { expect, it, vi } from 'vite-plus/test';
import { afterBoth, drawBoard, followScene } from '../src/board/scene.js';
import { applyOps, changeOps, type Item, type Items } from '../src/board/record.js';
import type { BoardItem } from '../src/board/structure.js';

// The component itself draws only in a browser; what follows is the order and the sameness of what
// it is given.
vi.mock('@excalidraw/excalidraw', () => ({
  FONT_FAMILY: {},
  restoreElements: (elements: object[]) => elements,
  convertToExcalidrawElements: (elements: object[]) => elements,
}));
const box = (id: string, order: string, more: object = {}): BoardItem => ({
  id,
  kind: 'box',
  at: [0, 0, 100, 60],
  order,
  ...more,
});
const all = (...items: BoardItem[]) => new Map(items.map((item) => [item.id, item]));

it('draws anew only what somebody else changed, in its order', () => {
  const before = all(box('a', 'a1'), box('b', 'a2'), box('c', 'a3'));
  const drawn = drawBoard({ board: 1, items: [...before.values()] });
  const mine = { ...drawn[0]!, id: 'mine', index: 'a4' } as (typeof drawn)[number];
  const after = all(box('b', 'a2', { color: 'red' }), box('c', 'a3'), box('d', 'a2V'));
  const next = followScene([...drawn, mine], before, after);
  expect(next.map(({ id }) => id)).toEqual(['b', 'd', 'c', 'mine']);
  expect(next.find(({ id }) => id === 'c')).toBe(drawn.find(({ id }) => id === 'c'));
  expect(next.find(({ id }) => id === 'mine')).toBe(mine);
});

it('leaves alone what a person is writing just now', () => {
  const before = all(box('a', 'a1'));
  const drawn = drawBoard({ board: 1, items: [...before.values()] });
  const after = all(box('a', 'a1', { at: [500, 0, 100, 60] }));
  expect(followScene(drawn, before, after, new Set(['a']))[0]).toBe(drawn[0]);
});

it('puts two things of the same order one over the other alike in every tab', () => {
  const [mine, yours] = [box('x', 'a1'), box('y', 'a1')];
  const drawn = (items: BoardItem[]) => drawBoard({ board: 1, items });
  const ids = (list: readonly { id: string }[]) => list.map(({ id }) => id);
  const ann = followScene(drawn([mine]), all(mine), all(mine, yours));
  const bob = followScene(drawn([yours]), all(yours), all(yours, mine));
  expect(ids(ann)).toEqual(ids(bob));
  expect(ids(drawn([mine, yours]))).toEqual(ids(drawn([yours, mine])));
});

it('gives the written words and keeps what somebody else changed meanwhile, in both tabs', () => {
  const base = box('a', 'a1', { text: 'Login', color: 'blue', later: 1 }) as unknown as Item;
  const theirs = { ...base, color: 'red', at: [500, 0, 100, 60], thick: 40 } as Item;
  // The drawing does not know the field of a later version.
  const { later: _, ...known } = base;
  const mine = { ...known, text: 'Log in here' } as unknown as BoardItem;
  const board: Items = new Map([['a', theirs]]);
  const ops = changeOps(board, new Map([['a', afterBoth(mine, base, theirs) as unknown as Item]]));
  expect(ops).toEqual([{ id: 'a', set: { text: 'Log in here' } }]);
  expect(applyOps(board, ops).get('a')).toEqual({ ...theirs, text: 'Log in here' });
  // What the person took away stays away, and without a change the other's stands as it is.
  const { color: _color, ...plain } = known as Record<string, unknown>;
  expect(afterBoth(plain as unknown as BoardItem, base, theirs)).not.toHaveProperty('color');
  expect(afterBoth(known as unknown as BoardItem, base, theirs)).toEqual(theirs);
});
