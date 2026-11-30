import { expect, type Page } from '@playwright/test';

/** The bar's `tmt · <module>` pill, which opens the menu at every width (#7026). */
export const sideMenuOpener = (page: Page) => page.locator('.tmt-ui-shell-open').first();

/**
 * Opens the menu so a case can act on its rows (#7026). The pill floats the whole menu over the
 * page (a phone's fills the window) and focus goes to the current row; a pick, Escape or a press
 * outside closes it again, so a case opens it again after each.
 */
export async function openSideMenu(page: Page) {
  const shell = page.locator('.tmt-ui-shell').first();
  if ((await shell.getAttribute('data-nav-open')) !== null) return;
  await sideMenuOpener(page).click();
  await expect(shell).toHaveAttribute('data-nav-open', '');
}
