import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';

const css = readFileSync(new URL('../src/blocks/blocks.css', import.meta.url), 'utf8').replace(
  /\/\*[\s\S]*?\*\//g,
  '',
);

/** Every top-level rule as its selectors and declarations. */
const rules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((match) => ({
  selectors: match[1]!.split(',').map((selector) => selector.trim()),
  body: match[2]!,
}));

const imageTile = '.tmt-block-images figure > button';
const failedTile = '.tmt-block-images figure > .tmt-block-image-failed';

it('frames each image tile with the mockup block frame, from one shared rule (#7310)', () => {
  const frame = rules.filter(
    (rule) => rule.selectors.includes(imageTile) && rule.selectors.includes('.tmt-block-mockup'),
  );
  expect(frame).toHaveLength(1);
  expect(frame[0]!.selectors).toEqual(
    expect.arrayContaining(['.tmt-block-mockup', imageTile, failedTile]),
  );
  for (const declaration of [
    'border: var(--tmt-ui-rule-width) solid var(--tmt-ui-surface-rule)',
    'border-radius: var(--tmt-ui-radius-card)',
    'background: var(--tmt-ui-surface-sheet)',
    'overflow: clip',
  ])
    expect(frame[0]!.body).toContain(declaration);
});

it('pads each image tile with the mockup well, from one shared rule (#7310)', () => {
  const well = rules.filter(
    (rule) =>
      rule.selectors.includes('.tmt-block-mockup-well') &&
      rule.selectors.includes(imageTile) &&
      rule.selectors.includes(failedTile),
  );
  expect(well).toHaveLength(1);
  expect(well[0]!.body).toContain('padding: 16px');
  expect(well[0]!.body).toContain('background: var(--tmt-ui-surface-hover)');
  // The well's own layout rule no longer repeats them.
  for (const rule of rules.filter((rule) => rule.selectors.includes('.tmt-block-mockup-well')))
    if (rule !== well[0]) expect(rule.body).not.toMatch(/padding|background/);
});

it('lets no other rule take back an image tile edge, corner or surface', () => {
  const tile = /figure\s*>\s*button|\.tmt-block-image-failed|\.tmt-block-images figure\b/;
  const edge = /(^|;|\s)(border(-[a-z-]+)?|background(-color)?)\s*:/;
  const others = rules.filter(
    (rule) =>
      !rule.selectors.includes('.tmt-block-mockup') &&
      !rule.selectors.includes('.tmt-block-mockup-well') &&
      rule.selectors.some(
        (selector) => tile.test(selector) && !/\s(img|figcaption)\b/.test(selector),
      ) &&
      edge.test(rule.body),
  );
  expect(others.map((rule) => rule.selectors.join(', '))).toEqual([]);
});
