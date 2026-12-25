import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { renderToStaticMarkup } from 'react-dom/server';
import { createElement } from 'react';
import { expect, it } from 'vite-plus/test';
import { BrandMark } from '../src/brand-mark.js';
import { brandMarkSvg } from '../src/brand-mark-svg.js';

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');
const tokens = JSON.parse(read('../../tokens/tokens.json')).brand.mark;
/** Resolve the generated theme tokens, then compare every shape and paint with the source. */
function drawing(svg: string, theme: 'light' | 'dark') {
  return svg
    .slice(svg.indexOf('>') + 1, svg.indexOf('</svg>'))
    .replace(
      /class="tmt-brand-mark-(\w+)" fill="#[0-9a-f]{6}"/g,
      (_, part) => `fill="${tokens[part][theme].toLowerCase()}"`,
    )
    .replace(/var\(--tmt-ui-brand-mark-(\w+), #[0-9a-f]{6}\)/g, (_, part) =>
      tokens[part][theme].toLowerCase(),
    );
}

it('draws the chosen artwork at every product size, in both themes', () => {
  for (const [size, name] of [
    [16, '-16'],
    [24, '-24'],
    [32, '-24'],
    [48, ''],
    [256, ''],
  ] as const) {
    const svg = brandMarkSvg({ size });
    expect(svg).toContain(`width="${size}" height="${size}"`);
    expect(svg).toContain('aria-hidden="true"');
    // No paint-server IDs: multiple visible or retained shells cannot resolve into one another.
    expect(svg).not.toMatch(/\bid=|url\(|<filter|<mask/);
    for (const theme of ['light', 'dark'] as const) {
      const chosen = drawing(read(`../src/brand/${theme}${name}.svg`), theme);
      expect(chosen).toContain('<rect x="3" y="48" width="90" height="42" rx="7" fill="#f23b24"');
      expect(drawing(svg, theme)).toEqual(chosen);
      expect(drawing(renderToStaticMarkup(createElement(BrandMark, { size })), theme)).toEqual(
        chosen,
      );
    }
  }
});

it('pins the chosen files and uses them for the favicon and app icons', () => {
  for (const [name, source, hash] of [
    ['favicon', 'favicon', '4036786e73091ed7ba7f66bd1596d42a8eb48d4c542da459fd5743d87572480a'],
    ['app-icon-light', 'light', '42ac54b6f4cd67998814c5b49325239a26f1c3e5b0d2ce74282b9141f98382d7'],
    ['app-icon-dark', 'dark', '977caf52a4691eba9acacdfc30de846c3aa171f084fabd849b95db80e4dd095a'],
  ]) {
    const icon = read(`../generated/${name}.svg`);
    expect(icon).toBe(read(`../src/brand/${source}.svg`));
    expect(createHash('sha256').update(icon).digest('hex')).toBe(hash);
  }
});
