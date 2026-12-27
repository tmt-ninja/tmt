import { expect, test, type Page } from '@playwright/test';
import type { GuestFixture } from '../test/guest-browser.js';
import { reviewScreenshot } from './captures.js';
import { servePageRuntime } from './page-runtime.js';

/** One guest on one shared page (#8764): the owner's share dialog, and what the guest sees. */
declare global {
  interface Window {
    guestPage: GuestFixture;
    guestCalls: string[];
    shareCalls: string[];
    guestJoins(): void;
  }
}
const at = (n: number) => `40000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const [INTRO, TODO, HTML, CARD, VIEW, BUNDLE, LINK, QUESTION, LAST, ANSWERED, OWN] = [
  2, 3, 4, 5, 7, 8, 9, 10, 12, 13, 14,
].map(at) as [string, ...string[]];
const LOOKS = [1440, 390].flatMap((width) =>
  (['light', 'dark'] as const).map((theme) => ({ width, theme })),
);
async function open(page: Page, url: string, { width = 1440, theme = 'light' } = {}) {
  await page.setViewportSize({ width, height: 900 });
  await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
  await page.goto(url);
  await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
}
const share = (page: Page, state: string, look = {}) =>
  open(page, `/test/command-browser.html?share-copy&guest=${state}`, look);
const guest = (page: Page, query = '', look = {}) =>
  open(page, `/test/guest-browser.html?${query}`, look);
const links = (page: Page) => page.getByRole('region', { name: 'Share with a link' });
const shares = (page: Page, state: string, look = {}) =>
  open(page, `/test/command-browser.html?share-copy&shares=${state}`, look);
const shareCalls = (page: Page) => page.evaluate(() => window.shareCalls);
const people = (page: Page) => page.getByRole('region', { name: 'People' });
const block = (page: Page, id: string) => page.locator(`[data-block-id="${id}"]`);
const fits = (page: Page) =>
  page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);
/** Selects a block and opens its menu from the keyboard. */
async function menu(page: Page, id: string) {
  await block(page, id).hover();
  await page.locator('[data-grip]').first().click();
  return page.getByRole('menu', { name: 'Block actions' });
}

// A block with HTML draws in a frame that takes the built runtime.
test.beforeEach(({ page }) => servePageRuntime(page));

test.describe('share dialog', () => {
  test('invites, cancels and invites again', async ({ page }) => {
    await share(page, 'empty');
    const section = people(page);
    await expect(section).toContainText('They cannot talk to your agents.');
    await expect(section.getByRole('button', { name: 'Create invite link' })).toBeDisabled();
    await section.getByLabel('Name').fill('  Sam  ');
    await section.getByRole('button', { name: 'Create invite link' }).click();
    await expect(section.getByText('Not opened yet.')).toBeVisible();
    await expect(section.getByRole('textbox', { name: 'Share link' })).toHaveValue(/\/join#k{43}$/);
    await section.getByRole('button', { name: 'Cancel invite' }).click();
    await expect(section.getByLabel('Name')).toHaveValue('');
    await expect(section.getByRole('textbox', { name: 'Share link' })).toHaveCount(0);
    expect(await page.evaluate(() => window.guestCalls)).toEqual(['invite Sam', 'remove']);
  });

  test('asks before it removes someone who joined', async ({ page }) => {
    await share(page, 'joined');
    const section = people(page);
    await section.getByRole('button', { name: 'Remove…' }).click();
    await section.getByRole('button', { name: 'Keep' }).click();
    expect(await page.evaluate(() => window.guestCalls)).toEqual([]);
    await section.getByRole('button', { name: 'Remove…' }).click();
    await section.getByRole('button', { name: 'Remove', exact: true }).click();
    await expect(section.getByText('Sam')).toHaveCount(0);
    await expect(section.getByRole('status')).toHaveText(
      'Access has ended. The clean-up of their sign-in is still running.',
    );
  });

  test('a lost answer shows who is listed, and a refusal says nothing changed', async ({
    page,
  }) => {
    await share(page, 'lost');
    await people(page).getByLabel('Name').fill('Sam');
    await people(page).getByRole('button', { name: 'Create invite link' }).click();
    await expect(people(page).getByRole('alert')).toContainText('Check who is listed');
    await expect(people(page).getByText('Not opened yet.')).toBeVisible();
    await share(page, 'refused');
    await people(page).getByLabel('Name').fill('Sam');
    await people(page).getByRole('button', { name: 'Create invite link' }).click();
    await expect(people(page).getByRole('alert')).toContainText('nothing changed');
    await expect(people(page).getByLabel('Name')).toHaveValue('Sam');
  });

  test('a space without guests has no such section', async ({ page }) => {
    await open(page, '/test/command-browser.html?share-copy');
    await expect(page.getByRole('heading', { name: 'Sharing', exact: true })).toBeVisible();
    await expect(people(page)).toHaveCount(0);
  });
});

/** The work that the fixture's serve goes on with is done. */
const through = (page: Page) =>
  page.evaluate(() => (window as unknown as { shareThrough(): void }).shareThrough());

/** A clipboard of this page alone: the real one can be the computer's. */
const ownClipboard = (page: Page) =>
  page.addInitScript(() =>
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => Object.assign(window, { copied: text }) },
    }),
  );

test.describe('share by link', () => {
  test('shares, copies a link, adds an agent, ends a link and stops', async ({ page }) => {
    await ownClipboard(page);
    await shares(page, 'none');
    const section = links(page);
    await expect(section).toContainText('1 page, 3 pictures, 2 files, 14 MB');
    // The older ways to share come right after it, under names of their own.
    await expect(page.getByRole('dialog').getByRole('heading', { level: 3 })).toHaveText([
      'Share with a link',
      'Paired devices and older links',
      'Older sharing links',
      'Retention and lifecycle',
    ]);
    await section.getByRole('button', { name: 'Workspace' }).click();
    await page.getByRole('menuitemradio', { name: /Work · 127/ }).click();
    await section.getByRole('button', { name: 'Share page' }).click();
    await expect(section).toContainText('Shared in Work.');
    await expect(section.getByRole('listitem')).toHaveCount(2);
    // No address is on the screen before or after it is copied.
    await section.getByRole('button', { name: 'Copy: Link to edit' }).click();
    await expect(section.getByRole('status')).toHaveText('The address is on the clipboard.');
    // The button was off during the request; the focus is there again, so that Escape closes.
    await expect(section.getByRole('button', { name: 'Copy: Link to edit' })).toBeFocused();
    expect(await page.evaluate(() => (window as unknown as { copied: string }).copied)).toMatch(
      /#1{43}$/,
    );
    await expect(page.locator('body')).not.toContainText('1'.repeat(43));

    await section.getByRole('button', { name: 'New link' }).click();
    await page.getByRole('menuitemradio', { name: 'Agent (MCP), can view' }).click();
    await expect(section.getByRole('button', { name: 'Make link' })).toBeDisabled();
    await section.getByLabel('Name of the agent').fill(' Scout ');
    await section.getByRole('button', { name: 'Make link' }).click();
    await expect(section.getByRole('listitem')).toHaveCount(3);
    await expect(section.getByRole('listitem').last()).toContainText('Scout');

    await section.getByRole('button', { name: 'End: Link to view' }).click();
    await section.getByRole('button', { name: 'Keep' }).click();
    await expect(section.getByRole('listitem')).toHaveCount(3);
    await section.getByRole('button', { name: 'End: Link to view' }).click();
    await section.getByRole('button', { name: 'End link' }).click();
    await expect(section.getByRole('listitem')).toHaveCount(2);

    await section.getByRole('button', { name: 'Stop sharing…' }).click();
    await section.getByRole('button', { name: 'Stop sharing', exact: true }).click();
    await expect(section.getByRole('link', { name: 'Open that page' })).toHaveAttribute(
      'href',
      /\/page\/5{8}-/,
    );
    await expect(section.getByRole('link', { name: 'Open comments' })).toHaveAttribute(
      'href',
      /\/page\/6{8}-/,
    );
    await expect(section.getByRole('button', { name: 'Share page' })).toBeVisible();
    await expect(section).toBeFocused();
    expect(await shareCalls(page)).toEqual([
      'start Work',
      'copy',
      'add mcp view Scout',
      'end',
      'stop',
    ]);
  });

  test('shows the address when the clipboard does not take it', async ({ page }) => {
    await shares(page, 'shared');
    await page.evaluate(() => {
      navigator.clipboard.writeText = () => Promise.reject(new Error('no'));
    });
    await links(page).getByRole('button', { name: 'Copy: Link to view' }).click();
    await expect(links(page).getByRole('textbox')).toHaveValue(/#2{43}$/);
  });

  test('shares nothing while a file is missing', async ({ page }) => {
    await shares(page, 'missing');
    await expect(links(page).getByRole('alert')).toContainText('plan.pdf is not on this computer');
    await expect(links(page).getByRole('button', { name: 'Share page' })).toBeDisabled();
  });

  test('says what is so after a refusal and after a lost answer', async ({ page }) => {
    await shares(page, 'refused');
    await links(page).getByRole('button', { name: 'Share page' }).click();
    await expect(links(page).getByRole('alert')).toContainText('nothing was changed');
    await expect(links(page).getByRole('button', { name: 'Share page' })).toBeVisible();
    await shares(page, 'large');
    await links(page).getByRole('button', { name: 'Share page' }).click();
    await expect(links(page).getByRole('alert')).toContainText('too large to share');
    await shares(page, 'lost');
    await links(page).getByRole('button', { name: 'Share page' }).click();
    await expect(links(page).getByRole('alert')).toContainText('No clear answer');
    await expect(links(page).getByRole('listitem')).toHaveCount(2);
  });

  test('names the size and the limit of a hosted workspace before anything is sent', async ({
    page,
  }) => {
    const pick = async (state: string) => {
      await shares(page, state);
      // The local workspace takes the page, and has no such limit.
      await expect(links(page)).not.toContainText('at most');
      await expect(links(page).getByRole('button', { name: 'Share page' })).toBeEnabled();
      await links(page).getByRole('button', { name: 'Workspace' }).click();
      await page.getByRole('menuitemradio', { name: /Trial/ }).click();
    };
    await pick('hosted-large');
    await expect(links(page).getByRole('alert')).toContainText('Trial takes at most');
    await expect(links(page).getByRole('button', { name: 'Share page' })).toBeDisabled();
    expect(await shareCalls(page)).toEqual([]);
    for (const [state, reason] of [
      ['hosted-daily', /Try again after \w{3}\u00a0\d+:00\u00a0[AP]M\. /],
      ['hosted-shut', 'is shut down'],
    ] as const) {
      await pick(state);
      await expect(links(page)).toContainText(/ of at most .* of text/);
      await links(page).getByRole('button', { name: 'Share page' }).click();
      await expect(links(page).getByRole('alert')).toContainText(reason);
    }
  });

  test('has no link to make for a page that opens by signing in', async ({ page }) => {
    await ownClipboard(page);
    await shares(page, 'hosted-shared');
    const copy = links(page).getByRole('button', { name: 'Copy: Only you, signed in Robin' });
    await copy.click();
    await expect(links(page).getByRole('status')).toContainText('The address is on the clipboard.');
    expect(await page.evaluate(() => (window as unknown as { copied: string }).copied)).toBe(
      'https://pages.example.dev/P',
    );
    await expect(links(page).getByRole('button', { name: /^(Make link|End)/ })).toHaveCount(0);
    await page.evaluate(() => {
      navigator.clipboard.writeText = () => Promise.reject(new Error('no'));
    });
    await copy.click();
    await expect(links(page).getByRole('textbox')).toHaveCount(1);
  });

  test('says that an end was not confirmed, and asks again only when told to', async ({ page }) => {
    await shares(page, 'stop-unsure');
    await links(page).getByRole('button', { name: 'End: Link to view' }).click();
    await links(page).getByRole('button', { name: 'End link' }).click();
    await expect(links(page).getByRole('alert')).toContainText('it may still open');
    await expect(links(page).getByRole('listitem')).toHaveCount(3);
    await links(page).getByRole('button', { name: 'Stop sharing…' }).click();
    await links(page).getByRole('button', { name: 'Stop sharing', exact: true }).click();
    await expect(links(page).getByRole('alert')).toContainText('This page stays read-only');
    await expect(links(page).getByRole('listitem')).toHaveCount(3);
    expect(await shareCalls(page)).toEqual(['end', 'stop']);
  });

  test('says why it could not stop, and stops the next time', async ({ page }) => {
    const stop = async () => {
      await links(page).getByRole('button', { name: 'Stop sharing…' }).click();
      await links(page).getByRole('button', { name: 'Stop sharing', exact: true }).click();
    };
    await shares(page, 'stop-full');
    await stop();
    await expect(links(page).getByRole('alert')).toContainText('Delete pages with files');
    await shares(page, 'stop-lost');
    await stop();
    await expect(links(page).getByRole('alert')).toContainText('does not have the page');
    await shares(page, 'stop-slow');
    await stop();
    // It goes on by itself sixty times, and then with the next press.
    await expect(links(page).getByRole('alert')).toContainText('Nothing is lost');
    expect(await shareCalls(page)).toHaveLength(60);
    await stop();
    await expect(links(page).getByText('Sharing has stopped.')).toBeVisible();
    // An earlier share of the page did not end with it.
    await expect(links(page).getByRole('status')).toContainText('An earlier link of this page');
  });

  test('says that the online copy is left when the page is home', async ({ page }, info) => {
    for (const width of [1440, 390]) {
      await shares(page, 'stop-undeleted', { width });
      await links(page).getByRole('button', { name: 'Stop sharing…' }).click();
      await links(page).getByRole('button', { name: 'Stop sharing', exact: true }).click();
      const said = links(page).getByRole('status');
      await expect(said).toContainText('The online copy is not deleted yet.');
      await expect(said).toContainText('tmt page share stop PAGE');
      await expect(links(page).getByRole('alert')).toHaveCount(0);
      await expect(links(page).getByRole('button', { name: 'Share page' })).toBeVisible();
      expect(await fits(page)).toBe(true);
      await page.screenshot({ path: info.outputPath(`undeleted-${width}.png`) });
    }
  });

  test('a long share says that it goes on, and Escape closes the dialog', async ({ page }) => {
    await shares(page, 'long');
    await links(page).getByRole('button', { name: 'Share page' }).click();
    await expect(links(page).getByRole('status')).toContainText('You can close this dialog');
    await expect(links(page).getByRole('button', { name: 'Sharing…' })).toBeDisabled();
    await expect(links(page).getByRole('alert')).toHaveCount(0);
    await expect.poll(async () => (await shareCalls(page)).length).toBeGreaterThan(2);
    await page.keyboard.press('Escape');
    await expect.poll(() => page.evaluate(() => 'dialogClosed' in window)).toBe(true);
    await through(page);
    await expect(links(page).getByRole('listitem')).toHaveCount(2);
    await expect(links(page).getByRole('status')).toHaveText('');
  });

  test('a dialog opened meanwhile waits for the same work', async ({ page }) => {
    for (const [state, calls, end] of [
      // A start asked again could share the page anew, so it is only watched.
      ['working', [], 'Shared in Home.'],
      ['working-stop', ['stop'], 'Sharing has stopped.'],
    ] as const) {
      await shares(page, state);
      await expect(links(page).getByRole('status')).toContainText('it goes on');
      // The half-shared page offers nothing to press.
      await expect(links(page).getByRole('button')).toHaveCount(0);
      await expect(links(page)).not.toContainText('No link is open');
      await through(page);
      await expect(links(page)).toContainText(end);
      expect(new Set(await shareCalls(page))).toEqual(new Set(calls));
    }
  });

  test('an open dialog sees that a command stopped the sharing', async ({ page }) => {
    await shares(page, 'shared');
    await expect(links(page)).toContainText('Shared in Home.');
    await page.evaluate(() => (window as unknown as { shareStopped(): void }).shareStopped());
    await expect(links(page).getByRole('button', { name: 'Share page' })).toBeVisible({
      timeout: 8000,
    });
    await expect(links(page).getByRole('listitem')).toHaveCount(0);
    await expect(links(page).getByRole('alert')).toHaveCount(0);
  });

  test('changes nothing while the workspace is away, and offers a stop again', async ({ page }) => {
    await shares(page, 'away');
    await expect(links(page)).toContainText('Home does not answer.');
    await expect(links(page)).toContainText('--keep-local');
    await expect(links(page).getByRole('button', { name: 'Stop sharing…' })).toBeDisabled();
    await expect(links(page).getByRole('button', { name: 'End: Link to edit' })).toBeDisabled();
    await links(page).getByRole('button', { name: 'Try again' }).click();
    await expect(links(page).getByRole('button', { name: 'Stop sharing…' })).toBeEnabled();
    // The button is gone, and the focus stays in the dialog, so that Escape closes it.
    await expect(links(page)).toBeFocused();
    await shares(page, 'closed');
    await expect(links(page)).toContainText('The shared page is still in Home.');
    await expect(links(page).getByRole('button', { name: 'Stop sharing…' })).toBeEnabled();
  });

  test('a Colab that cannot share says nothing of it', async ({ page }) => {
    await share(page, 'empty');
    await expect(people(page)).toBeVisible();
    await expect(links(page)).toHaveCount(0);
  });
});

test.describe('guest page', () => {
  test('edits the page and sees the owner’s change', async ({ page }) => {
    await guest(page);
    await block(page, INTRO).getByText('The new sign-up flow').click();
    await page.keyboard.press('End');
    await page.keyboard.type(' Thanks.');
    await expect
      .poll(() => page.evaluate((id) => window.guestPage.text(id), INTRO))
      .toContain('Thanks.');
    await page.evaluate(
      (id) => window.guestPage.owner([{ op: 'props', id, set: { checked: true }, unset: [] }]),
      TODO,
    );
    await expect(block(page, TODO).getByRole('checkbox')).toBeChecked();
  });

  test('the last letters go out at once when the tab closes', async ({ page }) => {
    await page.clock.install();
    await guest(page);
    await block(page, INTRO).getByText('The new sign-up flow').click();
    await page.keyboard.press('End');
    await page.clock.pauseAt(Date.now() + 60_000);
    const text = () => page.evaluate((id) => window.guestPage.text(id), INTRO);
    await page.keyboard.type(' Than');
    await page.clock.runFor(1000);
    expect(await text()).toContain(' Than');
    await page.keyboard.type('ks.');
    expect(await text()).not.toContain('Thanks.');
    await page.evaluate(() => dispatchEvent(new Event('pagehide')));
    // Less than the rest that typing waits for.
    await page.clock.runFor(150);
    expect(await text()).toContain('Thanks.');
  });

  test('offers only moving for a block with HTML, and says so for a key', async ({ page }) => {
    await guest(page, 'html');
    for (const id of [HTML, CARD]) {
      const actions = await menu(page, id);
      await expect(actions.getByRole('menuitem', { name: /^Move up/ })).toBeVisible();
      await expect(actions.getByRole('menuitem', { name: /^Move down/ })).toBeVisible();
      await expect(actions.getByRole('menuitem', { name: /^Delete/ })).toHaveCount(0);
      await expect(actions.getByRole('menuitem', { name: /^Duplicate/ })).toHaveCount(0);
      await page.keyboard.press('Escape');
      await page.keyboard.press('Delete');
      await expect(
        page.getByText('You can move this block, but not copy or delete it.'),
      ).toBeVisible();
      expect(await page.evaluate((one) => window.guestPage.deleted(one), id)).toBe(false);
    }
    expect(await page.evaluate(() => window.guestPage.sent.length)).toBe(0);
    await (await menu(page, HTML)).getByRole('menuitem', { name: /^Move down/ }).click();
    await expect.poll(() => page.evaluate(() => window.guestPage.sent[0]?.[0]?.op)).toBe('move');
  });

  test('a paste over blocks that only move does not say to delete them', async ({ page }) => {
    await guest(page, 'html');
    await block(page, TODO).getByText('Read the summary').click();
    await page.keyboard.press('Escape');
    // The HTML, the card, the HTML in the card and the last text.
    for (let n = 0; n < 4; n++) await page.keyboard.press('Shift+ArrowDown');
    await page.evaluate(() => {
      const data = new DataTransfer();
      data.setData('text/plain', 'New words.');
      document.activeElement!.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
      );
    });
    await expect(page.getByText('New words.', { exact: true })).toBeVisible();
    for (const id of [TODO, LAST]) await expect(block(page, id)).toHaveCount(0);
    for (const id of [HTML, CARD]) await expect(block(page, id)).toBeVisible();
    await expect(
      page.getByText('2 blocks stay: the clipboard holds only text and tables.', { exact: true }),
    ).toBeVisible();
  });

  test('deletes a text block and brings it back', async ({ page }) => {
    await guest(page);
    await (await menu(page, LAST)).getByRole('menuitem', { name: /^Delete/ }).click();
    await expect(block(page, LAST)).toHaveCount(0);
    await page.getByRole('button', { name: /^Undo/ }).click();
    await expect(block(page, LAST)).toContainText('Numbers follow on Friday.');
  });

  test('a paste with a file keeps its text and says the file was not added', async ({ page }) => {
    await guest(page);
    await block(page, LAST).getByText('Numbers follow').click();
    await page.keyboard.press('End');
    await page.evaluate(() => {
      const data = new DataTransfer();
      data.items.add(new File(['x'], 'a.png', { type: 'image/png' }));
      data.setData('text/plain', ' Pasted words.');
      document.activeElement!.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
      );
    });
    await expect(
      page.getByText('Files cannot be added to this page now, so nothing was added.'),
    ).toBeVisible();
    await expect
      .poll(() => page.evaluate((id) => window.guestPage.text(id), LAST))
      .toBe('Numbers follow on Friday. Pasted words.');
  });

  test('a block that names another page shows only what it stores', async ({ page }) => {
    const asked: string[] = [];
    page.on('request', (request) => {
      if (/\/api\//.test(request.url())) asked.push(request.url());
    });
    await guest(page, 'others');
    await expect(block(page, VIEW).locator('.guest-list-closed')).toHaveText(
      'Only the page’s owner sees this list.',
    );
    await expect(block(page, VIEW)).not.toContainText(/Group by|Columns/);
    await expect(block(page, BUNDLE)).toBeVisible();
    await expect(block(page, LINK)).toContainText('See the plan');
    await reviewScreenshot(page, 'guest-other-pages.png');
    expect(asked).toEqual([]);
  });

  test('a block with HTML in the space’s own design says that the design is not shared', async ({
    page,
  }) => {
    await guest(page, 'others');
    await block(page, OWN).scrollIntoViewIfNeeded();
    await expect(block(page, OWN).frameLocator('iframe').getByRole('alert')).toHaveText(
      'This page uses a design system that is not included in the share.',
    );
  });

  test('a question and a work item only move, and no new question is offered', async ({ page }) => {
    await guest(page, 'others');
    for (const id of [QUESTION, BUNDLE]) {
      const actions = await menu(page, id);
      await expect(actions.getByRole('menuitem', { name: /^Move up/ })).toBeVisible();
      for (const name of [/^Delete/, /^Duplicate/, /^Edit question/])
        await expect(actions.getByRole('menuitem', { name })).toHaveCount(0);
      await page.keyboard.press('Escape');
    }
    await expect(block(page, QUESTION)).toContainText('Ship on Friday?');
    await expect(block(page, QUESTION)).toContainText('Only the page’s owner answers this.');
    await expect(block(page, QUESTION).getByRole('listitem')).toHaveText(['Yes', 'No']);
    await expect(block(page, ANSWERED)).toContainText('Answered by the page’s owner');
    await expect(block(page, ANSWERED).locator('.guest-question-answer')).toHaveText('Sam');
    for (const id of [QUESTION, ANSWERED])
      await expect(
        block(page, id).locator('input, textarea, [contenteditable="true"]'),
      ).toHaveCount(0);
    await block(page, LAST).getByText('Numbers follow').click();
    await page.keyboard.press('End');
    await page.keyboard.press('Enter');
    await page.keyboard.type('/');
    await expect(page.locator('#block-insert-heading')).toBeVisible();
    await expect(page.locator('#block-insert-question')).toHaveCount(0);
  });

  test('the bar names the page alone, and keeps the name while it reconnects', async ({ page }) => {
    await guest(page, '', { width: 390 });
    const bar = page.getByRole('banner');
    await expect(bar).not.toContainText('Work');
    await page.evaluate(() => window.guestPage.held(true));
    const note = bar.getByRole('status').getByText('Reconnecting…');
    await expect(note).toBeVisible();
    expect(await note.evaluate((node) => node.getBoundingClientRect().width)).toBeGreaterThan(40);
    const title = bar.getByText('Product weekly');
    expect(await title.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    expect(await fits(page)).toBe(true);
  });

  test('the comments button ends with its label', async ({ page }) => {
    await guest(page, 'comments');
    const button = page.getByRole('button', { name: 'Comments (1)' });
    const space = await button.evaluate((node) => {
      const [outer, label] = [node, node.lastElementChild!].map((part) =>
        part.getBoundingClientRect(),
      );
      return [
        node.firstElementChild!.getBoundingClientRect().left - outer!.left,
        outer!.right - label!.right,
      ];
    });
    expect(Math.abs(space[0]! - space[1]!)).toBeLessThan(1);
  });

  test('an address to view offers nothing to change or write', async ({ page }) => {
    await guest(page, 'view&comments');
    await expect(page.getByRole('banner')).toContainText('View only');
    await block(page, INTRO).click();
    await page.keyboard.type('No');
    await expect(block(page, INTRO)).not.toContainText('No');
    await expect(page.locator('[contenteditable=true]')).toHaveCount(0);
    await expect(page.locator('[data-grip]')).toHaveCount(0);
    await page.getByRole('button', { name: 'Comments (1)' }).click();
    await page.getByRole('button', { name: /a tenth of visitors/ }).click();
    await expect(page.getByText('I would write 10%.')).toBeVisible();
    await expect(page.getByRole('combobox', { name: 'Message' })).toHaveCount(0);
  });

  test('asks for a name with the first comment, and keeps it', async ({ page }) => {
    await guest(page, 'comments&name=');
    await page.getByRole('button', { name: 'Comments (1)' }).click();
    await page.getByRole('button', { name: /a tenth of visitors/ }).click();
    await page.getByRole('combobox', { name: 'Message' }).fill('Fine.');
    await expect(page.getByRole('button', { name: 'Send comment' })).toBeDisabled();
    await page.getByLabel('Your name, shown with your comments').fill('Kim');
    await page.getByRole('button', { name: 'Send comment' }).click();
    await expect(page.getByTestId('comment-entry')).toHaveCount(3);
    await expect(page.getByText('Commenting as Kim')).toBeVisible();
    await page.getByRole('button', { name: 'Change', exact: true }).click();
    await expect(page.getByLabel('Your name, shown with your comments')).toHaveValue('Kim');
  });

  test('code on the page cannot read the address', async ({ page }) => {
    const secret = 'S3cretOfThisTab'.padEnd(43, 'x');
    await guest(page, `html&spy#${secret}`);
    expect(page.url()).toContain(secret);
    const found = block(page, HTML).frameLocator('iframe').locator('#found');
    await expect(found).toContainText('done own=');
    const said = await found.textContent();
    expect(said).toContain('parent refused');
    expect(said).toContain('top refused');
    expect(said).not.toContain('S3cretOfThisTab');
  });

  test('comments on a block, and answers in a thread', async ({ page }) => {
    await guest(page, 'comments');
    await page.getByRole('button', { name: 'Comments (1)' }).click();
    await page.getByRole('button', { name: /a tenth of visitors/ }).click();
    await expect(page.getByText('I would write 10%.')).toBeVisible();
    await expect(page.locator('.discussion-quote')).toContainText('live for a tenth of visitors');
    const ends = await page
      .locator('.guest-thread time')
      .evaluateAll((all) => all.map((time) => Math.round(time.getBoundingClientRect().right)));
    expect(ends.length).toBe(3);
    expect(new Set(ends).size).toBe(1);
    await page.getByRole('combobox', { name: 'Message' }).fill('Or “one in ten”.');
    await page.getByRole('button', { name: 'Send comment' }).click();
    await expect(page.getByTestId('comment-entry')).toHaveCount(3);
    await (await menu(page, LAST)).getByRole('menuitem', { name: /^Comment/ }).click();
    await page.getByRole('combobox', { name: 'Message' }).fill('Which Friday?');
    await page.getByRole('button', { name: 'Send comment' }).click();
    await expect(page.getByTestId('comment-entry')).toHaveCount(1);
    await expect(page.getByRole('button', { name: 'Comments (2)' })).toBeVisible();
  });

  for (const width of [1440, 390])
    test(`comments on the words that are selected (${width})`, async ({ page }) => {
      await guest(page, '', { width });
      const intro = block(page, INTRO);
      // From the keyboard: "The new", then Tab to the control beside it.
      await intro.getByText('The new sign-up').click({ position: { x: 4, y: 8 } });
      await page.keyboard.press('Home');
      for (let n = 0; n < 7; n++) await page.keyboard.press('Shift+ArrowRight');
      const annotate = page.getByTestId('selection-ask').getByRole('button');
      await expect(annotate).toBeVisible();
      expect(await fits(page)).toBe(true);
      await reviewScreenshot(page, `guest-selecting-${width}.png`);
      await page.keyboard.press('Tab');
      await expect(annotate).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(page.locator('.annotation-quote')).toHaveText('The new');
      await reviewScreenshot(page, `guest-selected-${width}.png`);
      // The quote starts right below the way back, on the edge that the field starts on.
      const edges = await page.locator('.guest-thread').evaluate((thread) => {
        const box = (selector: string) => thread.querySelector(selector)!.getBoundingClientRect();
        const quote = box('.annotation-quote');
        return {
          gap: quote.top - box('button').bottom,
          left: Math.round(quote.left - box('.guest-composer').left),
        };
      });
      expect(edges.gap).toBeGreaterThanOrEqual(0);
      expect(edges.gap).toBeLessThanOrEqual(24);
      expect(edges.left).toBe(0);
      await expect(annotate).toHaveCount(0);
      await page.getByRole('combobox', { name: 'Message' }).fill('Say which one.');
      await page.getByRole('button', { name: 'Send comment' }).click();
      await expect(page.getByTestId('comment-entry')).toHaveCount(1);
      await expect(page.locator('.discussion-quote q')).toHaveText('The new');
    });

  // The browser tells of a selection up to a frame after the key (#9168).
  test('comments on all the words when Tab comes right after the last key', async ({ page }) => {
    await page.addInitScript(() => {
      let hold = false;
      addEventListener('hold', () => (hold = true));
      addEventListener(
        'selectionchange',
        (event) => hold && event.stopImmediatePropagation(),
        true,
      );
    });
    await guest(page);
    await block(page, INTRO)
      .getByText('The new sign-up')
      .click({ position: { x: 4, y: 8 } });
    await page.keyboard.press('Home');
    await page.keyboard.press('Shift+ArrowRight');
    const annotate = page.getByTestId('selection-ask').getByRole('button');
    await expect(annotate).toBeVisible();
    await page.evaluate(() => dispatchEvent(new Event('hold')));
    for (let n = 1; n < 7; n++) await page.keyboard.press('Shift+ArrowRight');
    await page.keyboard.press('Tab');
    await expect(annotate).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(page.locator('.annotation-quote')).toHaveText('The new');
  });

  test('a comment that was not sent stays in its field', async ({ page }) => {
    await guest(page, 'comments');
    await page.getByRole('button', { name: 'Comments (1)' }).click();
    await page.getByRole('button', { name: /a tenth of visitors/ }).click();
    await page.evaluate(() => window.guestPage.refuse(true));
    const field = page.getByRole('combobox', { name: 'Message' });
    await field.fill('Keep these words');
    await page.getByRole('button', { name: 'Send comment' }).click();
    await expect(page.locator('.guest-composer').getByRole('alert')).toBeVisible();
    await expect(field).toHaveText('Keep these words');
  });

  test('after removal the page is gone and unsent text is there to copy', async ({ page }) => {
    await guest(page, 'comments');
    await page.getByRole('button', { name: 'Comments (1)' }).click();
    await page.getByRole('button', { name: /a tenth of visitors/ }).click();
    await page.getByRole('combobox', { name: 'Message' }).fill('An unsent comment');
    await page.evaluate(() => window.guestPage.hold(true));
    await block(page, LAST).getByText('Numbers follow').click();
    await page.keyboard.press('End');
    await page.keyboard.type(' Unsent words.');
    await page.evaluate(() => window.guestPage.remove());
    await expect(page.getByRole('heading', { name: 'This link has ended' }).first()).toBeVisible();
    await expect(page.locator('.guest-unsent pre')).toHaveText([
      'Numbers follow on Friday. Unsent words.',
      'An unsent comment',
    ]);
    await expect(page.getByText('The new sign-up flow')).toHaveCount(0);
    await expect(page.getByText('Product weekly')).toHaveCount(0);
  });
});

