import { expect, it } from 'vite-plus/test';
import { focusOf, holdOf } from '../src/board/hold.js';
import {
  applyEdit,
  arrowBetween,
  countAreas,
  keepBoard,
  packLine,
  unpackLine,
  parseBoard,
  placeItems,
  readBoard,
  boardAreas,
  partOf,
  readMark,
  tidyItems,
  type Drawn,
  type Place,
} from '../src/board/structure.js';

const box = (id: string, at: Place, more: Partial<Drawn> = {}): Drawn => ({
  id,
  type: 'rectangle',
  x: at[0],
  y: at[1],
  width: at[2],
  height: at[3],
  ...more,
});
const ring = (x: number, y: number, rx: number, ry: number) =>
  Array.from({ length: 33 }, (_, at): readonly [number, number] => {
    const turn = (at / 32) * Math.PI * 1.95;
    return [x + rx * Math.cos(turn), y + ry * Math.sin(turn)];
  });

it('reads things, their words, and what an arrow joins', () => {
  const board = readBoard(
    [
      box('a', [0, 0, 100, 60]),
      box('a:t', [10, 10, 50, 20], { type: 'text', text: 'Page', containerId: 'a' }),
      box('b', [300, 0, 100, 60], { type: 'ellipse', strokeColor: '#b33a2a' }),
      box('c', [100, 30, 200, 0], {
        type: 'arrow',
        startBinding: { elementId: 'a' },
        endBinding: { elementId: 'b' },
      }),
      box('c:t', [180, 20, 50, 20], { type: 'text', text: 'put in?', containerId: 'c' }),
      box('d', [100, 200, 80, 0], { type: 'arrow', startBinding: { elementId: 'gone' } }),
      box('p', [0, 300, 200, 100], { type: 'image', fileId: 'f1' }),
      box('x', [0, 0, 9, 9], { isDeleted: true }),
    ],
    () => 'shot.png',
  );
  expect(board.items).toEqual([
    { id: 'a', kind: 'box', text: 'Page', at: [0, 0, 100, 60] },
    { id: 'b', kind: 'box', shape: 'ellipse', color: 'red', at: [300, 0, 100, 60] },
    { id: 'c', kind: 'arrow', from: 'a', to: 'b', text: 'put in?', at: [100, 30, 200, 0] },
    { id: 'd', kind: 'arrow', at: [100, 200, 80, 0] },
    { id: 'p', kind: 'picture', file: 'f1', name: 'shot.png', at: [0, 300, 200, 100] },
  ]);
});

it('says what a pen mark means only where the drawing is clear', () => {
  const items = [
    { id: 'a', at: [100, 100, 100, 60] as Place },
    { id: 'b', at: [400, 100, 100, 60] as Place },
  ];
  expect(readMark(ring(150, 130, 90, 60), items)).toEqual({ around: ['a'] });
  // It cuts the item in half.
  expect(readMark(ring(210, 130, 60, 60), items)).toEqual({});
  const line = (from: readonly [number, number], to: readonly [number, number]) =>
    Array.from({ length: 21 }, (_, at): readonly [number, number] => [
      from[0] + ((to[0] - from[0]) * at) / 20,
      from[1] + ((to[1] - from[1]) * at) / 20,
    ]);
  expect(readMark(line([90, 95], [210, 165]), items)).toEqual({ over: ['a'] });
  expect(readMark(line([250, 300], [180, 180]), items)).toEqual({ near: 'a' });
  // Between the two: it names neither.
  expect(readMark(line([210, 130], [390, 130]), items)).toEqual({});
});

