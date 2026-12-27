import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
const app = (page: Page) => page.locator('#list-fixture');
async function mount(page: Page, size: 'work' | 'few' | 'unmanaged' = 'work') {
  if (page.url() === 'about:blank') {
    await page.goto('/');
    await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  }
  await page.evaluate(async (size) => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList(size);
  }, size);
}
const row = (page: Page, title: string) =>
  app(page)
    .locator('.page-list-table [data-page-id]')
    .filter({ has: page.getByRole('link', { name: title, exact: true }) });
test('page list shows known work number and fields', async ({ page }) => {
  await mount(page);
  const item = row(page, 'Spec 1');
  await expect(item).toContainText('COLAB-128');
  await expect(item).toContainText('gui-3');
  await expect(item.getByLabel('Priority high')).toBeVisible();
  await expect(item).toContainText('Next · Review the mockup');
  await expect(item).toContainText('Blocked · Waiting for Core');
});
async function pin(page: Page, title: string) {
  const target = row(page, title);
  await target.scrollIntoViewIfNeeded();
  await target.hover();
  if (!(await target.getByRole('button', { name: `Pin ${title}` }).isVisible())) {
    await target.getByRole('button', { name: `More for ${title}` }).click();
    await page.getByRole('menuitem', { name: 'Pin', exact: true }).click();
  } else {
    await target.getByRole('button', { name: `Pin ${title}` }).focus();
    await target.getByRole('button', { name: `Pin ${title}` }).click();
  }
}
test('concept17 shows real pins in owner order, wraps after three and shares the list scope', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1586, height: 992 });
  await mount(page);
  // All pages has no bar crumb (#7113). The shared heading and active tab identify it.
  await expect(app(page).locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
  await expect(app(page).locator('.colab-catalog-title')).toHaveText('Work');
  await expect(
    app(page)
      .getByRole('navigation', { name: 'Work views', exact: true })
      .getByRole('link', { name: /^All pages/ }),
  ).toHaveAttribute('aria-current', 'page');
  await expect(app(page).locator('.colab-title-row')).toHaveCount(0);
  await expect(app(page).locator('.tmt-ui-header:visible')).toHaveCount(0);

  await expect(app(page).getByRole('list', { name: 'Pinned pages' })).toHaveCount(0);
  for (const title of ['Review 2', 'Spec 1', 'Plan 3', 'Notes 4']) await pin(page, title);
  const pins = app(page).getByRole('list', { name: 'Pinned pages' });
  await expect(pins.getByRole('link')).toHaveText(['Review 2', 'Spec 1', 'Plan 3', 'Notes 4']);
  const firstPin = pins.getByRole('link').first();
  const beforeFocus = await firstPin.boundingBox();
  await firstPin.focus();
  await expect(firstPin).toBeFocused();
  const frame = await firstPin.evaluate((node) => {
    const style = getComputedStyle(node);
    return {
      width: parseFloat(style.outlineWidth),
      offset: parseFloat(style.outlineOffset),
      border: parseFloat(style.borderWidth),
      shadow: style.boxShadow,
    };
  });
  expect(frame.width).toBeGreaterThan(0);
  expect(frame.offset).toBeLessThanOrEqual(-frame.width);
  expect(frame.border).toBe(0);
  expect(frame.shadow).toBe('none');
  expect(await firstPin.boundingBox()).toEqual(beforeFocus);

  const bounds = await pins
    .locator('> li')
    .evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().top));
  expect(bounds[0]).toBe(bounds[2]);
  expect(bounds[3]).toBeGreaterThan(bounds[0]);
  await app(page).getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByRole('menuitemcheckbox', { name: 'blog', exact: true }).click();
  await expect(
    app(page).getByRole('button', { name: 'Remove project filter blog', exact: true }),
  ).toBeVisible();
  await expect(pins.getByRole('link')).toHaveText(['Review 2']);
  await expect(app(page).locator('.colab-catalog-title')).toHaveText('Work');
  await expect(
    app(page)
      .getByRole('navigation', { name: 'Work views', exact: true })
      .getByRole('link', { name: /^All pages/ }),
  ).toHaveAttribute('aria-current', 'page');
  await expect(app(page).locator('.tmt-ui-topbar-title')).not.toContainText('blog');
  await expect(app(page).locator('.tmt-ui-header:visible')).toHaveCount(0);

  await expect(row(page, 'Spec 1')).toHaveCount(0);
});
// Pair neighboring sizes to reuse only the loaded shell. Remount at
// each width with fresh pins and exercise the real pin controls every time.
for (const widths of [
  [1586, 1440],
  [1150, 901],
  [900, 651],
  [650, 390],
])
  for (const theme of ['light', 'dark'] as const)
    test(`concept17 stays readable at ${widths.join(' and ')} ${theme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: theme });
      for (const width of widths)
        await test.step(`${width}px`, async () => {
          await page.setViewportSize({ width, height: 992 });
          await mount(page);
          await page.evaluate((theme) => {
            document.documentElement.dataset.theme = theme;
          }, theme);
          for (const title of ['Spec 1', 'Review 2', 'Plan 3']) await pin(page, title);
          const section = app(page).locator('[data-page-list]');
          await expect(
            app(page).getByRole('list', { name: 'Pinned pages' }).getByRole('link'),
          ).toHaveCount(3);
          const overflow = await section.evaluate((node) => {
            const box = node.getBoundingClientRect();
            return {
              amount: node.scrollWidth - node.clientWidth,
              overflowing: [...node.querySelectorAll('*')]
                .filter((child) => child.scrollWidth > child.clientWidth + 1)
                .slice(0, 15)
                .map(
                  (child) =>
                    `${child.tagName}.${(child as HTMLElement).className}:${child.scrollWidth - child.clientWidth}`,
                ),
              outside: [...node.querySelectorAll('*')]
                .filter((child) => {
                  const rect = child.getBoundingClientRect();
                  return (
                    rect.width > 0 &&
                    rect.right > box.right + 0.5 &&
                    !child.closest('[data-slot="tabs-bar-scroller"]')
                  );
                })
                .slice(0, 10)
                .map((child) => `${child.tagName}.${(child as HTMLElement).className}`),
            };
          });
          expect(overflow.amount, JSON.stringify(overflow)).toBe(0);
          expect(overflow.outside).toEqual([]);
          expect(
            await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
          ).toBe(true);
          await section.evaluate((node) => {
            node.scrollTop = 0;
          });
          await page.locator('body').click({ position: { x: width - 4, y: 12 } });
          await page.mouse.move(0, 0);
          await page.screenshot({
            path: await capturePath(`concept17-after-${width}-${theme}.png`),
          });
        });
    });
test('a viewer gets no pin controls and unreported metadata stays unknown', async ({ page }) => {
  await mount(page, 'unmanaged');
  await expect(app(page).getByRole('button', { name: /^Pin |^Unpin / })).toHaveCount(0);
  await mount(page, 'few');
  const unknown = row(page, 'Gamma notes');
  await expect(unknown.locator('[data-page-stage]')).toHaveCount(0);
  await expect(unknown.locator('.page-author')).toHaveCount(0);
  await expect(unknown.locator('.page-comments')).toHaveCount(0);
});

test('the header selection includes matching pages not drawn yet and clears as one selection', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1586, height: 992 });
  await mount(page);
  // The table draws only the rows near the viewport: some of the 75 are not drawn.
  const drawn = app(page).locator('.page-list-table [data-page-id]');
  await expect(drawn.first()).toBeVisible();
  expect(await drawn.count()).toBeLessThan(75);
  await app(page).getByRole('checkbox', { name: 'Select all matching pages' }).check();
  await expect(app(page).getByRole('region', { name: 'Bulk actions' })).toContainText('75');
  await app(page).getByRole('button', { name: 'Clear selection', exact: true }).click();
  await expect(
    app(page).getByRole('checkbox', { name: 'Select all matching pages' }),
  ).not.toBeChecked();
});
