import { describe, expect, it } from 'vite-plus/test';
import { RowHeights, windowParts, windowRange } from '../src/windowed-list/range.js';
import { nextRange } from '../src/windowed-list/use-windowed-rows.js';

describe('windowRange', () => {
  it('draws the rows in view and the overscan, and spaces the rest', () => {
    const heights = new RowHeights(100, 40);
    // 400px tall at 1000px: rows 25..34 are in view; two either side are drawn too.
    expect(windowRange(heights, 1000, 400, 2)).toEqual({
      start: 23,
      end: 37,
      before: 23 * 40,
      after: (100 - 37) * 40,
    });
  });

  it('clamps at both ends and keeps the whole height', () => {
    const heights = new RowHeights(10, 50);
    expect(windowRange(heights, 0, 120, 3)).toEqual({ start: 0, end: 6, before: 0, after: 200 });
    expect(windowRange(heights, 450, 120, 3)).toEqual({ start: 6, end: 10, before: 300, after: 0 });
    const range = windowRange(heights, 200, 100, 1);
    expect(
      range.before + (heights.offset(range.end) - heights.offset(range.start)) + range.after,
    ).toBe(500);
  });

  it('uses measured heights where a row was drawn', () => {
    const heights = new RowHeights(5, 20);
    expect(heights.set(1, 100)).toBe(true);
    expect(heights.set(1, 100)).toBe(false);
    expect(heights.offset(2)).toBe(120);
    expect(heights.indexAt(119)).toBe(1);
    expect(heights.indexAt(120)).toBe(2);
    expect(windowRange(heights, 30, 10, 0)).toMatchObject({ start: 1, end: 2, before: 20 });
  });

  it('draws nothing for an empty list or viewport', () => {
    expect(windowRange(new RowHeights(0, 30), 0, 300, 2)).toEqual({
      start: 0,
      end: 0,
      before: 0,
      after: 0,
    });
    expect(windowRange(new RowHeights(4, 30), 0, 0, 2)).toMatchObject({ start: 0, end: 0 });
  });

  it('keeps measured heights through a new row count', () => {
    const heights = new RowHeights(3, 10);
    heights.set(0, 50);
    heights.resize(5);
    expect(heights.offset(5)).toBe(50 + 4 * 10);
    heights.resize(1);
    expect(heights.offset(1)).toBe(50);
  });
});

describe('RowHeights', () => {
  it('a new estimate applies to the rows not measured yet, and a measured row keeps its height', () => {
    const heights = new RowHeights(4, 44);
    heights.set(0, 100);
    heights.setEstimate(74);
    expect(heights.offset(4)).toBe(100 + 3 * 74);
    heights.resize(6);
    expect(heights.offset(6)).toBe(100 + 5 * 74);
  });
});

describe('windowParts', () => {
  const heights = new RowHeights(10, 10);
  const range = { start: 4, end: 6, before: 40, after: 40 };

  it('spaces the undrawn rows around the drawn ones', () => {
    expect(windowParts(heights, range)).toEqual([
      { kind: 'space', height: 40 },
      { kind: 'row', index: 4 },
      { kind: 'row', index: 5 },
      { kind: 'space', height: 40 },
    ]);
  });

  it('never draws a row past the end when the list shrank under its last range', () => {
    // A tab with 2 rows renders once with the range the 10-row tab left.
    const shrunk = new RowHeights(2, 10);
    expect(windowParts(shrunk, range)).toEqual([{ kind: 'space', height: 20 }]);
    expect(windowParts(shrunk, { start: 0, end: 6, before: 0, after: 0 })).toEqual([
      { kind: 'row', index: 0 },
      { kind: 'row', index: 1 },
    ]);
  });

  it('keeps a focused row drawn above or below the range, and the heights add up', () => {
    const above = windowParts(heights, range, 1);
    expect(above).toEqual([
      { kind: 'space', height: 10 },
      { kind: 'row', index: 1 },
      { kind: 'space', height: 20 },
      { kind: 'row', index: 4 },
      { kind: 'row', index: 5 },
      { kind: 'space', height: 40 },
    ]);
    const below = windowParts(heights, range, 9);
    expect(below.at(-1)).toEqual({ kind: 'row', index: 9 });
    for (const parts of [above, below])
      expect(parts.reduce((sum, part) => sum + (part.kind === 'space' ? part.height : 10), 0)).toBe(
        100,
      );
  });

  it('draws a kept row in the range once, and ignores one out of the list', () => {
    expect(windowParts(heights, range, 5)).toEqual(windowParts(heights, range));
    expect(windowParts(heights, range, 42)).toEqual(windowParts(heights, range));
  });
});

describe('nextRange', () => {
  const heights = new RowHeights(100, 10);
  // A 50px view at the top draws rows 0-4 and 12 below.
  const first = windowRange(heights, 0, 50, 12);

  it('clips whole sections above and below a shared viewport, keeping the keyboard row', () => {
    const empty = nextRange(first, heights, -50, 50, 4, true);
    expect(empty).toEqual({ start: 0, end: 0, before: 0, after: 1000 });
    expect(nextRange(empty, heights, 1000, 50, 4, true)).toBe(empty);
    expect(windowParts(heights, empty, 95)).toEqual([
      { kind: 'space', height: 950 },
      { kind: 'row', index: 95 },
      { kind: 'space', height: 40 },
    ]);
    expect(nextRange(empty, heights, -49, 50, 4, true)).toMatchObject({ start: 0, end: 5 });
    expect(nextRange(empty, heights, 999, 50, 4, true)).toMatchObject({ start: 95, end: 100 });
  });

  it('keeps the drawn rows while they cover the view with a margin, so a scroll step changes no DOM', () => {
    expect(first).toMatchObject({ start: 0, end: 17 });
    expect(nextRange(first, heights, 60, 50, 12)).toBe(first);
  });

  it('draws the whole overscan ahead of a scroll and only the margin behind it', () => {
    // Down past the drawn end: rows 10-14 in view, 12 below, 3 above.
    expect(nextRange(first, heights, 100, 50, 12)).toMatchObject({ start: 7, end: 27 });
    // Up past the drawn start: rows 45-49 in view, 12 above, 3 below.
    const low = windowRange(heights, 600, 50, 12);
    expect(nextRange(low, heights, 450, 50, 12)).toMatchObject({ start: 33, end: 53 });
  });

  it('starts afresh with a few rows either side when the view leaves every drawn row behind', () => {
    // A fling or a jump: rows 50-54 in view, 4 either side, as an opening list draws.
    expect(nextRange(first, heights, 500, 50, 12)).toMatchObject({ start: 46, end: 59 });
  });

  it('draws the whole overscan on both sides when the view grows past both ends', () => {
    expect(nextRange(windowRange(heights, 300, 50, 0), heights, 0, 500, 12)).toMatchObject({
      start: 0,
      end: 62,
    });
  });
});

describe('windowRange below', () => {
  it('draws a different number of rows below the view than above it', () => {
    const heights = new RowHeights(100, 10);
    expect(windowRange(heights, 200, 50, 2, 8)).toMatchObject({ start: 18, end: 33 });
  });
});

it('a list that comes back starts from the heights its rows had', () => {
  const rows = new RowHeights(4, 74);
  rows.set(0, 60);
  const known = [undefined, 68, undefined, 75];
  rows.recall((index) => known[index]);
  expect([1, 2, 3, 4].map((index) => rows.offset(index))).toEqual([74, 142, 216, 291]);
  // A new estimate moves only the rows whose height is still unknown.
  rows.setEstimate(70);
  expect(rows.offset(4)).toBe(70 + 68 + 70 + 75);
});
