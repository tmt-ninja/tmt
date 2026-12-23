import { expect, test, type Page } from '@playwright/test';
import type { GuestFixture } from '../test/guest-browser.js';
import { reviewScreenshot } from './captures.js';
import { servePageRuntime } from './page-runtime.js';

/** One guest on one shared page (#8764): the owner's share dialog, and what the guest sees. */
declare global {
  interface Window {
    guestPage: GuestFixture;
    guestCalls: string[];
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
    await expect(section.getByRole('textbox', { name: 'Share link' })).toBeFocused();
    await section.getByRole('button', { name: 'Cancel invite' }).click();
    await expect(section.getByLabel('Name')).toHaveValue('');
    await expect(section.getByLabel('Name')).toBeFocused();
    await expect(section.getByRole('textbox', { name: 'Share link' })).toHaveCount(0);
    expect(await page.evaluate(() => window.guestCalls)).toEqual(['invite Sam', 'remove']);
  });

  test('the close button’s hint stays with it as the dialog fills', async ({ page }) => {
    await share(page, 'empty');
    await expect(people(page)).toBeVisible();
    const close = page.getByRole('button', { name: /^Close / });
    await close.focus();
    await close.hover();
    const hint = page.locator('.tmt-ui-icon-action-tooltip:popover-open');
    await expect(hint).toBeVisible();
    // The dialog is centred: more in it moves its header up.
    await page
      .locator('dialog[open]')
      .evaluate((dialog) => ((dialog as HTMLElement).style.height = '300px'));
    await expect
      .poll(async () => {
        const [button, label] = [await close.boundingBox(), await hint.boundingBox()];
        return Math.abs(label!.y - (button!.y + button!.height));
      })
      .toBeLessThan(2);
  });

  test('asks before it removes someone who joined', async ({ page }) => {
    await share(page, 'joined');
    const section = people(page);
    await section.getByRole('button', { name: 'Remove…' }).click();
    await expect(section.getByRole('button', { name: 'Keep' })).toBeFocused();
    await section.getByRole('button', { name: 'Keep' }).click();
    await expect(section.getByRole('button', { name: 'Remove…' })).toBeFocused();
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
    await expect(page.getByText('Files cannot be added on a page shared with you')).toBeVisible();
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
          left: Math.round(quote.left - box('.guest-composer .rich-input-surface').left),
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
    await expect(
      page.getByRole('heading', { name: 'Your access has ended' }).first(),
    ).toBeVisible();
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
    for (const state of ['opening', 'ended', 'failed']) {
      await guest(page, `state=${state}`, look);
      await expect(page.locator('.notice-card')).toBeVisible();
      await reviewScreenshot(page, `guest-${state}-${name}.png`);
    }
  });
}
