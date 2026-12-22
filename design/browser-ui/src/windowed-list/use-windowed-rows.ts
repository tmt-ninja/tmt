import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import {
  RowHeights,
  windowParts,
  windowRange,
  type WindowPart,
  type WindowRange,
} from './range.js';

/**
 * A long list draws only the rows near its viewport (gui-smooth): the rest take their space as
 * spacers, measured where a row has been drawn. The list scrolls in its nearest scrolling ancestor
 * (the page's scroller or its own box). A kept row (the focused or active one) stays drawn wherever
 * it is: to move focus to an undrawn row, make it the kept row and focus it after that render.
 */
export interface WindowedRows {
  /** What to draw, top to bottom. */
  parts: WindowPart[];
  /** The ref for row `index`'s element, which measures it. */
  measure(index: number): (node: Element | null) => void;
}

export interface WindowedRowsOptions {
  count: number;
  /** A row's height before it is measured; a new one applies to the rows not measured yet. */
  estimate: number;
  /** Rows drawn beyond each end of the viewport. */
  overscan?: number;
  /** The list's element: its offset in the scroller places the viewport. */
  list: RefObject<HTMLElement | null>;
  /** Row heights a list that was here before measured, by the row's key: a list that comes back to
   * its scroll position has them for the rows above, which it does not draw (#8655). */
  known?: { keys: readonly string[]; heights: Map<string, number> };
  /** A row to keep drawn, such as the one holding focus. */
  kept?: number;
  /** Several lists share a scroller. Leave offscreen lists empty until they enter it. */
  clipToViewport?: boolean;
}

function scrollerOf(node: HTMLElement): HTMLElement | null {
  for (let parent = node.parentElement; parent; parent = parent.parentElement) {
    const overflow = getComputedStyle(parent).overflowY;
    if (overflow === 'auto' || overflow === 'scroll' || overflow === 'overlay') return parent;
  }
  return null;
}

const same = (a: WindowRange, b: WindowRange) =>
  a.start === b.start && a.end === b.end && a.before === b.before && a.after === b.after;

/** The viewport in the list's own coordinates: its top from the list's top, and its height. */
function viewport(node: HTMLElement, scroller: HTMLElement | null) {
  const box = node.getBoundingClientRect();
  const view = scroller ? scroller.getBoundingClientRect() : { top: 0, height: innerHeight };
  return { top: view.top - box.top, height: scroller ? scroller.clientHeight : view.height };
}

/** The overscan a list opens with: the screen and a few rows, the whole overscan once it scrolls. */
const OPENING_OVERSCAN = 4;

/**
 * The range to draw for a viewport: the current one while its rows still cover the view with a
 * margin, so most scroll steps change no DOM (each change costs a layout of the page). Else a new
 * one with the whole overscan ahead of a scroll and only the margin behind it: each drawn row adds
 * to every relayout, and the rows just passed are seldom needed again.
 */
export function nextRange(
  current: WindowRange,
  heights: RowHeights,
  top: number,
  height: number,
  overscan: number,
  clipToViewport = false,
): WindowRange {
  if (clipToViewport && (top >= heights.offset(heights.count) || top + height <= 0)) {
    const empty = windowRange(heights, 0, 0, 0);
    return same(current, empty) ? current : empty;
  }
  const visible = windowRange(heights, top, height, 0);
  const margin = Math.max(1, overscan >> 2);
  const covered =
    visible.end > visible.start &&
    current.end <= heights.count &&
    current.start <= Math.max(0, visible.start - margin) &&
    current.end >= Math.min(heights.count, visible.end + margin);
  if (covered) return current;
  const down = current.end < Math.min(heights.count, visible.end + margin);
  const up = current.start > Math.max(0, visible.start - margin);
  // A view that left every drawn row behind (a fling, or a jump) starts afresh with the few rows an
  // opening list draws: rows ahead would not be reached before the next frame replaces them.
  if (visible.start >= current.end || visible.end <= current.start) {
    const fresh = windowRange(heights, top, height, Math.min(overscan, OPENING_OVERSCAN));
    return same(current, fresh) ? current : fresh;
  }
  const next =
    down === up
      ? windowRange(heights, top, height, overscan)
      : down
        ? windowRange(heights, top, height, margin, overscan)
        : windowRange(heights, top, height, overscan, margin);
  return same(current, next) ? current : next;
}

