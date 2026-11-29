import { expect, type Locator, type Page } from '@playwright/test';

/** The home list, once the app has loaded the space. */
export const homeList = (page: Page) => page.locator('section.home');

/**
 * The list opens on All, but a remembered or linked tab may be another, so a spec that looks for a
 * page's row asks for All first.
 */
export async function showAllPages(page: Page) {
  const all = page.getByRole('tab', { name: /^All, \d+\+?$/ });
  await all.click();
  await expect(all).toHaveAttribute('aria-selected', 'true');
}

/** Open the shell's one child tree: the phone drawer, or the whole menu a wide screen floats from
 * the pill's head (#6997). A pick, a press outside or a dialog closes it, so a case opens it again
 * before it acts on the menu once more. */
export async function openModuleNavigation(page: Page, scope: Locator = page.locator('body')) {
  // The bar's `tmt · <module>` pill opens the menu at every width (#7026).
  const open = scope
    .getByRole('button', { name: /^tmt · / })
    .locator('visible=true')
    .first();
  await expect(open).toBeVisible();
  if ((await open.getAttribute('aria-expanded')) !== 'true') await open.click();
  const menu = scope.locator('.tmt-ui-rail-sub:visible');
  await expect(menu).toBeVisible();
  return menu;
}

/** Back through the same All pages row in the menu. */
export async function backToPageList(page: Page) {
  const menu = await openModuleNavigation(page);
  await menu.getByRole('link', { name: /^All pages(?: · .+)?$/ }).click();
}
