import { expect, type Page } from '@playwright/test';

/**
 * Opens the side menu so a case can act on its rows (#6997). A wide screen's side menu is always
 * the pill, whose head floats the whole rail over the page; a phone's button opens the drawer.
 * Either way focus goes to the current row, and a pick or a press outside closes it again, so a
 * case opens it again after each.
 */
export async function openSideMenu(page: Page) {
  const shell = page.locator('.tmt-ui-shell').first();
  if (await page.evaluate(() => matchMedia('(min-width: 901px)').matches)) {
    if ((await shell.getAttribute('data-rail-peek')) !== null) return;
    await page.locator('nav.tmt-ui-rail .tmt-ui-rail-toggle').first().click();
    await expect(shell).toHaveAttribute('data-rail-peek', '');
  } else {
    if ((await shell.getAttribute('data-drawer')) === 'open') return;
    await page.getByRole('button', { name: 'Open navigation', exact: true }).click();
    await expect(shell).toHaveAttribute('data-drawer', 'open');
  }
}

/** The control that opens the side menu: the pill's head on a wide screen, else the bar's button. */
export const sideMenuOpener = (page: Page, width: number) =>
  width > 900
    ? page.locator('nav.tmt-ui-rail .tmt-ui-rail-toggle').first()
    : page.getByRole('button', { name: 'Open navigation', exact: true });
