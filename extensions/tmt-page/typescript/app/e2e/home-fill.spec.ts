import { expect, test, type Page } from '@playwright/test';

// The list reads again while pages lack a summary: every 2 s, at most 15 times, only in a visible
// tab, and never after the pages are all in or the list is left. The fake clock keeps it exact.
async function open(page: Page, missing: number) {
  const start = new Date('2026-10-21T00:00:00Z');
  await page.clock.install({ time: start });
  await page.goto('/');
  // Paused before the list mounts, so only `runFor` moves its timers.
  await page.clock.pauseAt(new Date(start.getTime() + 60_000));
  await page.evaluate(async (count) => {
    const path = '/test/home-fill-browser.tsx';
    (await import(path)).mount(count);
  }, missing);
  await expect(page.locator('#state')).toHaveText(`${missing} missing`);
}
const reads = (page: Page) => page.evaluate(() => window.fillReads);

// Keep the Leave button and the visible replacement in Chromium. Timer-only cases
// exercise the same reader under the Vitest clock in home-fill.test.ts.
test('leaving the list stops the reads', async ({ page }) => {
  await open(page, 2);
  await page.clock.runFor(2000);
  expect(await reads(page)).toBe(1);
  await page.getByRole('button', { name: 'Leave' }).click();
  await expect(page.locator('#left')).toBeVisible();
  await page.clock.runFor(60_000);
  expect(await reads(page)).toBe(1);
});

// The router scrolls the window to the top when a load renders; a re-read must not move a reader
// who is part-way down the list (#4226), nor take back the rows the list has drawn so far. The rows
// scroll with Home's hero and controls, so Home's own offset is the reader's place.
for (const width of [1440, 390, 320])
  test(`a re-read keeps the reader where they scrolled: ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 700 });
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      // 130 pages that have not reported: the list is long and reads again every 2 s.
      await (await import(path)).mountPageList('bulk', '/work/list?stage=all');
    });
    const list = page.locator('#list-fixture');
    const rows = list.locator('.page-list-table [data-page-id]');
    const scroller = list.locator('[data-page-list]');
    await expect(rows.first()).toBeVisible();
    // All 130 pages count in the grid; only the rows near the view are drawn (gui-smooth).
    await expect(list.locator('.page-list-table [role="grid"]')).toHaveAttribute(
      'aria-rowcount',
      '131',
    );
    await scroller.evaluate((node) => (node.scrollTop = node.scrollHeight));
    await expect(
      list.locator('.page-list-table [role="row"][aria-rowindex="131"]'),
    ).toBeInViewport();
    expect(await rows.count()).toBeLessThan(80);
    await scroller.evaluate((node) => {
      node.scrollTop = (node.scrollHeight - node.clientHeight) / 2;
      // The lowest offset a scroll event ever reports: a reset to the top would show as 0.
      const seen = { lowest: node.scrollTop };
      node.addEventListener('scroll', () => (seen.lowest = Math.min(seen.lowest, node.scrollTop)));
      (window as unknown as { seen: typeof seen }).seen = seen;
    });
    const before = await scroller.evaluate((node) => node.scrollTop);
    expect(before).toBeGreaterThan(100);
    // The pages in view: a re-read must keep them drawn where they are.
    const inView = () =>
      rows.evaluateAll((nodes) =>
        nodes
          .filter((node) => {
            const box = node.getBoundingClientRect();
            return box.bottom > 0 && box.top < innerHeight;
          })
          .map((node) => node.getAttribute('data-page-id')),
      );
    await expect.poll(async () => (await inView()).length).toBeGreaterThan(3);
    const shown = await inView();
    const reads = await page.evaluate(() => window.__listReads);
    // The first re-read is done once the second one starts: it is scheduled after the render.
    await expect
      .poll(() => page.evaluate(() => window.__listReads), { timeout: 15_000 })
      .toBeGreaterThanOrEqual(reads + 2);
    expect(
      await page.evaluate(() => (window as unknown as { seen: { lowest: number } }).seen.lowest),
    ).toBe(before);
    expect(await scroller.evaluate((node) => node.scrollTop)).toBe(before);
    expect(await inView()).toEqual(shown);
    // The last page is reached by the keyboard as well as by scrolling.
    await rows.first().focus();
    await page.keyboard.press('End');
    const last = list.locator('.page-list-table [role="row"][aria-rowindex="131"]');
    await expect(last).toBeFocused();
    await expect(last).toBeInViewport();
  });

test('a reader who scrolls while a re-read is pending keeps the new position', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  await page.goto('/');
  const kept = await page.evaluate(async () => {
    const path = '/src/home-fill.ts';
    const { rereadInPlace } = await import(path);
    const frame = () => new Promise((resolve) => requestAnimationFrame(() => resolve(undefined)));
    document.body.style.minHeight = '5000px';
    scrollTo(0, 1000);
    await frame();
    let finish!: () => void;
    // The read: it ends the way the router's does, by scrolling the window to the top.
    const read = rereadInPlace(
      () =>
        new Promise<void>((resolve) => {
          finish = () => {
            scrollTo(0, 0);
            resolve();
          };
        }),
    );
    // The reader scrolls on while it is in flight.
    scrollTo(0, 1600);
    await frame();
    await frame();
    finish();
    await read;
    return scrollY;
  });
  expect(kept).toBe(1600);
});
