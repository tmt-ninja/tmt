import { fixturePage, runAsk as run } from './ask-fixture.js';
import { expect, test, type Page } from '@playwright/test';
import { commentsRegion } from '../test/comments-region.js';
import { commentsAction } from '../test/page-actions.js';

// Comments opens to a list of thread cards (m3, #7089). A card opens its thread's view, which goes
// back to the list with Back or Escape; a marker opens the thread's view directly.
const reads = async (page: Page) =>
  ((await run(page, 'directoryProof')) as { reads: number }).reads;

/** Five numbered threads; the fifth is resolved. */
async function mount(page: Page, width = 1440) {
  await page.setViewportSize({ width, height: 900 });
  await page.goto(fixturePage);
  await run(page, 'mount', { creator: true });
  await run(page, 'annotationLook');
  await expect(commentsAction(page)).toBeEnabled();
  return page.frameLocator('#ask-page-fixture iframe');
}
const list = (page: Page) => commentsRegion(page).getByTestId('comments-list');
const cards = (page: Page) =>
  list(page).getByRole('list', { name: 'Comment threads' }).getByRole('button');
const view = (page: Page) => commentsRegion(page).getByTestId('comments-panel');

test('Comments opens to the cards: open threads first, then resolved, and no composer', async ({
  page,
}) => {
  await mount(page);
  const before = await reads(page);
  await commentsAction(page).click();
  await expect(list(page)).toBeVisible();
  await expect(view(page)).toHaveCount(0);
  await expect(cards(page).first()).toBeVisible();
  const resolved = await cards(page).evaluateAll((nodes) =>
    nodes.map((node) => node.hasAttribute('data-resolved')),
  );
  expect(resolved.length).toBeGreaterThan(1);
  // Resolved cards follow every open one.
  expect(
    resolved.indexOf(true) === -1 || !resolved.slice(resolved.indexOf(true)).includes(false),
  ).toBe(true);
  // Each card quotes its passage and shows a meta line.
  await expect(cards(page).first().locator('.tmt-thread-card-quote')).not.toBeEmpty();
  await expect(cards(page).first().locator('.tmt-thread-card-meta')).not.toBeEmpty();
  // Cards mount no composer, so the list reads no agent directory.
  await expect(commentsRegion(page).getByRole('combobox', { name: 'Message' })).toHaveCount(0);
  expect(await reads(page)).toBe(before);
});

