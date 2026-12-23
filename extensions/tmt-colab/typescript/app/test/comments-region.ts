import { expect, type Locator, type Page } from '@playwright/test';

/** The Comments tab of the side panel while it shows (#7026): its caption (position, filter,
 * arrows) and its body. Closed or on the Chat tab, it stays mounted and hidden. Every spec reaches it
 * through here, so a change of container is one edit. */
const sidePanel = '.tmt-side-panel:not([hidden])';
const tab = (name: 'comments' | 'chat') =>
  `${sidePanel} [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="${name}"])`;
const commentsSelector = tab('comments');

export function commentsRegion(page: Page): Locator {
  return page.locator(commentsSelector);
}

/** The canonical saved-thread view within the visible Comments tab. */
export function discussionThread(page: Page): Locator {
  return commentsRegion(page)
    .locator('[data-testid="comments-panel"][data-view="discussion"]:not([hidden])')
    .getByTestId('comment-thread');
}

export function backToComments(page: Page): Locator {
  return commentsRegion(page).getByRole('button', { name: 'Back to comments', exact: true });
}

/** The Chat tab of the side panel while it shows. */
export function chatRegion(page: Page): Locator {
  return page.locator(tab('chat'));
}

/** The control that closes the side panel; one Close serves both tabs. */
export function commentsClose(page: Page, _view: 'empty' | 'discussion'): Locator {
  return page.locator(sidePanel).getByRole('button', { name: 'Close (Esc)', exact: true });
}

/** Whichever surface is open: a modal drawer, or a tab of the side panel. Use it for "no panel is
 * open" and for specs that open a panel by name; use `commentsRegion` when the spec means Comments. */
export function openPanel(page: Page): Locator {
  return page.locator(`.tmt-ui-drawer[open], ${tab('chat')}, ${commentsSelector}`);
}

/** A long list draws only the cards near its viewport (#8490). This says the list holds `count`
 * threads and brings its last ones, the oldest, into it. */
export async function showLastCards(page: Page, count: number): Promise<void> {
  const list = commentsRegion(page).getByTestId('comments-list');
  const first = list.locator('li[aria-posinset="1"]');
  await expect(first).toHaveAttribute('aria-setsize', String(count));
  await first.locator('.tmt-thread-card').press('End');
  await expect(list.locator(`li[aria-posinset="${count}"] .tmt-thread-card`)).toBeFocused();
}

/** Comments opens to its thread cards (m3, #7089); this opens the card that quotes `quote`, or the
 * first card, and returns once the thread's view shows. */
export async function openCard(page: Page, quote?: string | RegExp): Promise<Locator> {
  const region = commentsRegion(page);
  const cards = region.getByTestId('comments-list').locator('.tmt-thread-card');
  await (quote === undefined ? cards.first() : cards.filter({ hasText: quote }).first()).click();
  const view = region.getByTestId('comments-panel');
  await view.waitFor();
  return view;
}