export function useWindowedRows({
  count,
  estimate,
  overscan = 24,
  list,
  known,
  kept,
  clipToViewport = false,
}: WindowedRowsOptions): WindowedRows {
  const [heights] = useState(() => new RowHeights(count, estimate));
  heights.resize(count);
  heights.setEstimate(estimate);
  // Another layout of the same rows brings its own heights, so they are read again.
  const remembered = useRef<WindowedRowsOptions['known']>(undefined);
  if (known && known.heights !== remembered.current?.heights)
    heights.recall((index) => known.heights.get(known.keys[index]!));
  remembered.current = known;
  // Opening draws the screen and a few rows, so the first paint does the least work. The whole
  // overscan, which keeps scrolling from drawing rows every few frames, applies once it scrolls.
  const scrolled = useRef(false);
  const ahead = () => (scrolled.current ? overscan : Math.min(overscan, OPENING_OVERSCAN));
  // In a shared viewport, wait for layout to identify the visible lists before first paint.
  const [range, setRange] = useState<WindowRange>(() =>
    windowRange(heights, 0, clipToViewport ? 0 : globalThis.innerHeight || 900, ahead()),
  );

  // The list's scroller, found once: reading every ancestor's style on each render and frame forced
  // a style recalculation per scroll step.
  const scroller = useRef<{ list: HTMLElement; node: HTMLElement | null }>(undefined);
  const scrollerFor = (list: HTMLElement) => {
    if (scroller.current?.list !== list) scroller.current = { list, node: scrollerOf(list) };
    return scroller.current.node;
  };
  const place = (node: HTMLElement) => {
    const { top, height } = viewport(node, scrollerFor(node));
    setRange((current) => nextRange(current, heights, top, height, ahead(), clipToViewport));
  };
  // The scroll and size listeners place with this render's settings.
  const placing = useRef(place);
  placing.current = place;
  // The first frame already draws the rows in view: no empty flash, no jump. A commit that only
  // draws the range a scroll just chose skips it: placing again would lay the page out once more
  // before the browser's own layout of the frame, doubling each redraw's cost.
  const committed = useRef<{ range: WindowRange; count: number }>(undefined);
  useLayoutEffect(() => {
    const previous = committed.current;
    committed.current = { range, count };
    if (previous && previous.range !== range && previous.count === count) return;
    if (list.current) place(list.current);
  });
  const observer = useRef<ResizeObserver>(undefined);
  const indexes = useRef(new WeakMap<Element, number>());
  useEffect(() => {
    const node = list.current;
    if (!node) return;
    let frame = 0;
    const schedule = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        if (list.current) placing.current(list.current);
      });
    };
    const scroll = () => {
      scrolled.current = true;
      schedule();
    };
    const target: HTMLElement | Window = scrollerFor(node) ?? window;
    target.addEventListener('scroll', scroll, { passive: true });
    addEventListener('resize', schedule);
    // One observer measures every drawn row; a changed height re-places the window.
    const watch = new ResizeObserver((entries) => {
      let changed = false;
      for (const entry of entries) {
        const index = indexes.current.get(entry.target);
        const size = entry.borderBoxSize[0]?.blockSize ?? entry.contentRect.height;
        if (index === undefined) continue;
        if (heights.set(index, size)) changed = true;
        const { keys, heights: kept } = remembered.current ?? {};
        if (keys?.[index] !== undefined) kept?.set(keys[index], size);
      }
      if (changed) schedule();
    });
    observer.current = watch;
    for (const row of node.querySelectorAll('[data-windowed-row]')) watch.observe(row);
    return () => {
      target.removeEventListener('scroll', scroll);
      removeEventListener('resize', schedule);
      cancelAnimationFrame(frame);
      watch.disconnect();
      observer.current = undefined;
    };
  }, [list, heights, overscan]);
  const refs = useRef(new Map<number, (node: Element | null) => void>());
  const measure = (index: number) => {
    let ref = refs.current.get(index);
    if (!ref) {
      let current: Element | null = null;
      ref = (node: Element | null) => {
        if (current) observer.current?.unobserve(current);
        current = node;
        if (!node) return;
        node.setAttribute('data-windowed-row', '');
        indexes.current.set(node, index);
        observer.current?.observe(node);
      };
      refs.current.set(index, ref);
    }
    return ref;
  };
  return { parts: windowParts(heights, range, kept), measure };
}
