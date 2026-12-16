import { backToPageList } from '../test/home-list.js';
import { expect, test, type Page } from '@playwright/test';
import { moreAction } from '../test/page-actions.js';
import { capturePath } from './captures.js';
import { menuSearch, openShellMenu, shellPill } from '../test/shell-menu.js';

/**
 * Colab's own shell adopts the shared top bar (#5237): Colab is the root of the common controls, so
 * Search, Theme and pairing come once, from the pill's menu (#7026), and the routes keep only their
 * actions.
 */
test.beforeEach(async ({ page }) => {
  await page.route('**/src/main.tsx', (route) =>
    route.fulfill({ contentType: 'text/javascript', body: '' }),
  );
});

async function mount(page: Page, mode: 'home' | 'page' = 'home') {
  // A later mount in the same test replaces the fixture's root in place, with a new tab's storage,
  // selection and hover.
  if (page.url() === 'about:blank') await page.goto('/');
  else {
    await page.mouse.move(0, 0);
    await page.evaluate(async () => {
      localStorage.clear();
      sessionStorage.clear();
      await new Promise<void>((resolve, reject) => {
        const request = indexedDB.deleteDatabase('tmt-colab');
        request.onsuccess = () => resolve();
        request.onerror = () => reject(request.error);
      });
      getSelection()?.removeAllRanges();
    });
  }
  await page.evaluate(async (mode) => {
    const fixture = '/test/quick-switcher-browser.tsx';
    await (await import(/* @vite-ignore */ fixture)).mount(mode);
  }, mode);
  await expect(page.locator('.tmt-ui-topbar')).toBeVisible();
}
const bar = (page: Page) => page.locator('.tmt-ui-topbar:visible');
const dialog = (page: Page) => page.getByRole('dialog', { name: 'Search pages', exact: true });
const shortcut = (page: Page) =>
  page.evaluate(() => (/Mac|iPhone|iPad|iPod/.test(navigator.platform) ? 'Meta+k' : 'Control+k'));

for (const mode of ['home', 'page'] as const)
  test(`the ${mode} route has one shell Search, one Theme and one pairing line, all in the menu`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await mount(page, mode);
    await expect(page.locator('.tmt-ui-topbar')).toHaveCount(1);
    // The bar keeps the pill and the route; the common controls moved into the menu (#7026).
    await expect(bar(page).getByRole('button', { name: /^(Search|Theme|Remote:)/ })).toHaveCount(0);
    await expect(shellPill(page)).toBeVisible();
    const menu = await openShellMenu(page);
    await expect(menu.getByRole('button', { name: /^Search/ })).toHaveCount(1);
    await expect(menu.getByRole('button', { name: 'Search TMT', exact: true })).toBeVisible();
    const workSearch = page.getByRole('button', { name: 'Search pages', exact: true });
    await expect(workSearch).toHaveCount(mode === 'home' ? 1 : 0);
    if (mode === 'home')
      await expect(
        page
          .locator('.work-frame > header')
          .getByRole('button', { name: 'Search pages', exact: true }),
      ).toHaveCount(1);
    await expect(page.getByRole('group', { name: 'Theme', exact: true })).toHaveCount(1);
    await expect(menu.locator('.tmt-ui-rail-pairing')).toHaveCount(1);
    // None of the controls Colab used to draw beside the bar's.
    await expect(
      page.locator('.quick-switcher-control, .remote-header-chip, .remote-home-more, .theme'),
    ).toHaveCount(0);
    // Search leads the menu under its head; Theme and pairing close its foot.
    const [searchBox, themeBox, pairingBox] = await Promise.all([
      menu.getByRole('button', { name: 'Search TMT', exact: true }).boundingBox(),
      menu.getByRole('group', { name: 'Theme', exact: true }).boundingBox(),
      menu.locator('.tmt-ui-rail-pairing').boundingBox(),
    ]);
    expect(searchBox!.y).toBeLessThan(themeBox!.y);
    expect(themeBox!.y).toBeLessThan(pairingBox!.y);
  });

