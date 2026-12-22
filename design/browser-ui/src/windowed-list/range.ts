/**
 * Which rows a windowed list draws (gui-smooth): the rows in its viewport and an overscan either
 * side, with the space the undrawn rows above and below take. Heights are measured where a row has
 * been drawn and estimated elsewhere, so the list's length stays stable as rows are measured.
 */
export interface WindowRange {
  /** The first drawn row. */
  start: number;
  /** One past the last drawn row. */
  end: number;
  /** The height the undrawn rows above take. */
  before: number;
  /** The height the undrawn rows below take. */
  after: number;
}

/** Row heights: measured where known, the estimate elsewhere, with their running offsets. */
export class RowHeights {
  private heights: Float64Array;
  /** 1 where the row has been drawn and measured. */
  private measured: Uint8Array;
  private offsets: Float64Array;
  private dirty = true;

  constructor(
    count: number,
    private estimate: number,
  ) {
    this.heights = new Float64Array(count).fill(estimate);
    this.measured = new Uint8Array(count);
    this.offsets = new Float64Array(count + 1);
  }

  /** A new estimate (a phone's two-line cards) for the rows not measured yet. */
  setEstimate(estimate: number): void {
    if (estimate === this.estimate) return;
    this.estimate = estimate;
    for (let index = 0; index < this.heights.length; index++)
      if (!this.measured[index]) this.heights[index] = estimate;
    this.dirty = true;
  }

  get count(): number {
    return this.heights.length;
  }

  /** A new row count keeps the measured heights of the rows that remain. */
  resize(count: number): void {
    if (count === this.heights.length) return;
    const kept = Math.min(count, this.heights.length);
    const next = new Float64Array(count).fill(this.estimate);
    next.set(this.heights.subarray(0, kept));
    this.heights = next;
    const measured = new Uint8Array(count);
    measured.set(this.measured.subarray(0, kept));
    this.measured = measured;
    this.offsets = new Float64Array(count + 1);
    this.dirty = true;
  }

  /** Starts every row from a height it had before, or the estimate. */
  recall(known: (index: number) => number | undefined): void {
    for (let index = 0; index < this.heights.length; index++) {
      const height = known(index);
      this.heights[index] = height ?? this.estimate;
      this.measured[index] = height === undefined ? 0 : 1;
    }
    this.dirty = true;
  }

  /** Records a drawn row's height; says whether it changed. */
  set(index: number, height: number): boolean {
    if (index < 0 || index >= this.heights.length || !(height >= 0)) return false;
    this.measured[index] = 1;
    if (this.heights[index] === height) return false;
    this.heights[index] = height;
    this.dirty = true;
    return true;
  }

  private settle(): void {
    if (!this.dirty) return;
    for (let index = 0; index < this.heights.length; index++)
      this.offsets[index + 1] = this.offsets[index]! + this.heights[index]!;
    this.dirty = false;
  }

  /** The top of row `index`; `count` gives the list's whole height. */
  offset(index: number): number {
    this.settle();
    return this.offsets[Math.max(0, Math.min(index, this.heights.length))]!;
  }

  /** The row at height `y` from the list's top, clamped to the list. */
  indexAt(y: number): number {
    this.settle();
    const count = this.heights.length;
    if (!count) return 0;
    let low = 0;
    let high = count - 1;
    while (low < high) {
      const middle = (low + high + 1) >> 1;
      if (this.offsets[middle]! <= y) low = middle;
      else high = middle - 1;
    }
    return low;
  }
}

/** The rows to draw for a viewport `height` tall, `top` from the list's top, with `overscan`
 * rows either side. An empty list or viewport draws nothing. */
export function windowRange(
  heights: RowHeights,
  top: number,
  height: number,
  overscan: number,
  /** The rows drawn below the view, when they differ from the rows above it. */
  below = overscan,
): WindowRange {
  const count = heights.count;
  const total = heights.offset(count);
  if (!count || height <= 0) return { start: 0, end: 0, before: 0, after: total };
  const first = heights.indexAt(Math.max(0, top));
  const last = heights.indexAt(Math.max(0, top + height - 1));
  const start = Math.max(0, first - overscan);
  const end = Math.min(count, last + 1 + below);
  return {
    start,
    end,
    before: heights.offset(start),
    after: total - heights.offset(end),
  };
}

/** What a windowed list draws, top to bottom: spaces for undrawn rows, and drawn rows. */
export type WindowPart = { kind: 'space'; height: number } | { kind: 'row'; index: number };

/**
 * The parts for `range`, with a `kept` row drawn even when it is out of the range: the focused row
 * stays mounted while it is scrolled away, so focus is never dropped to the document.
 */
export function windowParts(heights: RowHeights, given: WindowRange, kept?: number): WindowPart[] {
  // A range from before the list shrank (a new tab or filter) is clamped to the rows that exist, so
  // the render before the list re-places its window never asks for a row past the end.
  const end = Math.min(given.end, heights.count);
  const range = { start: Math.min(given.start, end), end };
  const parts: WindowPart[] = [];
  const space = (from: number, to: number) => {
    const height = heights.offset(to) - heights.offset(from);
    if (to > from) parts.push({ kind: 'space', height });
  };
  const rows = (from: number, to: number) => {
    for (let index = from; index < to; index++) parts.push({ kind: 'row', index });
  };
  const outside =
    kept !== undefined &&
    kept >= 0 &&
    kept < heights.count &&
    (kept < range.start || kept >= range.end);
  if (outside && kept! < range.start) {
    space(0, kept!);
    rows(kept!, kept! + 1);
    space(kept! + 1, range.start);
  } else space(0, range.start);
  rows(range.start, range.end);
  if (outside && kept! >= range.end) {
    space(range.end, kept!);
    rows(kept!, kept! + 1);
    space(kept! + 1, heights.count);
  } else space(range.end, heights.count);
  return parts;
}
