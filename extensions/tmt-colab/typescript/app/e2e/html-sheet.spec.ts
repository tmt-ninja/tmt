import { expect, test, type Page } from '@playwright/test';
import { reviewScreenshot } from './captures.js';

// An HTML page with a design of its own is a sheet on Colab's paper (#9003): equal space at both
// sides, its own background to every edge, the outline and the comment markers beside it. Nothing that
// Colab adds later moves it or changes its width.
const fixture = '/test/document-tabs-browser.tsx';
const URL_ = '/colab/pages/c0100001-1111-4111-8111-000000000001';

async function mount(page: Page, options: object) {
  await page.goto('/');
  const origin = new URL(page.url()).origin;
  await page.route('**/colab/renderer.html', async (route) =>
    route.fulfill({ response: await route.fetch({ url: `${origin}/renderer.html` }) }),
  );
  await page.evaluate(
    async ({ fixture, url, options }) => {
      const { mountTabs } = await import(fixture);
      mountTabs(url, undefined, options);
    },
    { fixture, url: URL_, options },
  );
  await expect(page.frameLocator('.frame-host iframe').locator('#p1')).toBeVisible();
}
const place = (page: Page, selector: string) =>
  page
    .locator(selector)
    .first()
    .evaluate((node) => {
      const { left, right, top, width } = node.getBoundingClientRect();
      return { left, right, top, width };
    });

for (const sheet of ['banner', 'dark', 'white'] as const)
  for (const width of [1440, 980, 390])
    for (const colorScheme of ['light', 'dark'] as const)
      test(`the ${sheet} page is one sheet, ${width} ${colorScheme}`, async ({ page }) => {
        await page.emulateMedia({ colorScheme });
        await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        await mount(page, { sheet });
        await expect(page.locator('[data-sheet-marker]')).toHaveCount(3);
        const canvas = await place(page, '.canvas');
        const box = await place(page, '.frame-host');
        const frame = page.frameLocator('.frame-host iframe');
        // The page itself keeps no lane: its body reaches both edges of the sheet.
        const body = await frame.locator('body').evaluate((node) => {
          const { left, right } = node.getBoundingClientRect();
          return { left, right, width: document.documentElement.clientWidth };
        });
        expect(body.left).toBe(0);
        expect(body.right).toBe(body.width);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
        if (width === 390) expect(box.width).toBe(canvas.width);
        else {
          expect(box.left - canvas.left).toBe(canvas.right - box.right);
          const title = await place(page, '.page-mobile-title h1');
          expect(Math.abs(title.left - box.left)).toBeLessThanOrEqual(1);
          const outline = await place(page, '.tmt-side-rail .page-outline-strip');
          expect(outline.left).toBeGreaterThanOrEqual(canvas.right);
          expect(outline.right).toBeLessThanOrEqual(width);
          await expect(page.locator('.html-outline button')).toHaveCount(0);
          for (const marker of await page.locator('[data-sheet-marker]').all()) {
            const { x, width: size } = (await marker.boundingBox())!;
            expect(x).toBeGreaterThanOrEqual(box.right);
            expect(x + size).toBeLessThanOrEqual(canvas.right);
          }
        }
        await reviewScreenshot(page, `sheet-${sheet}-${width}-${colorScheme}.png`);
      });

test('a marker stands level with its passage and opens its thread', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, { sheet: 'banner' });
  const markers = page.locator('[data-sheet-marker]');
  await expect(markers).toHaveCount(3);
  // Two threads on one line share a marker.
  await expect(markers.nth(2)).toHaveText('+2');
  const host = await place(page, '.frame-host');
  const line = await page
    .frameLocator('.frame-host iframe')
    .locator('#p1')
    .evaluate((node) => {
      const range = document.createRange();
      range.setStart(node.firstChild!, 0);
      range.setEnd(node.firstChild!, 'Passage 1 of the page.'.length);
      const { top, height } = range.getBoundingClientRect();
      return top + height / 2;
    });
  const marker = (await markers.first().boundingBox())!;
  expect(Math.abs(marker.y + marker.height / 2 - (host.top + line))).toBeLessThanOrEqual(1);
  await markers.first().click();
  await expect(markers.first()).toHaveAttribute('data-colab-selected', '');
  await expect(page.frameLocator('.frame-host iframe').locator('.annotation-number')).toHaveCount(
    0,
  );
});

test('the sheet keeps its place and width with and without comments', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, { sheet: 'white', comments: false });
  const without = await place(page, '.frame-host');
  await expect(page.locator('[data-sheet-marker]')).toHaveCount(0);
  await mount(page, { sheet: 'white' });
  await expect(page.locator('[data-sheet-marker]')).toHaveCount(3);
  expect(await place(page, '.frame-host')).toEqual(without);
});

for (const width of [1440, 390])
  test(`the sheet stands still from its first frame on, ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.addInitScript(() => {
      const places = ((window as unknown as { places: string[] }).places = []) as string[];
      const look = () => {
        const host = document.querySelector('.canvas[data-sheet] > .frame-host');
        if (host) {
          const { left, top, width } = host.getBoundingClientRect();
          const now = `${left} ${top} ${width}`;
          if (places.at(-1) !== now) places.push(now);
        }
        requestAnimationFrame(look);
      };
      requestAnimationFrame(look);
    });
    await mount(page, { sheet: 'banner' });
    await expect(page.locator('[data-sheet-marker]')).toHaveCount(3);
    await expect(page.locator('.html-outline')).toHaveCount(1);
    await expect(page.locator('.html-outline-space')).toHaveCount(0);
    expect(
      await page.evaluate(() => (window as unknown as { places: string[] }).places),
    ).toHaveLength(1);
  });

test('a marked passage takes the colors of the page, not of the viewer', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'dark' });
  for (const [sheet, scheme] of [
    ['white', 'light'],
    ['dark', 'dark'],
  ] as const) {
    await mount(page, { sheet });
    await expect(page.frameLocator('.frame-host iframe').locator('html')).toHaveAttribute(
      'data-colab-scheme',
      scheme,
    );
  }
});

test('a page without headings is the same sheet without a strip', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, { sheet: 'white' });
  const { left, right, width } = await place(page, '.frame-host');
  await mount(page, { sheet: 'bare' });
  await expect(page.locator('[data-sheet-marker]')).toHaveCount(3);
  expect(await place(page, '.frame-host')).toMatchObject({ left, right, width });
  await expect(page.locator('.html-outline')).toHaveCount(0);
});

for (const comments of [false, true])
  test(`on a phone no marker covers a word, ${comments ? 'with' : 'without'} comments`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    for (const sheet of ['bare', 'white'] as const) {
      await mount(page, { sheet, comments });
      const words = await page
        .frameLocator('.frame-host iframe')
        .locator('#p1')
        .evaluate((node) => {
          const range = document.createRange();
          range.selectNodeContents(node);
          return Math.max(...[...range.getClientRects()].map((rect) => rect.right));
        });
      // The lane is the page's from the start, whether anybody commented or not.
      expect(words).toBeLessThanOrEqual(366);
      if (!comments) continue;
      const marker = (await page.locator('[data-sheet-marker]').first().boundingBox())!;
      // The mark is the circle inside its larger target.
      expect(marker.x + 4).toBeGreaterThanOrEqual(words);
      await reviewScreenshot(page, `sheet-phone-${sheet}.png`);
    }
  });
