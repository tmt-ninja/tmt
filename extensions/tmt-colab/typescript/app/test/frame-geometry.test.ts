import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import {
  FRAME_AUTHOR_COLUMN,
  FRAME_MARKER_FOOTPRINT,
  FRAME_MARKER_LANE,
  OUTLINE_DEFAULT_BAR_HEIGHT,
  OUTLINE_GAP,
  OUTLINE_PINNED_COLUMN,
  OUTLINE_STRIP_WIDTH,
  OUTLINE_TITLE_GAP,
  SIDE_PANEL_WIDTH,
  SIDE_RAIL_WIDTH,
  centeredScrollTop,
  outlineBarTop,
  outlineContentTop,
  outlineMaxHeight,
  pinnedOutlineFits,
  pinnedOutlineMinWidth,
  scrollEdgeFade,
} from '../src/frame-geometry.js';

// The page reads the frame's geometry from one module (#7064); the frame owns the numbers.
const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');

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
  expect(read('../src/page-outline.css')).toContain(
    'top: var(--colab-outline-bar-top, var(--page-bar-size));',
  );
  expect(OUTLINE_TITLE_GAP).toBe(24);
  expect(OUTLINE_DEFAULT_BAR_HEIGHT).toBe(56);
  expect(outlineBarTop(56)).toBe(56);
  expect(outlineBarTop(48.4)).toBe(48);
  expect(outlineBarTop(0)).toBe(0);
  expect(outlineBarTop(-12)).toBe(0);
  expect(outlineBarTop(Number.NaN)).toBe(0);
  expect(outlineContentTop(56)).toBe(80);
  expect(outlineContentTop(48)).toBe(72);
  expect(outlineContentTop(56, 16)).toBe(72);
  expect(outlineMaxHeight(900, 56, 48)).toBe(796);
  expect(outlineMaxHeight(860, 48, 0)).toBe(812);
  expect(outlineMaxHeight(40, 56, 0)).toBe(0);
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