it('places what has no place in the direction of the arrows, beside the rest', () => {
  const at = Object.fromEntries(
    placeItems([
      { id: 'old', kind: 'box', at: [40, 40, 200, 100] },
      { id: 'a', kind: 'box', text: '一般頁面' },
      { id: 'b', kind: 'box' },
      { id: 'c', kind: 'box' },
      { id: 'ab', kind: 'arrow', from: 'a', to: 'b' },
      { id: 'bc', kind: 'arrow', from: 'b', to: 'c' },
      { id: 'ca', kind: 'arrow', from: 'c', to: 'a' },
    ]).map((item) => [item.id, item.at]),
  );
  expect(at.old).toEqual([40, 40, 200, 100]);
  for (const id of ['a', 'b', 'c']) expect(at[id]![0]).toBeGreaterThan(240);
  expect(new Set(['a', 'b', 'c'].map((id) => at[id]![0])).size).toBe(3);
  expect(arrowBetween([0, 0, 100, 60], [300, 0, 100, 60])).toEqual([
    [106, 30],
    [294, 30],
  ]);
});

it('changes items by their id, keeps an unknown kind, and refuses what it cannot read', () => {
  const board = parseBoard({
    board: 1,
    items: [
      { id: 'a', kind: 'box', text: 'A', at: [1, 2, 3, 4] },
      { id: 'b', kind: 'page', work: 'W-9' },
      { id: 'c', kind: 'arrow', from: 'a', to: 'b' },
    ],
  });
  const next = applyEdit(board, { change: [{ id: 'a', text: 'New' }], remove: ['b'] });
  expect(next.items).toEqual([
    { id: 'a', kind: 'box', text: 'New', at: [1, 2, 3, 4] },
    { id: 'c', kind: 'arrow', from: 'a' },
  ]);
  expect(board.items[1]).toEqual({ id: 'b', kind: 'page', work: 'W-9' });
  expect(() => applyEdit(board, { remove: ['z'] })).toThrow('"z" is not on the board.');
  expect(() => parseBoard({ board: 1, items: [{ id: 'x', kind: 'arrow', to: 'y' }] })).toThrow(
    'goes to "y"',
  );
});

it('goes below what is there once that is wide', () => {
  const [, under] = placeItems([
    { id: 'wide', kind: 'box', at: [0, 0, 1200, 100] },
    { id: 'new', kind: 'box', text: 'New' },
  ]);
  expect(under!.at!.slice(0, 2)).toEqual([0, 180]);
});

it('finds areas by the empty room between them, and tidies only what no mark is about', () => {
  const at = (id: string, x: number, y: number, more = {}) => ({
    id,
    kind: 'box',
    text: id,
    at: [x, y, 100, 60],
    ...more,
  });
  expect(boardAreas([at('b', 160, 0), at('a', 0, 20), at('far', 700, 0)])).toEqual([
    { name: 'b', at: [0, 0, 260, 80] },
    { name: 'far', at: [700, 0, 100, 60] },
  ]);
  const arrow = (from: string, to: string) => ({ id: from + to, kind: 'arrow', from, to });
  const tidy = tidyItems([
    at('a', 30, 50),
    at('b', 90, 300),
    at('c', 10, 700),
    arrow('a', 'b'),
    arrow('b', 'c'),
    { id: 'm', kind: 'mark', around: ['c'], at: [0, 690, 140, 90] },
  ]);
  expect(tidy.map(({ id, at }) => [id, at])).toEqual([
    ['a', [30, 50, 100, 60]],
    ['b', [220, 50, 100, 60]],
  ]);
});

it('counts the areas of a drawing as an agent reads them', () => {
  const near = [
    box('a', [0, 0, 100, 60]),
    // Words longer than their box belong to it and reach no other area.
    box('a:t', [10, 10, 900, 20], { type: 'text', text: 'Page', containerId: 'a' }),
    box('pen', [0, 0, 0, 0], { type: 'freedraw', points: ring(60, 200, 50, 40) }),
  ];
  // Drawn from right to left: it begins at its right end and closes the strip in between.
  const bridge = box('to', [900, 30, 800, 0], {
    type: 'arrow',
    points: [
      [0, 0],
      [-800, 0],
    ],
  });
  const far = box('b', [900, 0, 100, 60]);
  const gone = box('old', [3000, 0, 100, 60], { isDeleted: true });
  const kept = box('later', [2000, 0, 100, 60], {
    type: 'text',
    customData: { item: { id: 'later', kind: 'table', at: [0, 0, 9, 9] } },
  });
  for (const [drawn, count] of [
    [[], 0],
    [near, 1],
    [[...near, far, gone], 2],
    [[...near, far, bridge], 1],
    [[...near, far, bridge, kept], 2],
  ] as const) {
    expect(countAreas(drawn)).toBe(count);
    expect(boardAreas(readBoard(drawn).items)).toHaveLength(count);
  }
});