for (const look of LOOKS) {
  const name = `${look.width}-${look.theme}`;
  test(`captures at ${name}`, async ({ page }) => {
    test.setTimeout(90_000);
    for (const state of ['empty', 'invited', 'joined', 'cleaning', 'unread', 'other-page']) {
      await share(page, state, look);
      await expect(people(page)).toBeVisible();
      await expect(people(page).locator('p, form').first()).toBeVisible();
      expect(await fits(page)).toBe(true);
      await reviewScreenshot(page, `share-${state}-${name}.png`);
    }
    await share(page, 'empty', look);
    await people(page).getByLabel('Name').fill('Sam');
    await people(page).getByRole('button', { name: 'Create invite link' }).click();
    await expect(people(page).getByRole('textbox', { name: 'Share link' })).toBeVisible();
    await reviewScreenshot(page, `share-link-${name}.png`);
    await share(page, 'joined', look);
    await people(page).getByRole('button', { name: 'Remove…' }).click();
    await reviewScreenshot(page, `share-remove-${name}.png`);

    for (const state of ['none', 'missing', 'shared', 'away', 'closed', 'no-workspace', 'html']) {
      await shares(page, state, look);
      await expect(links(page).locator('p').first()).toBeVisible();
      expect(await fits(page)).toBe(true);
      await reviewScreenshot(page, `links-${state}-${name}.png`);
    }
    for (const state of ['hosted', 'hosted-large']) {
      await shares(page, state, look);
      await links(page).getByRole('button', { name: 'Workspace' }).click();
      await page.getByRole('menuitemradio', { name: /Trial/ }).click();
      await expect(links(page)).toContainText('at most');
      expect(await fits(page)).toBe(true);
      await reviewScreenshot(page, `links-${state}-${name}.png`);
    }
    await shares(page, 'hosted-shared', look);
    await page.evaluate(() => {
      navigator.clipboard.writeText = () => Promise.reject(new Error('no'));
    });
    await links(page).getByRole('button', { name: 'Copy: Only you, signed in Robin' }).click();
    await expect(links(page).getByRole('textbox')).toHaveCount(1);
    expect(await fits(page)).toBe(true);
    await reviewScreenshot(page, `links-hosted-shared-${name}.png`);
    for (const state of ['view', 'full', 'daily-held']) {
      await guest(page, state, look);
      await reviewScreenshot(page, `guest-${state}-${name}.png`);
    }
    await guest(page, 'comments&html', look);
    const html = block(page, HTML).frameLocator('iframe');
    await expect(html.getByText('Sketch')).toBeVisible();
    await expect(html.getByRole('alert')).toHaveCount(0);
    expect(await fits(page)).toBe(true);
    await reviewScreenshot(page, `guest-page-${name}.png`);
    await page.getByRole('button', { name: 'Comments (1)' }).click();
    await reviewScreenshot(page, `guest-comments-${name}.png`);
    await page.getByRole('button', { name: /a tenth of visitors/ }).click();
    await expect(page.getByText('I would write 10%.')).toBeVisible();
    await reviewScreenshot(page, `guest-thread-${name}.png`);
    await guest(page, 'others', look);
    await block(page, ANSWERED).scrollIntoViewIfNeeded();
    expect(await fits(page)).toBe(true);
    await reviewScreenshot(page, `guest-question-${name}.png`);
    await guest(page, '', look);
    await page.evaluate(() => window.guestPage.held(true));
    await expect(page.getByText('Reconnecting…')).toBeVisible();
    await reviewScreenshot(page, `guest-reconnecting-${name}.png`);
    await guest(page, 'signed-out', look);
    await expect(page.getByRole('link', { name: 'Sign in again' })).toBeVisible();
    expect(await fits(page)).toBe(true);
    await reviewScreenshot(page, `guest-sign-in-${name}.png`);
    for (const state of ['opening', 'ended', 'signed-out', 'daily', 'no-address', 'failed']) {
      await guest(page, `state=${state}`, look);
      await expect(page.locator('.notice-card')).toBeVisible();
      // Only an address that could not be opened is a failure.
      await expect(page.getByText('failed', { exact: true })).toHaveCount(+(state === 'failed'));
      await reviewScreenshot(page, `guest-${state}-${name}.png`);
    }
  });
}