test('the shortcut opens one dialog from anywhere and Escape returns focus to the pill', async ({
  page,
}) => {
  await mount(page);
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await page.keyboard.press(await shortcut(page));
  await expect(dialog(page)).toHaveCount(1);
  // The bar owns the one listener: a second press while it is open opens no second dialog.
  await page.keyboard.press(await shortcut(page));
  await expect(dialog(page)).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(dialog(page)).toHaveCount(0);
  // From the menu's Search the menu closes, and the dialog's Escape returns focus to the pill.
  const search = await menuSearch(page);
  await search.focus();
  await page.keyboard.press('Enter');
  await expect(dialog(page)).toBeVisible();
  await expect(page.locator('nav.tmt-ui-rail')).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(dialog(page)).toHaveCount(0);
  await expect(shellPill(page)).toBeFocused();
});

test('Search opens on Work settings too, a route the old header never searched from', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page);
  await (
    await openShellMenu(page)
  )
    .getByRole('link', { name: 'Work settings', exact: true })
    .click();
  await expect(
    page.getByRole('heading', { level: 1, name: 'Settings', exact: true }),
  ).toBeVisible();
  await (await menuSearch(page)).click();
  await expect(dialog(page)).toBeVisible();
  await expect(page.locator('nav.tmt-ui-rail')).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(shellPill(page)).toBeFocused();
});

test('the page actions belong to the route: they appear on a page and leave with it', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'page');
  // The page's actions are the rail's last control (Ben, 12-02); the bar keeps none.
  await expect(page.getByRole('navigation', { name: 'Page actions' })).toBeVisible();
  await expect(bar(page).getByRole('navigation', { name: 'Page actions' })).toHaveCount(0);
  await backToPageList(page);
  await expect(page.locator('.colab-catalog-title')).toHaveText('Work');
  await expect(
    page
      .getByRole('navigation', { name: 'Work views', exact: true })
      .getByRole('link', { name: /^All pages/ }),
  ).toHaveAttribute('aria-current', 'page');
  await expect(bar(page).locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
  await expect(page.getByRole('navigation', { name: 'Page actions' })).toHaveCount(0);
  // The bar itself, with its pill, stays.
  await expect(shellPill(page)).toBeVisible();
});

for (const mode of ['home', 'page'] as const)
  test(`the ${mode} bar does not overflow at 390 and 320`, async ({ page }) => {
    for (const width of [390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      await mount(page, mode);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
        width,
      );
      expect(await bar(page).evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      const box = (await shellPill(page).boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
    }
  });

test('hosted Colab adopts the host bar and does not add another shortcut or controls', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/test/spa-links-browser.tsx';
    (await import(/* @vite-ignore */ fixture)).mountHostApp('/colab/', undefined, true);
  });
  await expect(page.locator('.tmt-ui-topbar')).toHaveCount(1);
  const menu = await openShellMenu(page);
  await expect(page.getByRole('group', { name: 'Theme', exact: true })).toHaveCount(1);
  // Without Remote's confirmed count the pairing line opens the host's Remote module, the same
  // target as the menu's Remote row.
  await expect(menu.locator('.tmt-ui-rail-pairing')).toHaveAttribute('href', '/remote/');
  await page.keyboard.press('Escape');
  await expect(
    page.locator('.remote-home-more, .remote-header-chip, .theme, .quick-switcher-control'),
  ).toHaveCount(0);
  await page.keyboard.press(await shortcut(page));
  await expect(dialog(page)).toHaveCount(0);
});

for (const theme of ['light', 'dark'] as const)
  test(`Colab navigation capture ${theme}`, async ({ page }) => {
    // Five former cases, each with the default 30 s budget.
    test.setTimeout(5 * 30_000);
    await page.emulateMedia({ colorScheme: theme });
    for (const width of [320, 390, 900, 901, 1440])
      await test.step(`${width}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await mount(page, 'page');
        await expect(shellPill(page)).toBeVisible();
        // More is the side rail's last control (Ben, 12-02), not the bar's.
        await expect(bar(page).getByRole('button', { name: 'More', exact: true })).toHaveCount(0);
        await expect(moreAction(page)).toBeVisible();
        await page.screenshot({ path: capturePath(`nav-colab-${width}-${theme}.png`) });
      });
  });
