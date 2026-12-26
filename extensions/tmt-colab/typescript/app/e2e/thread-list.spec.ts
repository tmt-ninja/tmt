import { fixturePage, runAsk as run } from './ask-fixture.js';
import { expect, test, type Page } from '@playwright/test';
import { commentsRegion } from '../test/comments-region.js';
import { commentsAction, moreAction } from '../test/page-actions.js';
import { sheetMarkers } from './sheet-markers.js';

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
  await expect(moreAction(page)).toBeEnabled();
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
  await (await commentsAction(page)).click();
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
  await (await commentsAction(page)).click();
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
  await mount(page);
  await sheetMarkers(page).filter({ hasText: /^2$/ }).click();
  await expect(view(page)).toHaveAttribute('data-view', 'discussion');
  await expect(list(page)).toHaveCount(0);
  await commentsRegion(page).getByRole('button', { name: 'Back to comments', exact: true }).click();
  await expect(list(page)).toBeVisible();
});

test('after Back, a marker opens the same thread as its own view: Escape closes Comments', async ({
  page,
}) => {
  await mount(page);
  const marker = sheetMarkers(page).filter({ hasText: /^2$/ });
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
    await (await commentsAction(page)).click();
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
  await sheetMarkers(page).filter({ hasText: /^2$/ }).click();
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

// A list over 200 draws the cards near the viewport (#8490): the open tab keeps the element budget of
// perf-baseline.spec.ts, while the keyboard, the order and the list's size still cover every thread.
for (const width of [1440, 390])
  test(`${width}: 500 threads keep the element budget and stay reachable`, async ({ page }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.goto(fixturePage);
    await run(page, 'mount', { history: 'thread' });
    await run(page, 'scaleThreads', 500);
    await (await commentsAction(page)).click();
    const card = (place: number) =>
      list(page).locator(`li[aria-posinset="${place}"][aria-setsize="500"]`).getByRole('button');
    const message = (place: number) =>
      expect(card(place)).toContainText(`Comment ${place} on the selected text.`);
    const elements = () =>
      commentsRegion(page).evaluate((node) => node.querySelectorAll('*').length);
    await expect(card(1)).toBeInViewport();
    await message(1);
    expect(await elements()).toBeLessThanOrEqual(1500);

    await card(1).focus();
    await page.keyboard.press('End');
    await expect(card(500)).toBeFocused();
    await expect(card(500)).toBeInViewport({ ratio: 1 });
    await message(500);
    // The neighbours of a far card are drawn too, in order.
    await expect(card(499)).toBeInViewport();
    await message(499);
    await page.keyboard.press('ArrowUp');
    await expect(card(499)).toBeFocused();
    await page.keyboard.press('Home');
    await expect(card(1)).toBeFocused();
    await expect(card(1)).toBeInViewport({ ratio: 1 });
    // Keys faster than the list draws lose no step.
    for (let step = 0; step < 60; step++) await page.keyboard.press('ArrowDown');
    await expect(card(61)).toBeFocused();
    await expect(card(61)).toBeInViewport({ ratio: 1 });

    // The focused card keeps focus while the list scrolls away from it, and stays the one tab stop.
    await list(page).evaluate((node) => {
      const scroller = node.closest('.discussion-region')!;
      scroller.scrollTop = (scroller.scrollHeight - scroller.clientHeight) / 2;
    });
    await expect(card(250)).toBeInViewport();
    await expect(card(61)).toBeFocused();
    await expect(card(61)).not.toBeInViewport();
    await expect(list(page).locator('.tmt-thread-card[tabindex="0"]')).toHaveCount(1);
    expect(await elements()).toBeLessThanOrEqual(1500);

    // A thread opened from the middle of the list gets its card and focus back.
    await card(250).click();
    await expect(view(page)).toHaveAttribute('data-view', 'discussion');
    await commentsRegion(page)
      .getByRole('button', { name: 'Back to comments', exact: true })
      .click();
    await expect(card(250)).toBeFocused();
    await page.keyboard.press('ArrowDown');
    await expect(card(251)).toBeFocused();
    await expect(card(251)).toBeInViewport({ ratio: 1 });
  });

test('200 threads draw every card; one more windows the list and moves nothing in view', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await run(page, 'mount', { history: 'thread' });
  await run(page, 'scaleThreads', 200);
  await (await commentsAction(page)).click();
  await expect(cards(page)).toHaveCount(200);
  const card = list(page).locator('li[aria-posinset="100"]').getByRole('button');
  await card.focus();
  await expect(card).toBeInViewport({ ratio: 1 });
  await expect(cards(page)).toHaveCount(200);
  const top = async () => (await card.boundingBox())!.y;
  const before = await top();

  await run(page, 'scaleThreads', 201);
  await expect(list(page).locator('li[aria-setsize="201"]').first()).toBeAttached();
  expect(await cards(page).count()).toBeLessThan(100);
  await expect(card).toBeFocused();
  expect(Math.abs((await top()) - before)).toBeLessThanOrEqual(1);
  await expect(list(page).locator('li[aria-posinset="101"]')).toBeInViewport();
});
