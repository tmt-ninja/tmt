import { expect, test, type Locator, type Page } from '@playwright/test';
import { openCard } from '../test/comments-region.js';
import { capturePath } from './captures.js';
import { pageAction } from '../test/page-actions.js';

const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}

/** Opens the long thread (40 messages) inside the Comments panel; returns its one scroller, the
 * Comments tab's region (#7026). */
async function openLongThread(page: Page, width: number, theme: 'light' | 'dark', height = 700) {
  await page.setViewportSize({ width, height });
  await page.emulateMedia({ colorScheme: theme });
  await page.addInitScript((value) => {
    document.documentElement.dataset.theme = value;
  }, theme);
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'conversation', { surface: 'thread', state: 'replied' });
  await run(page, 'scrollHistory');
  const app = page.locator('#ask-page-fixture');
  await (await pageAction(app, 'Comments')).click();
  // Comments opens to its cards (#7089); the long thread's card opens its view.
  await openCard(page);
  const panel = app.getByTestId('comments-panel');

  const entries = panel.getByTestId('comment-entry');
  await expect(entries).toHaveCount(40);
  const scroller = panel.locator('xpath=ancestor::*[contains(@class,"discussion-region")]');
  // Opening a thread shows its latest message, the way it did when the composer took focus.
  await expect.poll(() => visibleIn(entries.last())).toBe(true);
  return { panel, entries, scroller };
}

/** Every ancestor from a message up to the page that can take a vertical scroll of its own. */
const scrollContainers = (message: Locator) =>
  message.evaluate((element) => {
    const found: string[] = [];
    for (let node = element.parentElement; node; node = node.parentElement) {
      const overflow = getComputedStyle(node).overflowY;
      if (overflow === 'auto' || overflow === 'scroll' || overflow === 'overlay')
        found.push(node.className.split(' ')[0] || node.tagName.toLowerCase());
    }
    return found;
  });

/** The message is fully inside the scroller's visible box and clear of the pinned composer. */
const visibleIn = (message: Locator) =>
  message.evaluate((node) => {
    const body = node.closest('.discussion-region')!.getBoundingClientRect();
    const bar = node
      .closest('.comments-panel')
      ?.querySelector('.conversation-composer')
      ?.getBoundingClientRect();
    const item = node.getBoundingClientRect();
    const floor = bar && bar.top < body.bottom ? bar.top : body.bottom;
    return item.top >= body.top && item.bottom <= floor + 1;
  });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`the Comments panel scrolls in one container: ${width}px ${theme}`, async ({ page }) => {
      const { panel, entries, scroller } = await openLongThread(page, width, theme);

      // One scroller between a message and the page: the Comments region, never the message list.
      expect(await scrollContainers(entries.first())).toEqual(['discussion-region']);
      // Nor is the composer its own scroller: only the region sits above its fields.
      expect(await scrollContainers(panel.getByTestId('annotation-compose'))).toEqual([
        'discussion-region',
      ]);
      expect(
        await panel
          .locator('.conversation-composer')
          .evaluate((node) => getComputedStyle(node).overflowY),
      ).toBe('visible');

      // The wheel over a message reaches the last message.
      await scroller.evaluate((node) => {
        node.scrollTop = 0;
      });
      const last = entries.last();
      await expect(entries.first()).toBeVisible();
      const box = (await scroller.boundingBox())!;
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      for (let step = 0; step < 60 && !(await visibleIn(last)); step++) {
        await page.mouse.wheel(0, 600);
        await page.waitForTimeout(50);
      }
      expect(await visibleIn(last)).toBe(true);

      // Keyboard scrolling reaches it too: focus a message, then Home and End.
      await entries.first().click();
      await page.keyboard.press('Home');
      await expect.poll(() => scroller.evaluate((node) => node.scrollTop)).toBe(0);
      // Chrome animates keyboard scrolls and can drop a key pressed into the tail of the previous
      // scroll, so the key is pressed again until the end shows.
      await expect(async () => {
        await page.keyboard.press('End');
        await expect.poll(() => visibleIn(last), { timeout: 1000 }).toBe(true);
      }).toPass({ timeout: 10000 });

      await page.screenshot({ path: await capturePath(`comments-scroll-${width}-${theme}.png`) });
    });

test('a message arriving in the Comments panel stays reachable and does not move the reader', async ({
  page,
}) => {
  const { entries, scroller } = await openLongThread(page, 1440, 'light');
  await entries.first().scrollIntoViewIfNeeded();
  await scroller.evaluate((node) => {
    node.scrollTop = 0;
  });
  // The scroll event reports the reader's new place on the next frame, before any arrival.
  await scroller.evaluate(
    () => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())),
  );
  await run(page, 'scrollArrival');
  await expect(entries).toHaveCount(41);
  expect(await scroller.evaluate((node) => node.scrollTop)).toBe(0);
  await entries.first().click();
  await page.keyboard.press('End');
  await expect.poll(() => visibleIn(entries.last())).toBe(true);
  await expect(entries.last()).toContainText('A new turn from another browser.');
});

