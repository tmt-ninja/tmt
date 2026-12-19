import { expect, test, type Page } from '@playwright/test';
import { captureForReview, capturePath } from './captures.js';

const fixture = '/test/reply-notifications-browser.ts';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const action = (page: Page) =>
  page.locator('.tmt-side-rail').getByRole('button', { name: /^Chat(?: · Unread)?$/ });
async function mount(page: Page) {
  await page.goto('/test/reply-notifications.html');
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect(action(page)).toBeVisible();
}
for (const width of [320, 390, 1440])
  for (const theme of ['light', 'dark'] as const) {
    test.describe(`${width} ${theme}`, () => {
      test.use({ viewport: { width, height: 900 }, colorScheme: theme });
      test('one press opens at end; unread survives toast dismissal and is cleared by reading, with focus return', async ({
        page,
      }) => {
        await mount(page);
        const select = page.getByRole('button', { name: 'Selection mode', exact: true });
        const original = await page.locator('.tmt-side-rail').boundingBox();
        await run(page, 'arrive', { destination: 'Chat', foreign: true });
        await expect(action(page)).toHaveAccessibleName('Chat');
        await run(page, 'arrive', { destination: 'Thread', human: true });
        await expect(action(page)).toHaveAccessibleName('Chat');
        await page.getByRole('button', { name: 'Dismiss Thread reply', exact: true }).click();
        await run(page, 'arrive', { destination: 'Chat', body: 'Unread Chat arrival' });
        await expect(action(page)).toHaveAccessibleName('Chat · Unread');
        await expect(action(page).locator('.tmt-side-rail-dot')).toHaveAttribute(
          'aria-hidden',
          'true',
        );
        await expect(action(page).locator('.tmt-side-rail-dot')).toHaveText('');
        const unreadButton = (await action(page).boundingBox())!;
        const dot = (await action(page).locator('.tmt-side-rail-dot').boundingBox())!;
        if (width > 760) {
          expect(unreadButton.width).toBe(40);
          expect(unreadButton.height).toBe(40);
        } else {
          // A phone's bar button takes its item's whole share of the bar (#7026).
          const item = (await action(page)
            .locator('xpath=ancestor::*[contains(@class,"tmt-side-rail-item")][1]')
            .boundingBox())!;
          expect(unreadButton.width).toBeCloseTo(item.width, 0);
        }
        expect(dot.width).toBe(8);
        expect(dot.height).toBe(8);
        if (width > 760) {
          // The column's dot sits the token inset in from its button's top and end edges, inside
          // its border (#7026).
          const inset = await action(page)
            .locator('.tmt-side-rail-dot')
            .evaluate((node) => {
              const parent = (node as HTMLElement).offsetParent as HTMLElement;
              const box = parent.getBoundingClientRect();
              const own = node.getBoundingClientRect();
              const edge = getComputedStyle(parent);
              return {
                top: own.top - box.top - parseFloat(edge.borderTopWidth),
                end: box.right - own.right - parseFloat(edge.borderRightWidth),
                token: parseFloat(
                  getComputedStyle(document.documentElement).getPropertyValue('--tmt-ui-space-xs'),
                ),
              };
            });
          expect(inset.top).toBeCloseTo(inset.token, 0);
          expect(inset.end).toBeCloseTo(inset.token, 0);
        } else {
          // On a phone's bar the dot marks the icon's top end corner, as in m6, clear of the name
          // under it (#7026).
          const icon = (await action(page)
            .locator('.tmt-ui-icon-action-icon > svg')
            .boundingBox())!;
          const name = (await action(page).locator('.tmt-side-rail-label').boundingBox())!;
          expect(dot.y).toBeCloseTo(icon.y, 0);
          expect(dot.x + dot.width).toBeCloseTo(icon.x + icon.width, 0);
          expect(dot.y + dot.height).toBeLessThanOrEqual(name.y);
        }
        await expect(action(page).locator('.tmt-side-rail-dot')).toHaveCSS('outline-width', '2px');
        await action(page).hover();
        await expect(
          page
            .locator('.tmt-ui-icon-action-tooltip:popover-open')
            .filter({ hasText: 'Chat · Unread' }),
        ).toBeVisible();
        await page.getByRole('button', { name: 'Dismiss Chat reply', exact: true }).click();
        await expect(page.locator('.tmt-ui-notification')).toHaveCount(0);
        await expect(action(page)).toHaveAccessibleName('Chat · Unread');
        // The decorative dot never changes the dock layout.
        const after = await page.locator('.tmt-side-rail').boundingBox();
        expect(after!.width).toBeCloseTo(original!.width, 0);
        expect(after!.x).toBeCloseTo(original!.x, 0);
        expect(after!.y).toBeCloseTo(original!.y, 0);
        const group = await page.locator('.tmt-side-rail').boundingBox();
        expect(group!.x).toBeGreaterThanOrEqual(0);
        expect(group!.x + group!.width).toBeLessThanOrEqual(width);
        if (captureForReview)
          await page.screenshot({ path: capturePath(`chat-unread-${width}-${theme}.png`) });
        await action(page).click();
        await expect(page.getByTestId('chat-panel')).toBeVisible();
        await expect(
          page.locator('.tmt-side-rail-item[data-id="chat"] .tmt-side-rail-dot'),
        ).toHaveCount(0);
        const input = page
          .getByTestId('chat-panel')
          .getByRole('combobox', { name: 'Message', exact: true });
        await input.fill('Keep this exact unsent draft.');
        const editor = await input.elementHandle();
        if (captureForReview)
          await page.screenshot({ path: capturePath(`chat-open-${width}-${theme}.png`) });
        await page.keyboard.press('Escape');
        await expect(page.getByTestId('chat-panel')).toBeHidden();
        await expect(action(page)).toBeFocused();
        if (captureForReview)
          await page.screenshot({ path: capturePath(`chat-cleared-${width}-${theme}.png`) });
        await action(page).click();
        await expect(
          page.locator('.tmt-side-panel .discussion-region[data-panel="chat"]'),
        ).toBeVisible();
        await expect(page.getByTestId('chat-panel')).toBeVisible();
        await expect(input).toHaveText('Keep this exact unsent draft.');
        expect(await input.evaluate((node, original) => node === original, editor)).toBe(true);
        // The dock and page remain interactive; closing Chat preserves its draft.
        await expect(action(page)).toBeVisible();
        await page
          .locator('.tmt-side-panel[aria-label="Page panel"]')
          .getByRole('button', { name: 'Close (Esc)', exact: true })
          .click();
        await expect(page.getByTestId('chat-panel')).toBeHidden();
        await expect(action(page)).toBeFocused();
        // Chat stays beside the pressed Selection mode (#6725); opening it leaves the mode.
        await select.click();
        await expect(select).toHaveAttribute('aria-pressed', 'true');
        await expect(action(page)).toBeVisible();
        await action(page).click();
        await expect(page.getByTestId('chat-panel')).toBeVisible();
        await expect(select).toHaveAttribute('aria-pressed', 'false');
      });
      test('closed retained history and reading older messages cannot clear a new reply; position survives reload', async ({
        page,
      }) => {
        await mount(page);
        await run(page, 'history', 'Chat');
        await action(page).click();
        const history = page.getByTestId('chat-panel').locator('.conversation-messages');
        await expect
          .poll(() =>
            history.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop),
          )
          .toBeLessThanOrEqual(24);
        await history.evaluate((node) => {
          node.scrollTop = 0;
          node.dispatchEvent(new Event('scroll', { bubbles: true }));
        });
        await run(page, 'arrive', {
          destination: 'Chat',
          body: 'Arrived while reading older history',
        });
        await expect(
          page.locator('.tmt-side-rail-item[data-id="chat"] .tmt-side-rail-dot'),
        ).toHaveCount(1);
        await page.keyboard.press('Escape');
        await expect(action(page)).toHaveAccessibleName('Chat · Unread');
        await run(page, 'arrive', {
          destination: 'Chat',
          body: 'Closed mounted history cannot read this',
        });
        await expect(action(page)).toHaveAccessibleName('Chat · Unread');
        await action(page).click();
        await expect(
          page.locator('.tmt-side-rail-item[data-id="chat"] .tmt-side-rail-dot'),
        ).toHaveCount(0);
        await page.keyboard.press('Escape');
        await page.reload();
        await run(page, 'mount');
        await expect(action(page)).toBeVisible();
        // Re-deliver the same verified reply identities after reloading the app.
        await run(page, 'arrive', { destination: 'Chat' });
        await run(page, 'arrive', { destination: 'Chat' });
        await expect(action(page)).toHaveAccessibleName('Chat');
        await run(page, 'arrive', { destination: 'Chat', body: 'New identity after reload' });
        await expect(action(page)).toHaveAccessibleName('Chat · Unread');
        await expect(page.getByTestId('chat-panel')).toHaveCount(0);
      });
    });
  }
