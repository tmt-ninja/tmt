import { sidePanelAtRest } from '../../test/page-actions.js';
import { expect, type Locator, type Page } from '@playwright/test';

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

/** Call it before the typing; what it returns waits until this device keeps `text`, all of it, for the
 * block. The page says so for its newest draft only, and letters come one by one: the first word of it
 * can be about the first letter alone (#9776). */
export async function keptText(page: Page, id: string) {
  await page.evaluate((id) => {
    const kept = ((window as Window & { keptText?: Record<string, string> }).keptText ??= {});
    window.addEventListener('colab:block-draft-durable', (event) => {
      if ((event as CustomEvent<{ id: string }>).detail.id !== id) return;
      const block = document.querySelector(`[data-block-id="${id}"] [contenteditable="true"]`);
      kept[id] = block?.textContent ?? '';
    });
  }, id);
  return (text: string) =>
    expect
      .poll(
        () =>
          page.evaluate(
            (id) => (window as Window & { keptText?: Record<string, string> }).keptText?.[id],
            id,
          ),
        { timeout: 30_000 },
      )
      .toBe(text);
}

export async function selectBlockByFocus(block: Locator) {
  await block.focus();
  await expect(block).toBeFocused();
  await expect(block).toHaveAttribute('data-selected', '');
}
