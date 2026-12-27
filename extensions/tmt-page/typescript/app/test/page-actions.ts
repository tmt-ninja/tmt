import { expect, type Locator, type Page } from '@playwright/test';
import { chatRegion, commentsClose, commentsRegion } from './comments-region.js';

/** The page heading announces comment count and news even with More closed. */
export const COMMENTS_NAME = /^Comments(?: \(\d+\))?(?: · .*)?$/;
export const CHAT_NAME = /^Chat(?: · \d+ unconfirmed)?(?: · Unread)?$/;
export function commentsStatus(host: Page | Locator) {
  return host.locator('.page-header-actions:visible').getByRole('status', { name: COMMENTS_NAME });
}
/** Open the tool menu without dismissing a conversation that is already on screen. */
export async function toolAction(host: Page | Locator, name: RegExp) {
  const page = 'page' in host ? host.page() : host;
  const trigger = moreAction(host);
  if ((await trigger.getAttribute('aria-expanded')) !== 'true') await trigger.click();
  const item = page.getByRole('menuitem', { name });
  await expect(item).toBeVisible();
  return item;
}
export function commentsAction(host: Page | Locator) {
  return toolAction(host, /^Comments\b/);
}
export async function selectionAction(page: Page) {
  await moreAction(page).click();
  return page.getByRole('menuitemcheckbox', { name: 'Selection mode', exact: true });
}
export function chatAction(host: Page | Locator) {
  const opener = host.locator('.tmt-side-rail:visible').getByRole('button', { name: CHAT_NAME });
  return opener
    .or(host.locator('.tmt-side-panel:not([hidden]) .page-chat-back button:visible'))
    .first();
}
/** The side panel and the page's column stand still: a place read before that is one on the way. */
export async function sidePanelAtRest(page: Page) {
  await expect(page.locator('[data-side-panel-moving]')).toHaveCount(0);
}
/** The open drawer has come to its place. */
export async function drawerAtRest(page: Page) {
  const drawer = page.locator('.tmt-ui-drawer[open]');
  await drawer.waitFor();
  await drawer.evaluate((node) =>
    Promise.allSettled(node.getAnimations().map((animation) => animation.finished)),
  );
}
/** Opens a drawer from the page's menu, and is done once it stands: a press on a button that still
 * slides can end beside it, which is no click for the browser (#9547). */
export async function openDrawer(host: Page | Locator, name: string) {
  await (await pageAction(host, name)).click();
  await drawerAtRest('page' in host ? host.page() : host);
}
/** Opens Comments from the page's menu, and is done once the panel stands. */
export async function openComments(page: Page) {
  await (await pageAction(page, 'Comments')).click();
  await commentsRegion(page).waitFor();
  await sidePanelAtRest(page);
}
/** A fixture can keep a hidden earlier page beside the live one. */
export function moreAction(host: Page | Locator) {
  return host
    .locator('.page-header-actions:visible')
    .getByRole('button', { name: 'More', exact: true });
}

/** Start the browser fixture with the current All filter selected. */
export async function showResolvedOn(page: Page) {
  await page.addInitScript(() => localStorage.setItem('colab.comments.filter', 'all'));
}

/** The visible bar's buttons: the shared top bar where Colab is the shell's root, the module header
 * where a host's shell mounts Colab (the hosted mount keeps its own header). */
const BAR_BUTTONS = '.tmt-ui-topbar:visible button:visible, .tmt-ui-header:visible button:visible';

/** Every action starts from nothing open: a modal drawer is dismissed from its covered header, and
 * the non-modal Comments and Chat panels (which leave the header live) through their own Close.
 * True when something was open. */
export async function dismissOpen(host: Page | Locator): Promise<boolean> {
  const page = 'page' in host ? host.page() : host;
  const drawer = page.locator('.tmt-ui-drawer[open]');
  const comments = commentsRegion(page);
  const chat = chatRegion(page);
  const dismissDrawer = async () => {
    if ((await comments.isVisible()) || (await chat.isVisible())) {
      await commentsClose(page, 'empty').click();
      await page.locator('.tmt-side-panel:not([hidden])').waitFor({ state: 'detached' });
      await sidePanelAtRest(page);
      return;
    }
    // The first covered-header press dismisses only; the action needs a second press.
    const button = await page.locator(BAR_BUTTONS).first().boundingBox();
    if (!button) throw new Error('Open drawer has no visible header return target');
    await page.mouse.click(button.x + button.width / 2, button.y + button.height / 2);
    await drawer.waitFor({ state: 'hidden' });
  };
  const anythingOpen = async () =>
    (await drawer.isVisible()) || (await comments.isVisible()) || (await chat.isVisible());
  if (!(await anythingOpen())) return false;
  await dismissDrawer();
  return true;
}

