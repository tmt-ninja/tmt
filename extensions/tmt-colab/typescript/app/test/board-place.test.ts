import { expect, it } from 'vite-plus/test';
import { placeFor, reveal, type Box, type Lying } from '../src/board/place.js';

const box = (x: number, y: number, width: number, height: number): Box => ({
  left: x,
  top: y,
  right: x + width,
  bottom: y + height,
});
const words = (...at: [number, number, number, number]): Lying => ({ ...box(...at), is: 'words' });
const thing = (...at: [number, number, number, number]): Lying => ({ ...box(...at), is: 'thing' });
const line = (...at: [number, number, number, number]): Lying => ({ ...box(...at), is: 'line' });
const view = box(0, 0, 400, 600);

it('leaves a paste where the pointer is when the place is free', () => {
  expect(placeFor(box(100, 100, 80, 20), view, [])).toEqual([100, 100]);
  expect(placeFor(box(100, 100, 80, 20), view, [words(100, 130, 80, 20)])).toEqual([100, 100]);
  // In a box, on a picture or beside a line that goes past it.
  expect(placeFor(box(100, 100, 80, 20), view, [thing(50, 50, 200, 200)])).toEqual([100, 100]);
  expect(placeFor(box(100, 100, 80, 20), view, [line(50, 50, 200, 200)])).toEqual([100, 100]);
});

it('puts a paste beside the last one, as near as it can', () => {
  const lying: Lying[] = [];
  for (let n = 0; n < 6; n += 1) {
    const [x, y] = placeFor(box(100, 100, 80, 20), view, lying);
    for (const one of lying)
      expect(x + 80 <= one.left || x >= one.right || y + 20 <= one.top || y >= one.bottom).toBe(
        true,
      );
    expect(Math.hypot(x - 100, y - 100)).toBeLessThan(110);
    lying.push(words(x, y, 80, 20));
  }
  // The same line, box or picture once more is not one on which the other lies.
  expect(placeFor(box(100, 100, 80, 20), view, [line(100, 100, 80, 20)])).not.toEqual([100, 100]);
  expect(placeFor(box(100, 100, 80, 20), view, [thing(100, 100, 80, 20)])).not.toEqual([100, 100]);
});

it('keeps a paste in the view at each edge, and shows the start of a large one', () => {
  for (const [x, y] of [
    [-60, 200],
    [380, 200],
    [200, -15],
    [200, 595],
    [390, 590],
  ] as const) {
    const [left, top] = placeFor(box(x, y, 80, 20), view, []);
    expect(reveal(box(left, top, 80, 20), view)).toEqual([0, 0]);
  }
  expect(placeFor(box(-100, -400, 600, 1000), view, [])).toEqual([0, 0]);
});

it('covers nothing below or beside the view with what is larger than the view', () => {
  const small = box(12, 12, 366, 648);
  for (const [table, below] of [
    [box(115, -150, 160, 900), words(145, 780, 100, 40)],
    [box(-300, 300, 900, 160), words(700, 340, 100, 40)],
  ] as const) {
    const [x, y] = placeFor(table, small, [below]);
    const [width, height] = [table.right - table.left, table.bottom - table.top];
    expect(
      x + width <= below.left || x >= below.right || y + height <= below.top || y >= below.bottom,
    ).toBe(true);
  }
});

it('leaves a gap beside the last paste where there is room for one', () => {
  const lying: Lying[] = [];
  for (let n = 0; n < 12; n += 1) {
    const [x, y] = placeFor(box(100, 100, 80, 20), view, lying);
    for (const one of lying)
      expect(
        Math.max(one.left - x - 80, x - one.right, one.top - y - 20, y - one.bottom),
      ).toBeGreaterThan(11.9);
    lying.push(words(x, y, 80, 20));
  }
});

it('goes out of a full view and says how far the view has to follow', () => {
  const full = [words(0, 0, 400, 600)];
  const [x, y] = placeFor(box(100, 100, 80, 20), view, full);
  expect(y >= 612 || y <= -32 || x >= 412 || x <= -92).toBe(true);
  const [across, down] = reveal(box(x, y, 80, 20), view);
  const next = box(across, down, 400, 600);
  expect(reveal(box(x, y, 80, 20), next)).toEqual([0, 0]);
});

it('lays no picture on another one, but on a box, and words on both', () => {
  const picture: Lying = { ...box(20, 170, 340, 260), is: 'picture' };
  const small = box(115, 255, 160, 90);
  const [x, y] = placeFor(small, view, [picture], true);
  expect(x + 160 <= 20 || x >= 360 || y + 90 <= 170 || y >= 430).toBe(true);
  expect(placeFor(small, view, [thing(20, 170, 340, 260)], true)).toEqual([115, 255]);
  expect(placeFor(small, view, [picture])).toEqual([115, 255]);
});

it('finds the room of a crowded view before it leaves the view', () => {
  const cross = [
    ...Array.from({ length: 31 }, (_, i) => words(13 * i, 290, 12, 20)),
    ...Array.from({ length: 30 }, (_, i) => words(194, 20 * i, 12, 20)),
  ];
  const at = placeFor(box(160, 290, 80, 20), view, cross);
  expect(reveal(box(at[0], at[1], 80, 20), view)).toEqual([0, 0]);
  expect(Math.hypot(at[0] - 160, at[1] - 290)).toBeLessThan(75);
  // Every thing with a place of its own, and room only far away.
  const many = Array.from({ length: 300 }, (_, n) =>
    words((n * 37) % 390, (n * 53.3) % 430, 11, 11),
  );
  const far = placeFor(box(160, 100, 200, 100), view, many);
  expect(reveal(box(far[0], far[1], 200, 100), view)).toEqual([0, 0]);
});

it('stays quick on a crowded board', () => {
  const crowd = Array.from({ length: 2000 }, (_, n) =>
    words((n % 50) * 8, Math.floor(n / 50) * 15, 7, 14),
  );
  const from = performance.now();
  const [x, y] = placeFor(box(100, 100, 80, 20), view, crowd);
  expect(performance.now() - from).toBeLessThan(500);
  expect(
    crowd.some((one) => x < one.right && x + 80 > one.left && y < one.bottom && y + 20 > one.top),
  ).toBe(false);
});