it('keeps a line as steps that move with its place', () => {
  const points = [
    [10, 40],
    [30.5, 20],
    [12, 21],
  ] as const;
  const line = packLine(points, [10, 20]);
  expect(line).toEqual([0, 40, 41, -40, -37, 2]);
  expect(unpackLine(line, [10, 20])).toEqual(points);
  expect(unpackLine(line, [110, 20])[0]).toEqual([110, 40]);
});

it('keeps the direction of a loose arrow, and leaves out what the drawing gives', () => {
  const { items } = keepBoard([
    box('a', [0, 0, 100, 60]),
    box('b', [300, 0, 100, 60], { roughness: 1, angle: Math.PI / 2, index: 'a1' }),
    box('up', [200, 200, 80, 40], {
      type: 'arrow',
      points: [
        [0, 0],
        [-80, -40],
      ],
    }),
    box('ab', [106, 30, 188, 0], {
      type: 'line',
      points: [
        [0, 0],
        [188, 0],
      ],
      startBinding: { elementId: 'a', focus: 0 },
      endBinding: { elementId: 'b', focus: 0 },
    }),
  ]);
  expect(items).toEqual([
    { id: 'a', kind: 'box', at: [0, 0, 100, 60] },
    { id: 'b', kind: 'box', hand: true, angle: 90, order: 'a1', at: [300, 0, 100, 60] },
    { id: 'up', kind: 'arrow', line: [160, 80, -160, -80], at: [120, 160, 80, 40] },
    { id: 'ab', kind: 'line', from: 'a', to: 'b' },
  ]);
});

it('says where an arrow holds on in the terms of the thing, and back', () => {
  const from = [400, 30] as const;
  for (const shape of [undefined, 'ellipse', 'diamond'] as const)
    for (const focus of [-0.8, -0.3, 0.3, 0.8]) {
      const end = { at: [0, 0, 100, 60] as Place, shape };
      const hold = holdOf(end, focus, from);
      expect(hold).toBeDefined();
      expect(focusOf({ ...end, hold }, from)).toBeCloseTo(focus, 1);
    }
  expect(holdOf({ at: [0, 0, 100, 60] }, 0, from)).toBeUndefined();
});

it('a ring on a picture says which part of it, and only of the picture that is seen there', () => {
  const pictures = [
    { id: 'below', at: [0, 0, 400, 400] as const },
    { id: 'above', at: [100, 100, 200, 100] as const },
  ];
  expect(partOf([110, 120, 100, 50], pictures)).toEqual({ on: 'above', part: [5, 20, 50, 50] });
  // A ring a little wider than the picture ends at its edges.
  expect(partOf([-20, 300, 440, 40], pictures)).toEqual({ on: 'below', part: [0, 75, 100, 10] });
  expect(partOf([500, 500, 40, 40], pictures)).toEqual({});
});

it('keeps a very long pen line small enough for the serve, and the same when it is read again', () => {
  const points = Array.from({ length: 20_000 }, (_, at): readonly [number, number] => [
    300 + 280 * Math.sin(at / 9),
    at / 40,
  ]);
  const drawn = (points: readonly (readonly [number, number])[]): Drawn => ({
    id: 'long',
    type: 'freedraw',
    x: 0,
    y: 0,
    width: 600,
    height: 500,
    points,
  });
  const [mark] = keepBoard([drawn(points)]).items;
  expect(JSON.stringify(mark).length).toBeLessThan(32 * 1024);
  expect(mark!.at![2]).toBeGreaterThan(550);
  const again = unpackLine(mark!.line!, mark!.at as Place);
  expect(again.length).toBeGreaterThan(2000);
  expect(keepBoard([drawn(again)]).items[0]).toEqual(mark);
});
