import { expect, test, type Page } from '@playwright/test';

// #9280: a key takes effect once, in the order it was pressed, however long the saves before it take.
async function open(page: Page, width: number) {
  await page.setViewportSize({ width, height: 900 });
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('plan');
  });
  const host = page.locator('#structured-page-fixture');
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press('End');
  return host;
}
/** The page's texts from the paragraph "p" on: as many as are given. */
const drawn = (page: Page, count: number) =>
  page.evaluate((count) => {
    const blocks = [
      ...document.querySelectorAll<HTMLElement>('#structured-page-fixture [data-block-id]'),
    ];
    const at = blocks.findIndex((block) => block.dataset.blockId === 'p');
    return blocks.slice(at, at + count).map((block) => block.innerText.trim());
  }, count);
const held = (page: Page, count: number) =>
  expect.poll(() => page.evaluate(() => window.heldCommits())).toBeGreaterThanOrEqual(count);

for (const width of [1440, 390]) {
  test.describe(`with a save on its way at ${width}`, () => {
    test('each Enter makes its line at once, and every letter stays in its own', async ({
      page,
    }) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await held(page, 1);
      await page.keyboard.type(' two');
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
      await page.keyboard.press('Enter');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      const lines = ['Ship the stack. One two', 'three', '', 'four'];
      // Nothing is answered yet, and the page shows all of it.
      expect(await drawn(page, 4)).toEqual(lines);
      // The typing timer has run out behind them.
      await page.waitForTimeout(1200);
      await page.evaluate(() => window.holdServe(false));
      await page.evaluate(() => window.settleEdits());
      await expect.poll(() => drawn(page, 4)).toEqual(lines);
      expect(await page.evaluate(() => window.serveText('p'))).toBe(lines[0]);
      await page.keyboard.type('!');
      await expect.poll(() => drawn(page, 4)).toEqual([...lines.slice(0, 3), 'four!']);
    });

    test('Backspace right after Enter takes the line back', async ({ page }) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await held(page, 1);
      await page.keyboard.press('Enter');
      await page.keyboard.press('Backspace');
      await page.keyboard.type('+');
      expect(await drawn(page, 1)).toEqual(['Ship the stack. One+']);
      await page.evaluate(() => window.holdServe(false));
      await page.evaluate(() => window.settleEdits());
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Ship the stack. One+');
      await expect(page.locator('#structured-page-fixture [data-block-id]')).toHaveCount(4);
    });

    test('a refused Enter gives the text of all its lines back', async ({ page }) => {
      await open(page, width);
      await page.evaluate(() => window.refuseBatch('missing'));
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      await expect.poll(() => drawn(page, 1)).toEqual(['Ship the stack.threefour']);
      await page.keyboard.type('!');
      await expect
        .poll(() => page.evaluate(() => window.serveText('p')))
        .toBe('Ship the stack.threefour!');
      await expect(page.locator('#structured-page-fixture [data-block-id]')).toHaveCount(4);
    });

    test('Enter after bold and after a link waits for the mark, and loses nothing', async ({
      page,
    }) => {
      await open(page, width);
      await page.evaluate(() => window.holdServe(true));
      await page.keyboard.type(' One');
      await held(page, 1);
      await page.keyboard.type(' **two**');
      await page.keyboard.press('Enter');
      await page.keyboard.type('https://example.com');
      await page.keyboard.press('Enter');
      await page.keyboard.type('four');
      await page.evaluate(() => window.holdServe(false));
      const lines = ['Ship the stack. One two', 'https://example.com', 'four'];
      await expect.poll(() => drawn(page, 3)).toEqual(lines);
      await page.evaluate(() => window.settleEdits());
      await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe(lines[0]);
      expect(await drawn(page, 3)).toEqual(lines);
    });
  });
}
