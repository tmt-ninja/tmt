import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import {
  FRAME_AUTHOR_COLUMN,
  FRAME_MARKER_FOOTPRINT,
  FRAME_MARKER_LANE,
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