const lineHeight = (node: Locator) =>
  node.evaluate((element) => Number.parseFloat(getComputedStyle(element).lineHeight));
/** The composer's bottom edge sits on the scroller's bottom edge (within a pixel), at the top, in the
 * middle and at the end of the scroll: the Discussion view has no footer under it. */
const pinned = async (composer: Locator, scroller: Locator) => {
  const [bar, box] = await Promise.all([composer.boundingBox(), scroller.boundingBox()]);
  if (!bar || !box) return false;
  return Math.abs(bar.y + bar.height - (box.y + box.height)) <= 1;
};

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`the Comments composer stays pinned and compact: ${width}px ${theme}`, async ({
      page,
    }) => {
      const { panel, entries, scroller } = await openLongThread(page, width, theme);
      const composer = panel.locator('.conversation-composer');
      const field = composer.locator('.rich-input-field');

      // Pinned at the top, in the middle and at the end of the scroll, and never a scroller itself.
      for (const top of [0, 700, 100000]) {
        await scroller.evaluate((node, value) => {
          node.scrollTop = value;
        }, top);
        await expect.poll(() => pinned(composer, scroller)).toBe(true);
      }
      await scroller.evaluate((node) => {
        node.scrollTop = 0;
      });
      expect(await scrollContainers(composer.getByTestId('annotation-compose'))).toEqual([
        'discussion-region',
      ]);

      // At rest the reply field is 44px high and the helper line sits under its box.
      const line = await lineHeight(field);
      const rest = (await field.boundingBox())!.height;
      expect(Math.abs(rest - 44)).toBeLessThanOrEqual(1);
      await expect(composer.locator('.annotation-hint')).toHaveText(
        'Comment only, no agent is asked · Enter to send',
      );

      await page.screenshot({
        path: await capturePath(`comments-composer-rest-${width}-${theme}.png`),
      });

      // It grows while typing, up to its existing max, and stays pinned.
      await field.click();
      for (let index = 0; index < 12; index++) {
        await page.keyboard.type(`Line ${index + 1}`);
        await page.keyboard.press('Shift+Enter');
      }
      const grown = (await field.boundingBox())!.height;
      const max = await field.evaluate((node) =>
        Number.parseFloat(getComputedStyle(node).maxHeight),
      );
      expect(grown).toBeGreaterThan(rest + line);
      expect(grown).toBeLessThanOrEqual(max + 1);
      await expect.poll(() => pinned(composer, scroller)).toBe(true);
      await expect(entries.first()).toBeAttached();
      await page.screenshot({ path: await capturePath(`comments-composer-${width}-${theme}.png`) });
    });

test('the on-screen keyboard shrinks the Comments message area and the reply field, not the composer bar', async ({
  page,
}) => {
  const { panel, scroller } = await openLongThread(page, 390, 'light');
  const composer = panel.locator('.conversation-composer');
  const field = composer.locator('.rich-input-field');
  const resting = (await composer.boundingBox())!.height;
  // A short viewport stands in for the on-screen keyboard: the visible area shrinks.
  await page.setViewportSize({ width: 390, height: 420 });
  await field.click();
  await expect(field).toBeFocused();
  await expect.poll(() => pinned(composer, scroller)).toBe(true);
  const [bar, box] = await Promise.all([composer.boundingBox(), scroller.boundingBox()]);
  // The 44px reply field gives way to one line (and its 14px of padding) in a short viewport.
  const line = await lineHeight(field);
  expect(Math.abs(resting - bar!.height - (44 - (line + 14)))).toBeLessThanOrEqual(1);
  // The composer is fully on screen and messages keep room above it.
  expect(box!.height - bar!.height).toBeGreaterThan(line * 2);
  // The last message stays reachable above the composer. The sheet is bounded, so at the end of the
  // scroll it can leave less room than the message is tall: the message then fills that room and
  // ends on the composer.
  await scroller.evaluate((node) => {
    node.scrollTop = node.scrollHeight;
  });
  await expect
    .poll(() =>
      panel
        .getByTestId('comment-entry')
        .last()
        .evaluate((node) => {
          const body = node.closest('.discussion-region')!.getBoundingClientRect();
          const bar = node
            .closest('.comments-panel')!
            .querySelector('.conversation-composer')!
            .getBoundingClientRect();
          const item = node.getBoundingClientRect();
          const room = bar.top - body.top;
          const shown = Math.min(item.bottom, bar.top) - Math.max(item.top, body.top);
          return item.bottom <= bar.top + 1 && shown >= Math.min(item.height, room) - 1;
        }),
    )
    .toBe(true);
  await page.screenshot({ path: await capturePath('comments-composer-390-focused-short.png') });
});
