import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';

// Home (#7113, n3): the bare address's overview of pages that need you and recent pages.
async function mountHome(page: Page, size: 'work' | 'none' | 'home-long') {
  await page.goto('/');
  await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  await page.evaluate(async (size) => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList(size, '/');
  }, size);
  // The boot app stays mounted but hidden; the fixture draws Home in its own root.
  await expect(page.locator('#list-fixture [data-home]')).toBeVisible();
}

for (const width of [1440, 390])
  test(`long titles, projects and authors stay on one line inside Home's rows at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await mountHome(page, 'home-long');
    const home = page.locator('#list-fixture [data-home]');
    await expect(home.locator('.home-overview-need')).toHaveCount(2);
    await expect(home.locator('.home-overview-card').first()).toBeVisible();
    const lines = home.locator(
      ':is(.home-overview-need, .home-overview-card) :is(.home-overview-need-title, .home-overview-card-title, .home-overview-meta)',
    );
    const drawn = await lines.evaluateAll((nodes) =>
      nodes.map((node) => {
        const row = node.closest('li')!.getBoundingClientRect();
        const line = node.getBoundingClientRect();
        const style = getComputedStyle(node);
        return {
          text: node.textContent!.slice(0, 24),
          inside: line.left >= row.left - 0.5 && line.right <= row.right + 0.5,
          oneLine: line.height <= parseFloat(style.lineHeight) * 1.5,
          ellipsis: style.textOverflow === 'ellipsis',
        };
      }),
    );
    expect(drawn.length).toBeGreaterThanOrEqual(6);
    for (const line of drawn)
      expect(line, line.text).toMatchObject({ inside: true, oneLine: true });
    // The long ones are cut with an ellipsis, not clipped mid-letter.
    for (const line of drawn) expect(line.ellipsis, line.text).toBe(true);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
      width,
    );
  });

test('Home captures: filled, empty and long rows at 1440 and 390 in light and dark', async ({
  page,
}) => {
  test.skip(!process.env.COLAB_CAPTURE_DIR, 'Captures only for a visual review');
  for (const size of ['work', 'none', 'home-long'] as const)
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await mountHome(page, size);
        await page.screenshot({
          path: await capturePath(`home-${size}-${width}-${theme}.png`),
          fullPage: true,
        });
      }
});
