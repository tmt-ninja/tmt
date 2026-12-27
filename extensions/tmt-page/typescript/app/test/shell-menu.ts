import { expect, type Locator, type Page } from '@playwright/test';
import { dismissOpen } from './page-actions.js';

/** The bar's `tmt · <module>` pill: it opens the whole menu at every width (#7026). A scrolled page
 * joins its identity into it (#7121, #7148), which names it `TMT menu · <page> · …`. */
export function shellPill(page: Page) {
  return page
    .getByRole('button', { name: /^(?:tmt|TMT menu) · / })
    .locator('visible=true')
    .first();
}

/** Open the pill's menu (once) and return it. */
export async function openShellMenu(page: Page) {
  const pill = shellPill(page);
  await expect(pill).toBeVisible();
  if ((await pill.getAttribute('aria-expanded')) !== 'true') await pill.click();
  const menu = page.locator('nav.tmt-ui-rail:visible');
  await expect(menu).toBeVisible();
  return menu;
}

/** The menu's Search field, with the menu open. */
export async function menuSearch(page: Page) {
  return (await openShellMenu(page)).getByRole('button', { name: 'Search TMT', exact: true });
}

/** Choose Light, Auto or Dark in the menu's foot, then close the menu so the page takes presses. As
 * a page action did, it starts from nothing open: an open drawer or panel would cover the pill. */
export async function chooseTheme(host: Page | Locator, choice: 'Light' | 'Auto' | 'Dark') {
  const page = 'page' in host ? host.page() : host;
  await dismissOpen(host);
  const menu = await openShellMenu(page);
  const button = menu
    .locator('.tmt-ui-rail-theme')
    .getByRole('button', { name: choice, exact: true });
  await button.click();
  await expect(button).toHaveAttribute('aria-pressed', 'true');
  await page.keyboard.press('Escape');
  await expect(menu).toBeHidden();
}
