import { expect, test, type Locator, type Page } from '@playwright/test';
import { destination } from '../test/ask-fixtures.js';
import { capturePath } from './captures.js';
import { commentsRegion, openCard } from '../test/comments-region.js';
import { pageAction, showResolvedOn } from '../test/page-actions.js';

const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
const colors = (badge: Locator) =>
  badge.evaluate((element) => {
    const style = getComputedStyle(element);
    return { color: style.color, background: style.backgroundColor };
  });
/** WCAG contrast of two opaque `rgb()` colours. */
function contrast(foreground: string, background: string) {
  const luminance = (rgb: string) => {
    const [r, g, b] = (rgb.match(/\d+(\.\d+)?/g) ?? []).slice(0, 3).map((part) => {
      const value = Number(part) / 255;
      return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const [light, dark] = [luminance(foreground), luminance(background)].sort((a, b) => b - a);
  return (light + 0.05) / (dark + 0.05);
}

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`the discussion quote badge matches the page badge and clears the title: ${width}px ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto('/');
      await run(page, 'mount', {
        creator: true,
        agents: [{ ...destination(), agentName: 'Atlas', presence: 'active' }],
      });
      await run(page, 'annotationLook');
      const app = page.locator('#ask-page-fixture');
      const pageBadge = page
        .frameLocator('#ask-page-fixture iframe')
        .locator('.annotation-number')
        .first();
      await expect(pageBadge).toBeVisible();
      await (await pageAction(app, 'Comments')).click();
      // Comments opens to its cards (#7089); the first opens its thread's view.
      await openCard(page);
      const panel = page.getByTestId('comments-panel');
      const row = panel.locator('.discussion-quote').first();
      const badge = row.locator('.annotation-number');
      await expect(badge).toBeVisible();

      // The list row projects the one badge specification: same colours as the page's own badge.
      // The page renders its badge in a frame that may re-render, so compare until both settle.
      await expect
        .poll(async () => {
          const [onPage, inPanel] = [await colors(pageBadge), await colors(badge)];
          return onPage.color !== '' && JSON.stringify(onPage) === JSON.stringify(inPanel);
        })
        .toBe(true);
      const inPanel = await colors(badge);
      expect(contrast(inPanel.color, inPanel.background)).toBeGreaterThanOrEqual(4.5);

      // An 8px gap at least separates the badge from the row's text column.
      const gap = await row.locator('q').evaluate((text) => {
        const badge = text
          .parentElement!.querySelector('.annotation-number')!
          .getBoundingClientRect();
        return text.getBoundingClientRect().left - badge.right;
      });
      expect(gap).toBeGreaterThanOrEqual(8);
      expect(gap).toBeLessThanOrEqual(9);
      await app.getByTestId('comments-panel').screenshot({
        path: await capturePath(`3898-comments-badge-${width}-${theme}.png`),
      });
    });

test('the rail opens the thread in Comments: caption, title passage, turns, reply, Resolve in the caption', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  // The legacy preference selects All, including resolved threads.
  await showResolvedOn(page);
  await page.goto('/');
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await run(page, 'seedThread');
  await (await pageAction(page.locator('#ask-page-fixture'), 'Comments')).click();
  const drawer = commentsRegion(page);
  // Comments opens to its cards (#7089); the thread's card opens its view.
  await openCard(page);

  // The list is replaced; the panel shows the Comments tab with the thread's position (#7026).
  const tab = page
    .locator('#ask-page-fixture .tmt-side-panel:not([hidden])')
    .getByRole('tab', { name: /^Comments/ });
  await expect(tab).toHaveAttribute('aria-selected', 'true');
  await expect(drawer.locator('.discussion-position')).toHaveText('1 / 1');
  await expect(drawer.getByTestId('annotation-row')).toHaveCount(0);
  // An open thread has no state label; the static position and arrows stand in the header.
  await expect(drawer.getByTestId('discussion-state')).toHaveCount(0);
  await expect(drawer.locator('.discussion-position')).toHaveText('1 / 1');
  await expect(drawer.getByRole('button', { name: 'Previous', exact: true })).toBeDisabled();
  await expect(drawer.getByRole('button', { name: 'Next', exact: true })).toBeDisabled();
  const thread = drawer.getByTestId('comment-thread');
  // The title is the passage: its number and the quoted text, no heading of the first message.
  await expect(thread.locator('.discussion-title')).toHaveCount(0);
  const quote = thread.locator('.discussion-quote');
  await expect(quote.locator('.annotation-number')).toHaveText('1');
  await expect(quote.locator('q')).toHaveText('Exact selected text');
  await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
  const reply = thread.getByRole('combobox', { name: 'Message', exact: true });
  await expect(reply).toBeVisible();
  // The reply field is the shared chat composer's box, flush with the content column's edges: who is
  // asked over it, the text, then its actions row with Send at the end.
  const column = (await quote.boundingBox())!;
  const frame = thread.locator('.tmt-chat-composer-field');
  const box = (await frame.boundingBox())!;
  const field = (await frame.locator('.rich-input-field').boundingBox())!;
  // At rest it is 44px high: a line and a half of text under 10px of padding above and 4px below.
  expect(Math.abs(field.height - 44)).toBeLessThanOrEqual(1);
  expect(Math.abs(box.x - column.x)).toBeLessThanOrEqual(1);
  const send = thread.getByRole('button', { name: 'Send', exact: true });
  await expect(send).toHaveText('');
  const sendBox = (await send.boundingBox())!;
  expect(sendBox.y).toBeGreaterThanOrEqual(field.y + field.height - 1);
  expect(sendBox.y + sendBox.height).toBeLessThanOrEqual(box.y + box.height + 1);
  // Send ends the actions row on the box's 1px edge and 8px padding.
  expect(Math.abs(box.x + box.width - (sendBox.x + sendBox.width) - 9)).toBeLessThanOrEqual(1);
  const hint = (await thread.locator('.tmt-chat-composer-hint').boundingBox())!;
  expect(hint.y + hint.height).toBeLessThanOrEqual(box.y);
  // There is no footer: Resolve stands in the caption row, flips the status line and offers Reopen.
  await expect(thread.locator('.discussion-footer')).toHaveCount(0);
  const actions = drawer.locator('.discussion-caption-actions');
  await actions.getByRole('button', { name: 'Resolve', exact: true }).click();
  await expect(drawer.getByTestId('discussion-state')).toContainText('Resolved');
  await expect(actions.getByRole('button', { name: 'Reopen', exact: true })).toBeVisible();
  await expect(drawer.getByRole('tablist')).toHaveCount(0);
  // Show in the page scrolls to the passage; the non-modal panel stays beside or over it.
  await drawer.getByRole('button', { name: /^Show in the page/ }).click();
  await expect(commentsRegion(page)).toBeVisible();
  await expect(tab).toHaveAttribute('aria-selected', 'true');
});
