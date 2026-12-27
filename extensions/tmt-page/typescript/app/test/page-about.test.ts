// @vitest-environment jsdom
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, test } from 'vite-plus/test';
import { PageAttribution } from '../src/page-attribution.js';
import { PageLayoutSection } from '../src/page-layout-section.js';

for (const [layout, label] of [
  ['column', 'Column · max 1280 px'],
  ['full', 'Full width'],
  ['canvas', 'Canvas · author layout'],
  [undefined, 'Freeform · author layout'],
] as const) {
  test(`About names ${layout ?? 'unset'} layout and limits the explanation to canvas`, () => {
    const host = document.createElement('div');
    const reason = 'A status board draws its own cards and needs the whole window';
    host.innerHTML = renderToStaticMarkup(createElement(PageLayoutSection, { layout, reason }));
    expect(host.querySelector('.page-layout-value')?.textContent).toBe(label);
    const line = host.querySelector('.page-layout-reason');
    if (layout === 'canvas') expect(line?.textContent).toBe(reason);
    else expect(line).toBeNull();
  });
}
for (const originalAuthor of ['Alice <b>creator</b>', undefined]) {
  test(`the original author ${originalAuthor ?? 'fallback'} stays separate from the publisher`, () => {
    const host = document.createElement('div');
    host.innerHTML = renderToStaticMarkup(
      createElement(PageAttribution, { originalAuthor, publisherAgent: 'Bob latest publisher' }),
    );
    const details = host.querySelector('.page-attribution')!;
    expect(details.textContent).toContain('Original author' + (originalAuthor ?? 'Unknown author'));
    expect(details.textContent).toContain('Latest publisherBob latest publisher');
    expect(details.querySelector('b')).toBeNull();
  });
}
