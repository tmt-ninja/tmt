import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import {
  FRAME_AUTHOR_COLUMN,
  FRAME_MARKER_FOOTPRINT,
  FRAME_MARKER_LANE,
  OUTLINE_GAP,
  OUTLINE_PINNED_COLUMN,
  OUTLINE_STRIP_WIDTH,
  centeredScrollTop,
  commentActionTop,
  htmlOutlineStripFits,
  pinnedOutlineFits,
  pinnedOutlineMinWidth,
  scrollEdgeFade,
} from '../src/frame-geometry.js';

// The page reads the frame's geometry from one module (#7064); the frame owns the numbers.
const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');
// The expected shell occupancy in the viewport cases below.
const SIDE_RAIL_WIDTH = 56;
const SIDE_PANEL_WIDTH = 384;

it('the frame geometry matches the frame style and runtime that own it', () => {
  const frame = read('../src/page-frame.css');
  expect(frame).toContain(`--colab-lane: ${FRAME_MARKER_LANE}px !important;`);
  expect(frame).toContain(`--colab-column: ${FRAME_AUTHOR_COLUMN}px !important;`);
  expect(read('../src/style.css')).toContain(`--colab-lane: ${FRAME_MARKER_LANE}px;`);
  const runtime = read('../public/renderer.html');
  const size = Number(/const size = (\d+);/.exec(runtime)?.[1]);
  const offset = Number(/left = column\.left \+ column\.width \+ (\d+);/.exec(runtime)?.[1]);
  expect(offset + size).toBe(FRAME_MARKER_FOOTPRINT);
});

it('derives the outline offset and height from the shell live bar height (#7108)', () => {
  expect(read('../src/work-band.css')).toContain(
    'padding: var(--tmt-ui-space-l) var(--tmt-ui-header-padding-inline);',
  );
  const outline = read('../src/page-outline.css');
  expect(outline).toContain(
    '--colab-outline-bar-top: var(--tmt-ui-shell-bar-height, var(--page-bar-size));',
  );
  expect(outline).toContain('top: var(--colab-outline-bar-top);');
  expect(outline).toContain(
    '100dvh - var(--colab-outline-bar-top) - var(--colab-outline-rest, 0px)',
  );
});

it('derives the pinned inline outline room rule and self-scroll math from named constants (#7108)', () => {
  const style = read('../src/style.css');
  expect(style).toContain(`--colab-outline-strip-width: ${OUTLINE_STRIP_WIDTH}px;`);
  expect(style).toContain(`--colab-outline-pinned-width: ${OUTLINE_PINNED_COLUMN}px;`);
  expect(style).toContain(`--colab-outline-gap: ${OUTLINE_GAP}px;`);

  // Structured shell: 120 + 640 + 40 + 240 + 40 = 1080px workspace width.
  expect(pinnedOutlineMinWidth('structured-shell')).toBe(1080);
  // 1440 and 1280 fit with the side rail (56px) and panel closed.
  expect(pinnedOutlineFits(1440 - SIDE_RAIL_WIDTH, 'structured-shell')).toBe(true);
  expect(pinnedOutlineFits(1280 - SIDE_RAIL_WIDTH, 'structured-shell')).toBe(true);
  // Opening the 384px Chat/Comments panel at 1440 or 1280 drops to the strip; 1600 still fits.
  expect(pinnedOutlineFits(1440 - SIDE_RAIL_WIDTH - SIDE_PANEL_WIDTH, 'structured-shell')).toBe(
    false,
  );
  expect(pinnedOutlineFits(1280 - SIDE_RAIL_WIDTH - SIDE_PANEL_WIDTH, 'structured-shell')).toBe(
    false,
  );
  expect(pinnedOutlineFits(1600 - SIDE_RAIL_WIDTH - SIDE_PANEL_WIDTH, 'structured-shell')).toBe(
    true,
  );
  // Framed pages first shrink to a 560px reading column, then keep the strip on the left.
  expect(pinnedOutlineMinWidth('html-column')).toBe(876);
  expect(pinnedOutlineFits(876, 'html-column')).toBe(true);
  expect(pinnedOutlineFits(875, 'html-column')).toBe(false);
  expect(htmlOutlineStripFits(704, SIDE_RAIL_WIDTH)).toBe(true);
  expect(htmlOutlineStripFits(703, SIDE_RAIL_WIDTH)).toBe(false);
  // 1024 and phone widths drop to the strip.
  expect(pinnedOutlineFits(1024 - SIDE_RAIL_WIDTH, 'structured-shell')).toBe(false);
  expect(pinnedOutlineFits(390, 'structured-shell')).toBe(false);
  expect(pinnedOutlineFits(0, 'structured-shell')).toBe(false);

  // Self-scroll centers the active tick/row and clamps to bounds.
  expect(
    centeredScrollTop({ itemOffsetTop: 500, itemHeight: 20, clientHeight: 300, scrollHeight: 900 }),
  ).toBe(360);
  expect(
    centeredScrollTop({ itemOffsetTop: 10, itemHeight: 20, clientHeight: 300, scrollHeight: 900 }),
  ).toBe(0);
  expect(
    centeredScrollTop({ itemOffsetTop: 880, itemHeight: 20, clientHeight: 300, scrollHeight: 900 }),
  ).toBe(600);
  expect(
    centeredScrollTop({ itemOffsetTop: 50, itemHeight: 20, clientHeight: 300, scrollHeight: 200 }),
  ).toBe(0);

  // Top and bottom edge fades reflect scroll position.
  expect(scrollEdgeFade({ scrollTop: 0, clientHeight: 300, scrollHeight: 900 })).toEqual({
    moreTop: false,
    moreBottom: true,
  });
  expect(scrollEdgeFade({ scrollTop: 300, clientHeight: 300, scrollHeight: 900 })).toEqual({
    moreTop: true,
    moreBottom: true,
  });
  expect(scrollEdgeFade({ scrollTop: 600, clientHeight: 300, scrollHeight: 900 })).toEqual({
    moreTop: true,
    moreBottom: false,
  });
  expect(scrollEdgeFade({ scrollTop: 0, clientHeight: 300, scrollHeight: 200 })).toEqual({
    moreTop: false,
    moreBottom: false,
  });
});

it('fits the comment action in the first clear slot, including fractional row positions', () => {
  expect(commentActionTop(12.5, [])).toBe(12.5);
  expect(commentActionTop(24, [0, 48])).toBe(24);
  expect(commentActionTop(23.5, [0, 47.5, 96])).toBe(71.5);
  expect(commentActionTop(10, [10, 34, 58, 130])).toBe(82);
});
