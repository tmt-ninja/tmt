import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import { USER_LIBRARY_TOTAL_BYTES } from '../../../../../design/systems/compiler.mjs';
import { DS_SCRIPT_BYTES } from '../src/design-system.js';

// #8033: the frame bootstrap admits a design system's script up to the cap the parent builds to,
// which is the added libraries' total plus the system's own 512 KiB; renderer.html mirrors it.
it('mirrors the design-script cap in the frame bootstrap', () => {
  expect(DS_SCRIPT_BYTES).toBe(USER_LIBRARY_TOTAL_BYTES + 512 * 1024);
  const renderer = readFileSync(new URL('../public/renderer.html', import.meta.url), 'utf8');
  const cap = /size\(value\.script\) <= ([\d.]+) \* 1024 \* 1024/.exec(renderer);
  expect(Number(cap?.[1]) * 1024 * 1024).toBe(DS_SCRIPT_BYTES);
});
