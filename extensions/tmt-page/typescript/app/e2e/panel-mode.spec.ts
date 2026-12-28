import { expect, test, type Page } from '@playwright/test';
import { commentsClose, commentsRegion, openCard } from '../test/comments-region.js';
import { pageAction } from '../test/page-actions.js';

const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}

/** The long page the Escape and reveal specs use: the passage sits 1000px down. */
const longPage =
  '<main style="height:1800px"><p id="selected" style="margin-left:calc(100% - 150px);padding-top:1000px">Exact selected text</p></main>';

async function open(page: Page, width: number, height = 900) {
  await page.setViewportSize({ width, height });
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'change', longPage);
  await run(page, 'conversation', { surface: 'thread', state: 'replied', message: 'A note.' });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
}

/** How the side panel meets the page at a window width: from 901px it pushes the page and
 * its bar, narrower it lies over the page, and on a phone the sheet sits above the rail. */
async function expectPlacement(page: Page, width: number) {
  const side = page.locator('#ask-page-fixture .tmt-side-panel[aria-label="Page panel"]');
  const shell = page.locator('#ask-page-fixture .tmt-ui-shell');
  const box = (await side.boundingBox())!;
  if (width <= 760) {
    expect(box).toMatchObject({ x: 10, width: width - 20 });
    const rail = (await page.locator('#ask-page-fixture .tmt-side-rail').boundingBox())!;
    expect(box.y + box.height).toBe(900 - 72);
    expect(box.y + box.height).toBeLessThanOrEqual(rail.y);
    return;
  }
  const inset = width > 900 ? 15 : 12;
  expect(box).toMatchObject({
    x: width - (width > 900 ? 12 : 66) - 384,
    y: inset,
    width: 384,
    height: 900 - 2 * inset,
  });
  await expect(shell).toHaveCSS('padding-inline-end', `${width > 900 ? 80 + 384 : 56}px`);
}

// The placement follows the viewport at the 901 and 760 breakpoints.
for (const width of [1600, 1280, 1279, 901, 900, 761, 760, 390])
  test(`the side panel's placement at ${width}px`, async ({ page }) => {
    await open(page, width);
    await (await pageAction(page, 'Comments')).click();
    await expect(commentsRegion(page)).toBeVisible();
    await expectPlacement(page, width);
  });