for (const [timezoneId, when] of [
  ['Asia/Tokyo', 'Mon 9:00 AM'],
  ['America/New_York', 'Sun 7:00 PM'],
] as const)
  test.describe(`in ${timezoneId}`, () => {
    test.use({ timezoneId });
    test('the end of the daily limit is told on the clock of the visitor', async ({ page }) => {
      await guest(page, 'state=daily');
      await expect(page.locator('.notice-card')).toContainText(`Sharing resumes on ${when}.`);
      await guest(page, 'daily-held');
      await expect(page.getByRole('alert')).toContainText(`Retrying on ${when}.`);
      expect(await fits(page)).toBe(true);
    });
  });

test.describe('the list of a hosted service', () => {
  const row = (n: number, title: string, more = {}) => ({
    id: at(n),
    title,
    state: 'live',
    sharedBy: 'Robin',
    at: Date.now() - n * 3_600_000,
    ...more,
  });
  const PAGES = [
    row(3, 'Product weekly'),
    row(2, 'Sign-up flow: what visitors read first, and what they skip', { icon: '🌿' }),
    row(4, 'Trip in May', { state: 'frozen' }),
  ];
  /** What the service answers from now on, and what it was asked. */
  async function service(page: Page) {
    const say = {
      list: { status: 200, json: { pages: PAGES } as object },
      pending: [] as string[],
    };
    const asked: string[] = [];
    await page.route('**/api/pages', (route) => {
      asked.push('list');
      return route.fulfill(say.list);
    });
    await page.route('**/api/close', (route) => {
      asked.push(route.request().method() + ' close');
      return route.fulfill({ json: { pending: say.pending } });
    });
    return { say, asked };
  }
  const rows = (page: Page) => page.getByRole('main').getByRole('listitem');

  test('has every page, newest first, and finds one by its title', async ({ page }) => {
    await service(page);
    await guest(page, 'home');
    await expect(rows(page)).toHaveCount(3);
    await expect(rows(page).first()).toContainText('Sign-up flow');
    await expect(rows(page).first()).toContainText('Shared by Robin, 2 hours ago');
    await expect(page.getByRole('link', { name: /Product weekly/ })).toHaveAttribute(
      'href',
      `/${at(3)}`,
    );
    await expect(rows(page).filter({ hasText: 'Trip in May' })).toContainText('Read only');
    await page.getByRole('searchbox', { name: 'Search by title' }).fill('  WEEKLY ');
    await expect(rows(page)).toHaveCount(1);
    await page.getByRole('searchbox', { name: 'Search by title' }).fill('nothing like it');
    await expect(page.getByRole('status')).toHaveText('No title has these words.');
  });

  test('shows nothing after the sign-in ended', async ({ page }) => {
    const { say } = await service(page);
    await guest(page, 'home');
    await expect(rows(page)).toHaveCount(3);
    say.list = { status: 401, json: {} };
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await expect(page.getByRole('link', { name: 'Sign in again' })).toBeVisible();
    await expect(page.getByText('Product weekly')).toHaveCount(0);
  });

  test('closes everything after a second yes, and asks silent pages again', async ({ page }) => {
    const { say, asked } = await service(page);
    await guest(page, 'home');
    await page.getByRole('button', { name: 'Close everything…' }).click();
    await page.getByRole('button', { name: 'Keep open' }).click();
    expect(asked).not.toContain('POST close');
    say.pending = [at(9)];
    await page.getByRole('button', { name: 'Close everything…' }).click();
    await page.getByRole('button', { name: 'Close everything', exact: true }).click();
    await expect(page.getByRole('alert')).toContainText('One page did not confirm');
    await expect(page.getByText('Product weekly')).toHaveCount(0);
    say.pending = [];
    await page.getByRole('button', { name: 'Ask again' }).click();
    await expect(page.getByRole('alert')).toHaveCount(0);
    await expect(page.getByText('Everything here is closed').first()).toBeVisible();
    expect(asked.filter((one) => one === 'POST close')).toHaveLength(2);
  });

  for (const look of LOOKS) {
    const name = `${look.width}-${look.theme}`;
    test(`fits at ${name}`, async ({ page }) => {
      await service(page);
      await guest(page, 'home', look);
      await expect(rows(page)).toHaveCount(3);
      expect(await fits(page)).toBe(true);
      await reviewScreenshot(page, `guest-home-${name}.png`);
      await page.getByRole('button', { name: 'Close everything…' }).click();
      await expect(page.getByRole('heading', { name: 'Close every page here?' })).toBeVisible();
      expect(await fits(page)).toBe(true);
      await reviewScreenshot(page, `guest-home-close-${name}.png`);
      await page.getByRole('button', { name: 'Close everything', exact: true }).click();
      await expect(page.locator('.notice-card')).toBeVisible();
      await reviewScreenshot(page, `guest-home-closed-${name}.png`);
    });
  }
});
