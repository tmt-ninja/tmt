import { expect, test, type CDPSession, type Locator, type Page } from '@playwright/test';
import { chatAction, commentsAction, sidePanelAtRest } from '../test/page-actions.js';

// On a phone the side panel is a sheet over the page. A pull inside it, by finger or wheel, never
// scrolls the page behind (#9429).
test.use({ isMobile: true, hasTouch: true, viewport: { width: 390, height: 844 } });

const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const place = (page: Page) => page.evaluate(() => Math.round(scrollY));
const START = 300;

/** The page stands away from both of its ends, so that it could move either way. */
async function open(page: Page, threads: number) {
  await page.goto('/test/ask-page-browser.html');
  await run(page, 'mount', { structured: true });
  await expect(page.locator('[data-block-id]').first()).toBeVisible();
  if (threads) await run(page, 'seedManyThreads', threads);
  await page.addStyleTag({ content: 'body { min-height: 3000px; }' });
}
async function settle(page: Page) {
  await sidePanelAtRest(page);
  await page.evaluate((top) => scrollTo(0, top), START);
  await expect.poll(() => place(page)).toBe(START);
}

type Pull = (at: { x: number; y: number }, by: number) => Promise<void>;
/** `by` is how far the content goes: up is negative, as a finger moves. */
const finger =
  (cdp: CDPSession): Pull =>
  async ({ x, y }, by) => {
    const touch = (type: string, touchPoints: { x: number; y: number }[]) =>
      cdp.send('Input.dispatchTouchEvent', { type: type as 'touchStart', touchPoints });
    await touch('touchStart', [{ x, y }]);
    for (let part = 1; part <= 10; part++)
      await touch('touchMove', [{ x, y: y + (by * part) / 10 }]);
    await touch('touchEnd', []);
  };
const wheel =
  (cdp: CDPSession): Pull =>
  async ({ x, y }, by) => {
    await cdp.send('Input.dispatchMouseEvent', {
      type: 'mouseWheel',
      x,
      y,
      deltaX: 0,
      deltaY: -by,
    });
  };
const pulls = { finger, wheel };

/** Two frames after the input: a scroll that it started shows by then. */
const drawn = (page: Page) =>
  page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
async function middle(part: Locator) {
  const box = (await part.boundingBox())!;
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
}
async function pageStays(page: Page, pull: Pull, at: { x: number; y: number }) {
  for (const by of [-250, -250, 250, 250]) {
    await pull(at, by);
    await drawn(page);
    expect(await place(page)).toBe(START);
  }
}

for (const [name, make] of Object.entries(pulls)) {
  test(`the page keeps its place when a long list is pulled past its ends by ${name}`, async ({
    page,
  }) => {
    await open(page, 14);
    await (await commentsAction(page)).tap();
    const list = page.locator('.discussion-region[data-panel="comments"]');
    await expect(list.locator('.tmt-thread-card')).toHaveCount(14);
    await settle(page);
    const pull = make(await page.context().newCDPSession(page));
    const at = await middle(list);
    const top = () => list.evaluate((node) => Math.round(node.scrollTop));
    const end = await list.evaluate((node) => node.scrollHeight - node.clientHeight);
    expect(end).toBeGreaterThan(300);

    // The list itself scrolls as before, to its end and back.
    await expect(async () => {
      await pull(at, -400);
      expect(Math.abs((await top()) - end)).toBeLessThanOrEqual(1);
    }).toPass({ timeout: 20_000 });
    for (let more = 0; more < 3; more++) await pull(at, -300);
    await drawn(page);
    expect(await place(page)).toBe(START);
    await expect(async () => {
      await pull(at, 400);
      expect(await top()).toBe(0);
    }).toPass({ timeout: 20_000 });
    for (let more = 0; more < 3; more++) await pull(at, 300);
    await drawn(page);
    expect(await place(page)).toBe(START);
  });

  test(`the page keeps its place when a part with nothing to scroll is pulled by ${name}`, async ({
    page,
  }) => {
    await open(page, 1);
    const pull = make(await page.context().newCDPSession(page));
    const sheet = page.locator('.tmt-side-panel:not([hidden])');

    await (await commentsAction(page)).tap();
    const list = page.locator('.discussion-region[data-panel="comments"]');
    await expect(list.locator('.tmt-thread-card')).toHaveCount(1);
    await settle(page);
    await pageStays(page, pull, await middle(list));
    await pageStays(page, pull, await middle(sheet.locator('.tmt-ui-tabs-header')));

    await sheet.getByRole('button', { name: 'Close' }).tap();
    await chatAction(page).tap();
    await expect(sheet.locator('.conversation-messages')).toBeVisible();
    await settle(page);
    await pageStays(page, pull, await middle(sheet.locator('.conversation-messages')));
    await pageStays(page, pull, await middle(sheet.locator('.conversation-composer')));

    await sheet.getByRole('button', { name: 'Close' }).tap();
    await page
      .locator('.tmt-side-rail')
      .getByRole('button', { name: /^Resources/ })
      .tap();
    await expect(sheet.locator('.tmt-side-panel-title')).toBeVisible();
    await settle(page);
    await pageStays(page, pull, await middle(sheet.locator('.tmt-side-panel-body')));

    // The page above the sheet still scrolls, so the pulls of this test are real ones.
    const above = (await sheet.boundingBox())!.y / 2;
    await pull({ x: 195, y: above }, 1 - above);
    await expect.poll(() => place(page)).toBeGreaterThan(START);
  });
}