test('the cards are one tab stop; arrows move, Enter opens, Back and Escape return', async ({
  page,
}) => {
  await mount(page);
  await commentsAction(page).click();
  const first = cards(page).first();
  await expect(first).toBeVisible();
  const count = await cards(page).count();
  await first.focus();
  await page.keyboard.press('ArrowDown');
  await expect(cards(page).nth(1)).toBeFocused();
  await page.keyboard.press('End');
  await expect(cards(page).nth(count - 1)).toBeFocused();
  await page.keyboard.press('Home');
  await expect(first).toBeFocused();
  // Only one card takes Tab.
  await expect(list(page).locator('.tmt-thread-card[tabindex="0"]')).toHaveCount(1);
  await page.keyboard.press('ArrowDown');
  const id = await cards(page).nth(1).getAttribute('data-thread-id');
  await page.keyboard.press('Enter');
  await expect(view(page)).toHaveAttribute('data-view', 'discussion');
  await expect(list(page)).toHaveCount(0);
  expect(id).toContain(await view(page).getAttribute('data-thread-id'));
  // Back returns to the list with focus on the card that opened the thread.
  await commentsRegion(page).getByRole('button', { name: 'Back to comments', exact: true }).click();
  await expect(list(page)).toBeVisible();
  await expect(list(page).locator(`[data-thread-id="${id}"]`)).toBeFocused();
  // Escape in a thread's view goes back to the list; Escape in the list closes Comments.
  await page.keyboard.press('Enter');
  await expect(view(page)).toBeVisible();
  await view(page).getByRole('combobox', { name: 'Message', exact: true }).focus();
  await page.keyboard.press('Escape');
  await expect(list(page)).toBeVisible();
  await expect(list(page).locator(`[data-thread-id="${id}"]`)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(commentsRegion(page)).toHaveCount(0);
});

test("a marker opens its thread's view directly, and Back shows the list", async ({ page }) => {
  const frame = await mount(page);
  await frame.locator('[data-colab-thread]').filter({ hasText: /^2$/ }).click();
  await expect(view(page)).toHaveAttribute('data-view', 'discussion');
  await expect(list(page)).toHaveCount(0);
  await commentsRegion(page).getByRole('button', { name: 'Back to comments', exact: true }).click();
  await expect(list(page)).toBeVisible();
});

test('after Back, a marker opens the same thread as its own view: Escape closes Comments', async ({
  page,
}) => {
  const frame = await mount(page);
  const marker = frame.locator('[data-colab-thread]').filter({ hasText: /^2$/ });
  const back = commentsRegion(page).getByRole('button', { name: 'Back to comments', exact: true });
  await marker.click();
  const id = await view(page).getAttribute('data-thread-id');
  await back.click();
  // The same thread from its card, then Back: the card's view is left.
  await list(page).locator(`[data-thread-id$=":${id}"]`).click();
  await expect(view(page)).toHaveAttribute('data-thread-id', id!);
  await back.click();
  await expect(list(page)).toBeVisible();
  // The marker's view is not the card's: Escape closes Comments instead of showing the cards.
  await marker.click();
  await expect(view(page)).toHaveAttribute('data-thread-id', id!);
  await view(page).getByRole('combobox', { name: 'Message', exact: true }).focus();
  await page.keyboard.press('Escape');
  await expect(commentsRegion(page)).toHaveCount(0);
});

for (const width of [1440, 390])
  test(`${width}: a new thread's window is a card above the list`, async ({ page }) => {
    const frame = await mount(page, width);
    await commentsAction(page).click();
    await expect(cards(page).first()).toBeVisible();
    if (width === 390) {
      // A phone's sheet lies over the page: close it to select a passage.
      await page.keyboard.press('Escape');
      await expect(commentsRegion(page)).toHaveCount(0);
    }
    await frame.locator('#selected').evaluate((node) => {
      const range = node.ownerDocument.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
    await page.getByTestId('selection-ask').click();
    const window = commentsRegion(page).getByRole('dialog', { name: 'Annotate selection' });
    await expect(window.getByRole('combobox', { name: 'Message', exact: true })).toBeFocused();
    await expect(list(page)).toBeVisible();
    const top = (await window.boundingBox())!;
    const below = (await list(page).boundingBox())!;
    expect(below.y).toBeGreaterThanOrEqual(top.y + top.height - 1);
    // Cancel puts the window away and leaves the list.
    await window.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(window).toHaveCount(0);
  });

// The selected thread's view stays mounted under a new thread's window and under the cards: its
// composer keeps its node, and no composer reads the agent directory again. A view that remounted
// read once per window open and close, and the door refused appends after about 110 (#7087).
test("the selected thread's composer keeps its node and reads nothing across a window and the list", async ({
  page,
}) => {
  const frame = await mount(page);
  await frame.locator('[data-colab-thread]').filter({ hasText: /^2$/ }).click();
  const composer = view(page).getByRole('combobox', { name: 'Message', exact: true });
  await expect(composer).toBeVisible();
  const id = (await view(page).getAttribute('data-thread-id'))!;
  const node = await composer.elementHandle();
  const same = () => composer.evaluate((current, original) => current === original, node);
  await expect.poll(() => reads(page)).toBeGreaterThan(0);
  const before = await reads(page);
  await frame.locator('#selected').evaluate((selected) => {
    const range = selected.ownerDocument.createRange();
    range.selectNodeContents(selected);
    const selection = selected.ownerDocument.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
  });
  await page.getByTestId('selection-ask').click();
  const window = commentsRegion(page).getByRole('dialog', { name: 'Annotate selection' });
  await expect(window.getByRole('combobox', { name: 'Message', exact: true })).toBeFocused();
  await window.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(window).toHaveCount(0);
  await expect(composer).toBeVisible();
  expect(await same()).toBe(true);
  // Back to the cards and into the same thread again.
  await commentsRegion(page).getByRole('button', { name: 'Back to comments', exact: true }).click();
  await expect(list(page)).toBeVisible();
  await list(page).locator(`[data-thread-id*="${id}"]`).click();
  await expect(composer).toBeVisible();
  expect(await same()).toBe(true);
  // The window's composer shares the binding's read (#7087): nothing read the directory again.
  expect(await reads(page)).toBe(before);
});

// #8490: five hundred cards were six elements each, twice the budget of an open surface. The list
// draws the cards near its viewport; every thread stays counted, ordered and reachable.
for (const width of [1440, 390])
  test(`${width}: 500 threads stay within the element budget and all are reachable`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.goto(fixturePage);
    await run(page, 'mount', { history: 'thread' });
    await run(page, 'scaleThreads', 500);
    await commentsAction(page).click();
    await expect(cards(page).first()).toBeVisible();
    const region = commentsRegion(page);
    const elements = () => region.evaluate((node) => node.querySelectorAll('*').length);
    const card = (place: number) =>
      list(page).locator(`li[aria-posinset="${place}"][aria-setsize="500"] > .tmt-thread-card`);
    const stops = list(page).locator('.tmt-thread-card[tabindex="0"]');
    /** Cards fill the scroller from edge to edge: no undrawn space shows. */
    const filled = () =>
      region.locator('.discussion-region').evaluate((scroller) => {
        const view = scroller.getBoundingClientRect();
        return [0.25, 0.5, 0.75].every((part) => {
          const x = view.left + view.width / 2;
          const y = view.top + view.height * part;
          return [y, y + 12].some((at) =>
            document.elementFromPoint(x, at)?.closest('.tmt-thread-card'),
          );
        });
      });
    expect(await elements()).toBeLessThanOrEqual(1500);
    expect(await filled()).toBe(true);

    await card(1).focus();
    const first = await card(1).getAttribute('data-thread-id');
    await page.keyboard.press('ArrowDown');
    await expect(card(2)).toBeFocused();
    await page.keyboard.press('End');
    await expect(card(500)).toBeFocused();
    await expect(card(500)).toBeInViewport();
    await expect.poll(filled).toBe(true);
    await expect(stops).toHaveCount(1);
    await page.keyboard.press('ArrowUp');
    await expect(card(499)).toBeFocused();

    // The focused card keeps focus and the one tab stop while the reader scrolls away from it.
    await region.locator('.discussion-region').evaluate((node) => {
      node.scrollTop = node.scrollHeight / 2;
    });
    await expect.poll(filled).toBe(true);
    await expect(card(250)).toBeAttached();
    await expect(card(499)).toBeFocused();
    await expect(stops).toHaveCount(1);
    expect(await elements()).toBeLessThanOrEqual(1500);

    // A thread opened from far down the list takes focus back on its card.
    const id = await card(499).getAttribute('data-thread-id');
    await page.keyboard.press('Enter');
    await expect(view(page)).toHaveAttribute('data-view', 'discussion');
    await region.getByRole('button', { name: 'Back to comments', exact: true }).click();
    await expect(list(page).locator(`[data-thread-id="${id}"]`)).toBeFocused();
    await expect(card(499)).toBeFocused();
    await expect(stops).toHaveCount(1);
    await page.keyboard.press('Home');
    await expect(card(1)).toBeFocused();
    expect(await card(1).getAttribute('data-thread-id')).toBe(first);
    expect(await elements()).toBeLessThanOrEqual(1500);

    // The panel stays mounted while closed: opened again, it draws the cards in view.
    await page.keyboard.press('Escape');
    await expect(region).toHaveCount(0);
    await commentsAction(page).click();
    await expect.poll(filled).toBe(true);
  });