/** Chat is in the right column. The heading owns Share and the More menu. */
export async function pageAction(host: Page | Locator, name: string): Promise<Locator> {
  const directName =
    name === 'Files' ? /^Files(?: \(\d+\)| \d+)?$/ : name === 'Agents' ? 'Agent status' : name;
  const page = 'page' in host ? host.page() : host;
  const header = host
    .locator('.page-header-actions:visible, .tmt-ui-header:visible:has(+ main .reader-status-row)')
    .first();
  await dismissOpen(host);
  if (name === 'Chat') {
    const action = chatAction(host);
    await action.waitFor();
    return action;
  }
  // A mounted opening header can precede the page header after reload.
  await header.waitFor();
  if (name === 'Share…' && (await header.locator('.page-share').count()))
    return header.getByRole('button', { name: 'Share', exact: true });
  const menu = 'More';
  // A shared modal menu aria-hides the background, including its own trigger.
  // The header is still physically visible; inspect its disclosure state without
  // forcing activation or treating the hidden background as an actionable target.
  const trigger = header.getByRole('button', {
    name: menu,
    exact: typeof menu === 'string',
    includeHidden: true,
  });
  if ((await trigger.getAttribute('aria-expanded')) !== 'true') {
    const previous = page
      .locator('.tmt-ui-menu-surface[open], [data-slot="dropdown-menu-content"]:visible')
      .first();
    if (await previous.isVisible()) {
      const button = await trigger.boundingBox();
      if (!button) throw new Error('Menu switch has no visible trigger');
      await page.mouse.click(button.x + button.width / 2, button.y + button.height / 2);
      await previous.waitFor({ state: 'hidden' });
    }
    try {
      await trigger.click({ timeout: 5_000 });
    } catch (error) {
      // A deep link such as `#t=` opens its drawer once the page has loaded, which can be after the
      // check above; dismiss that drawer and press again.
      if (!(await dismissOpen(host))) throw error;
      await trigger.click();
    }
  }
  return page.getByRole('menuitem', {
    name: name === 'Share…' ? /^Share…/ : name === 'Comments' ? /^Comments\b/ : directName,
    exact: name !== 'Share…',
  });
}

/** Open a shared reader's More menu and select a page action. */
export async function readerAction(page: Page, name: string) {
  await page.locator('.tmt-ui-header').getByRole('button', { name: 'More', exact: true }).click();
  return page.getByRole('menuitem', { name, exact: true });
}

/** Select through the shipped filter and arrows; no synthetic row, state injection or hidden UI. */
export async function chooseThreadFilter(
  page: Page,
  name: 'Open' | 'Needs you' | 'Resolved' | 'All',
) {
  const panel = commentsRegion(page);
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  await threadFilterItem(page, name).click();
}
/** A thread filter row: its name is the view and the count it holds (#6725). */
export const threadFilterItem = (page: Page, name: string) =>
  page.getByRole('menuitemradio', { name: new RegExp(`^${name} \\d+$`) });
async function walkDiscussion(page: Page, matches: () => Promise<boolean>) {
  await chooseThreadFilter(page, 'All');
  const panel = commentsRegion(page);
  // Comments opens to its cards (#7089): open the first, then walk with the caption's arrows.
  const list = panel.getByTestId('comments-list');
  if (await list.isVisible()) await list.locator('.tmt-thread-card').first().click();
  const position = panel.locator('.discussion-position');
  await expect(position).toBeVisible();
  const count = Number((await position.innerText()).split('/')[1].trim());
  if (!Number.isSafeInteger(count) || count < 1) throw new Error('Missing thread count');
  const previous = panel.getByRole('button', { name: 'Previous', exact: true });
  for (let index = 0; index < count && !(await previous.isDisabled()); index++)
    await previous.click();
  for (let index = 0; index < count; index++) {
    if (await matches()) return;
    const next = panel.getByRole('button', { name: 'Next', exact: true });
    if (await next.isDisabled()) break;
    await next.click();
  }
  throw new Error('Thread was not reachable through the discussion arrows');
}
export async function selectThread(page: Page, id: string | null) {
  if (!id) throw new Error('Missing thread ID');
  await walkDiscussion(
    page,
    async () =>
      (await commentsRegion(page).getByTestId('comments-panel').getAttribute('data-thread-id')) ===
      id,
  );
}
export async function selectDiscussion(page: Page, content: string | RegExp) {
  await walkDiscussion(page, async () => {
    const body = await commentsRegion(page).getByTestId('comments-panel').innerText();
    return typeof content === 'string' ? body.includes(content) : content.test(body);
  });
}

export function pendingDot(page: Page, count?: number) {
  const dot = page.locator('.page-header-actions:visible > .page-needs-dot');
  return count === undefined
    ? dot
    : dot.and(page.getByRole('status', { name: `Needs you (${count})`, exact: true }));
}
export async function openNeedsYou(page: Page, dot: Locator, key?: 'Enter' | 'ArrowDown') {
  await expect(dot).toBeVisible();
  const label = await dot.getAttribute('aria-label');
  if (!label) throw new Error('Missing pending count');
  if (key) await moreAction(page).press(key);
  else await moreAction(page).click();
  const command = page.getByRole('menuitem', { name: label, exact: true });
  await expect(command).toBeVisible();
  if (key) await command.press('Enter');
  else await command.click();
  await expect(page.locator('.needs-you-header-menu')).toBeVisible();
}
