import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import {
  FRAME_AUTHOR_COLUMN,
  FRAME_MARKER_FOOTPRINT,
  FRAME_MARKER_LANE,
  OUTLINE_DEFAULT_BAR_HEIGHT,
  OUTLINE_TITLE_GAP,
  outlineBarTop,
  outlineContentTop,
  outlineMaxHeight,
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