// Resizing across a breakpoint moves the open panel to the other placement without closing it.
test('the open Comments panel changes placement as the viewport crosses a width', async ({
  page,
}) => {
  await open(page, 1440);
  await (await pageAction(page, 'Comments')).click();
  const panel = commentsRegion(page);
  for (const width of [1440, 1000, 600, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(panel).toBeVisible();
    await expectPlacement(page, width);
  }
});

for (const width of [1440, 1024, 390])
  test(`the Comments panel is not modal at ${width}px: no scrim, no trap, a live page`, async ({
    page,
  }) => {
    await open(page, width);
    await (await pageAction(page, 'Comments')).click();
    const panel = commentsRegion(page);
    await expect(panel).toBeVisible();
    // No top layer, scrim or inert page: the header and the page stay live beside or under it.
    expect(await page.locator('dialog:modal').count()).toBe(0);
    await expect(page.locator('#ask-page-fixture iframe')).not.toHaveAttribute('inert', /.*/);
    await expect(page.locator('.tmt-ui-topbar').first()).not.toHaveAttribute('inert', /.*/);
    await page.evaluate(() => window.scrollTo(0, 300));
    expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
    await expect(panel).toBeVisible();
  });

// Show in the page scrolls the page to the passage. The panel stays open beside the page; on a phone
// it lies over the whole page, so it closes to show the passage.
for (const width of [1440, 390])
  test(`Show in the page scrolls to the passage and ${width === 390 ? 'closes' : 'keeps'} the panel at ${width}px`, async ({
    page,
  }) => {
    await open(page, width);
    await (await pageAction(page, 'Comments')).click();
    const panel = commentsRegion(page);
    // Comments opens to its cards (#7089); opening one brings its passage into view, and the
    // reader then scrolls away.
    await openCard(page);

    await page.evaluate(() => window.scrollTo(0, 0));
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await panel.getByRole('button', { name: /^Show in the page/ }).click();
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(300);
    if (width === 390) {
      await expect(page.locator('.tmt-side-panel:visible')).toHaveCount(0);
      const passage = page.locator('#ask-page-fixture iframe').contentFrame().locator('#selected');
      await expect(passage).toBeInViewport();
      return;
    }
    await expect(panel).toBeVisible();
    await expect(panel.getByTestId('comments-panel')).toHaveAttribute('data-view', 'discussion');
  });

// Escape closes the panel from the page or from within the panel.
test('Escape closes the Comments panel from the page and from inside it', async ({ page }) => {
  await open(page, 1440);
  await (await pageAction(page, 'Comments')).click();
  const panel = commentsRegion(page);
  await expect(panel).toBeVisible();
  await page.locator('body').click({ position: { x: 5, y: 5 } });
  await page.keyboard.press('Escape');
  await expect(panel).toBeHidden();
  await (await pageAction(page, 'Comments')).click();
  await openCard(page);
  await panel.getByRole('button', { name: /^Show in the page/ }).focus();
  // A card's thread goes back to the list first (#7089); the list's Escape closes the panel.
  await page.keyboard.press('Escape');
  await expect(panel.getByTestId('comments-list')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel).toBeHidden();
});

// One panel at a time: a drawer replaces the panel, and the panel replaces a drawer.
test('Comments and a drawer share the single panel slot', async ({ page }) => {
  await open(page, 1440);
  await (await pageAction(page, 'Comments')).click();
  const panel = commentsRegion(page);
  await expect(panel).toBeVisible();
  await (await pageAction(page, 'Source')).click();
  await expect(page.locator('.tmt-ui-drawer[data-panel=source][open]')).toBeVisible();
  await expect(panel).toBeHidden();
  await (await pageAction(page, 'Comments')).click();
  await expect(panel).toBeVisible();
  await expect(page.locator('.tmt-ui-drawer[data-panel=source][open]')).toHaveCount(0);
});

// An unsent reply survives closing and reopening the panel.
test('an unsent reply survives closing and reopening the Comments panel', async ({ page }) => {
  await open(page, 1440);
  await (await pageAction(page, 'Comments')).click();
  const panel = commentsRegion(page);
  await openCard(page);

  const input = panel.getByRole('combobox', { name: 'Message', exact: true });
  await input.fill('Kept across a close.');
  await commentsClose(page, 'discussion').click();
  await expect(panel).toBeHidden();
  // Comments reopens to its cards (#7089); the same thread's view brings the reply back.
  await (await pageAction(page, 'Comments')).click();
  await openCard(page);
  await expect(panel.getByRole('combobox', { name: 'Message', exact: true })).toHaveText(
    'Kept across a close.',
    { useInnerText: true },
  );
});

// A sheet over a short viewport (the on-screen keyboard) never covers the field being typed in.
test('a focused reply field stays on screen in a sheet over a short viewport', async ({ page }) => {
  await open(page, 390, 420);
  await (await pageAction(page, 'Comments')).click();
  const panel = commentsRegion(page);
  await openCard(page);

  const input = panel.getByRole('combobox', { name: 'Message', exact: true });
  await input.click();
  await expect(input).toBeFocused();
  const [field, sheet] = await Promise.all([input.boundingBox(), panel.boundingBox()]);
  expect(field!.y).toBeGreaterThanOrEqual(sheet!.y);
  expect(field!.y + field!.height).toBeLessThanOrEqual(sheet!.y + sheet!.height);
  expect(sheet!.y + sheet!.height).toBeLessThanOrEqual(420);
  await expect(input).toBeInViewport({ ratio: 1 });
});
