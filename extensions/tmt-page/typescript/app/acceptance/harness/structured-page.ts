import { sidePanelAtRest } from '../../test/page-actions.js';
import { expect, type Locator } from '@playwright/test';

/** A new thread's window (m3's card, #7089) shows, and its history region carries the name that
 * assistive technology reads. That region is still empty, so it has no box of its own to be
 * visible: the window is what shows. */
export async function expectNewWindow(window: Locator, name: string) {
  await expect(window).toBeVisible();
  await expect(window.getByRole('region', { name, exact: true })).toHaveCount(1);
  await sidePanelAtRest(window.page());
}

/** The platform's key to the end of a block's text, past every line: a click puts the caret where
 * it lands (#6742), so a case that types at the end goes there first. */
export const textEnd = process.platform === 'darwin' ? 'Meta+ArrowDown' : 'Control+End';

export async function selectBlockByFocus(block: Locator) {
  await block.focus();
  await expect(block).toBeFocused();
  await expect(block).toHaveAttribute('data-selected', '');
}
