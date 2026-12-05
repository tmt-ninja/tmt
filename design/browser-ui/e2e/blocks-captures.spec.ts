import { expect, test } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { join } from 'node:path';

const docs = `http://127.0.0.1:${Number(process.env.BROWSER_UI_TEST_PORT ?? 5184) + 1}`;
const captures = process.env.BLOCKS_CAPTURE_DIR ?? '/tmp/tmt-block-captures';

test('the structured block catalog renders at both widths and themes', async ({ page }) => {
  test.setTimeout(120_000);
  mkdirSync(captures, { recursive: true });
  const entries = [
    ['question-block', 'Question block'],
    ['image-block', 'Image block'],
    ['mockup-block', 'Mockup block'],
    ['work-bundle', 'Work bundle'],
    ['page-view', 'Page view'],
  ] as const;
  await page.goto(`${docs}/ds/gui`);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate((value) => localStorage.setItem('tmt-ui-theme', value), theme);
      for (const [slug, name] of entries) {
        await page.goto(`${docs}/ds/gui/components/${slug}`);
        await expect(page.getByRole('heading', { name, exact: true }).first()).toBeVisible();
        await page.evaluate(() => document.fonts.ready);
        await expect(page.locator('iframe')).toHaveCount(0);
        await page.screenshot({
          path: join(captures, `${slug}-${width}-${theme}.png`),
          fullPage: true,
        });
      }
    }
});

test('every image tile, single and grid, wears the mockup block frame with its caption below', async ({
  page,
}) => {
  const frame = (selector: string) =>
    page.locator(selector).evaluateAll((nodes) =>
      nodes
        .filter((node) => node.getClientRects().length > 0)
        .map((node) => {
          const style = getComputedStyle(node);
          return [
            style.borderTopWidth,
            style.borderTopStyle,
            style.borderTopColor,
            style.borderTopLeftRadius,
          ].join(' ');
        }),
    );
  for (const theme of ['light', 'dark']) {
    await page.goto(`${docs}/ds/gui`);
    await page.evaluate((value) => localStorage.setItem('tmt-ui-theme', value), theme);
    await page.goto(`${docs}/ds/gui/components/mockup-block`);
    await expect(page.locator('.tmt-block-mockup').first()).toBeVisible();
    const [mockup] = await frame('.tmt-block-mockup');
    expect(mockup).toMatch(/^1px solid /);
    await page.goto(`${docs}/ds/gui/components/image-block`);
    await expect(page.locator('.tmt-block-images figure > button').first()).toBeVisible();
    await expect(
      page.locator('.tmt-block-images[data-layout="grid"] figure > button').first(),
    ).toBeVisible();
    const tiles = await frame('.tmt-block-images figure > button');
    expect(tiles.length).toBeGreaterThan(1);
    for (const tile of tiles) expect(tile, theme).toBe(mockup);
    // Inside the edge, the same well: its padding and surface around the image (#7310).
    const well = (selector: string) =>
      page.locator(selector).evaluateAll((nodes) =>
        nodes
          .filter((node) => node.getClientRects().length > 0)
          .map((node) => {
            const style = getComputedStyle(node);
            return `${style.paddingTop} ${style.paddingLeft} ${style.backgroundColor}`;
          }),
      );
    const [mockupWell] = await well('.tmt-block-mockup-well');
    expect(mockupWell).toMatch(/^16px 16px /);
    for (const tile of await well('.tmt-block-images figure > button'))
      expect(tile, theme).toBe(mockupWell);
    // A caption sits under its frame, not inside it.
    const below = await page
      .locator('.tmt-block-images figure:has(> figcaption) > button')
      .evaluateAll((nodes) =>
        nodes
          .filter((node) => node.getClientRects().length > 0)
          .map(
            (node) =>
              node.parentElement!.querySelector('figcaption')!.getBoundingClientRect().top >=
              node.getBoundingClientRect().bottom,
          ),
      );
    expect(below.length).toBeGreaterThan(0);
    expect(below.every(Boolean)).toBe(true);
    // Every image block stays inside its example's card; a wider row scrolls inside the block.
    const outside = await page.locator('.docs-canvas').evaluateAll((canvases) =>
      canvases.flatMap((canvas) => {
        const box = canvas.getBoundingClientRect();
        return [...canvas.querySelectorAll('.tmt-block-images')]
          .map((block) => block.getBoundingClientRect())
          .filter((rect) => rect.left < box.left - 0.5 || rect.right > box.right + 0.5)
          .map((rect) => `${rect.left}-${rect.right} outside ${box.left}-${box.right}`);
      }),
    );
    expect(outside, theme).toEqual([]);
  }
});
