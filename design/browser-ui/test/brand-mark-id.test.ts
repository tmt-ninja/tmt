import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { renderToStaticMarkup } from 'react-dom/server';
import { createElement } from 'react';
import { expect, it } from 'vite-plus/test';
import { BrandMark } from '../src/brand-mark.js';
import { brandMarkSvg } from '../src/brand-mark-svg.js';

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');
const tokens = JSON.parse(read('../../tokens/tokens.json')).brand.mark;
/** Each path of a drawing with its colour, where the page's tokens have the values of `theme`. */
const paths = (svg: string, theme: 'light' | 'dark') =>
  [...svg.matchAll(/<path(?: class="tmt-brand-mark-(\w+)")? fill="([^"]+)" d="([^"]+)"/g)].map(
    ([, part, fill, d]) => [part ? tokens[part][theme].toLowerCase() : fill, d],
  );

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
      const chosen = paths(read(`../src/brand/${theme}${name}.svg`), theme);
      expect(chosen.length).toBeGreaterThan(2);
      expect(paths(svg, theme)).toEqual(chosen);
      expect(paths(renderToStaticMarkup(createElement(BrandMark, { size })), theme)).toEqual(
        chosen,
      );
    }
  }
});

it('pins the chosen files and uses them for the favicon and app icons', () => {
  for (const [name, source, hash] of [
    ['favicon', 'favicon', '302ece87c86fa6257c175a688e6a2c8116665fcaaca6ae35243c59e07894f754'],
    ['app-icon-light', 'light', '39ceec0162dac0faa58bb7f8ac0930580d50fd1b5da1fa39ef73eaf57901bd58'],
    ['app-icon-dark', 'dark', '09a5e19882327cd4890148a299ffb6577df26afe14402c3718fceb6f845c5d69'],
  ]) {
    const icon = read(`../generated/${name}.svg`);
    expect(icon).toBe(read(`../src/brand/${source}.svg`));
    expect(createHash('sha256').update(icon).digest('hex')).toBe(hash);
  }
});
