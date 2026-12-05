import { expect, test, type Locator, type Page } from '@playwright/test';
import { pageAction } from '../test/page-actions.js';
import { capturePath } from './captures.js';
import { text } from '../src/strings.js';

// A line an agent asked to type into another member's terminal (#7184): the owner's browser
// answers it inline in that agent's Chat and from Needs you; no other session sees it.
const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
async function open(page: Page, owner = true, seed: Record<string, unknown> = {}) {
  await page.goto('/');
  await run(page, 'mount', { terminalSends: owner });
  await run(page, 'conversation', { surface: 'chat', state: 'replied' });
  const id = (await run(page, 'seedTerminalSend', seed)) as string;
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  await (await pageAction(host, 'Chat')).click();
  const chat = page.getByTestId('chat-panel');
  await expect(chat).toBeVisible();
  return { id, chat };
}
const card = (scope: Locator) => scope.locator('.terminal-send');
const allow = (scope: Locator) =>
  scope.getByRole('button', { name: text.terminalSend.allow, exact: true });
const decline = (scope: Locator) =>
  scope.getByRole('button', { name: text.terminalSend.decline, exact: true });
const needsYou = (page: Page) => page.locator('.needs-you-header-trigger');
/** The dialog has finished sliding in before a capture. */
const arrived = (node: Locator) =>
  node.evaluate((element) =>
    Promise.all(
      element
        .getAnimations({ subtree: true })
        .filter((animation) => animation.effect?.getComputedTiming().iterations !== Infinity)
        .map((animation) => animation.finished),
    ),
  );

for (const theme of ['light', 'dark'] as const)
  for (const width of [1440, 390])
    test(`the waiting line shows in the agent's Chat and in Needs you: ${theme} ${width}`, async ({
      page,
    }) => {
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.setViewportSize({ width, height: 900 });
      const { chat } = await open(page);
      const waiting = card(chat);
      await expect(waiting).toHaveAttribute('data-state', 'pending');
      await expect(waiting).toContainText(text.terminalSend.title('Atlas', 'gui‑4 › Terminal 1'));
      await expect(waiting).toContainText('cargo test -p tmt-ops header::spinner');
      await expect(waiting).toContainText(text.terminalSend.expires(9));
      await expect(allow(waiting)).toBeEnabled();
      await expect(decline(waiting)).toBeEnabled();
      await expect(needsYou(page)).toBeVisible();
      await waiting.scrollIntoViewIfNeeded();
      await page.screenshot({ path: capturePath(`terminal-send-chat-${theme}-${width}.png`) });
      await needsYou(page).click();
      await expect(page.getByRole('menu').getByText(text.needsYouGroup('allow', 1))).toBeVisible();
      await page.getByRole('menuitem', { name: /cargo test/ }).click();
      const sheet = page.getByRole('dialog', { name: text.terminalSend.dialogTitle });
      await expect(allow(sheet)).toBeVisible();
      await arrived(sheet);
      await page.screenshot({ path: capturePath(`terminal-send-needs-you-${theme}-${width}.png`) });
    });

test('a double press answers once, and the card settles in Chat and leaves Needs you', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { id, chat } = await open(page);
  await run(page, 'holdTerminalAnswer');
  await allow(chat).click();
  await expect(allow(chat)).toBeDisabled();
  await allow(chat).click({ force: true });
  await run(page, 'finishTerminalAnswer');
  await expect(card(chat)).toHaveAttribute('data-state', 'typed');
  await expect(card(chat)).toContainText(text.terminalSend.outcome.typed);
  await expect(card(chat)).toContainText('Owner browser');
  expect(await run(page, 'terminalSendProof')).toMatchObject({ answers: [[id, true]] });
  await expect(needsYou(page)).toHaveCount(0);
  await card(chat).screenshot({ path: capturePath('terminal-send-allowed.png') });
});

test('a refused answer keeps the buttons and says why', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { chat } = await open(page);
  await run(page, 'holdTerminalAnswer');
  await decline(chat).click();
  await run(page, 'finishTerminalAnswer', { refuse: 'The terminal could not be reached.' });
  await expect(card(chat).getByRole('alert')).toHaveText('The terminal could not be reached.');
  await expect(decline(chat)).toBeEnabled();
  await expect(allow(chat)).toBeEnabled();
});

test('an answer on another device settles the open card without a reload', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  const { id, chat } = await open(page);
  await expect(allow(chat)).toBeVisible();
  await run(page, 'settleTerminalSendElsewhere', { sendId: id, allow: false });
  await expect(card(chat)).toHaveAttribute('data-state', 'denied', { timeout: 10_000 });
  await expect(card(chat)).toContainText(text.terminalSend.outcome.denied);
  await expect(card(chat)).toContainText('Phone');
  await expect(allow(chat)).toHaveCount(0);
  await card(chat).screenshot({ path: capturePath('terminal-send-declined-390.png') });
});

test('Needs you opens the same card, and its answer settles the Chat card too', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { id, chat } = await open(page);
  await needsYou(page).click();
  await page.getByRole('menuitem', { name: /cargo test/ }).click();
  const dialog = page.getByRole('dialog', { name: text.terminalSend.dialogTitle });
  await expect(allow(dialog)).toBeVisible();
  // The dialog is the only frame: no second bubble, avatar or byline inside it.
  await expect(dialog.locator('.conversation-turn')).toHaveCount(0);
  await dialog.screenshot({ path: capturePath('terminal-send-dialog.png') });
  await allow(dialog).click();
  await expect(card(dialog)).toHaveAttribute('data-state', 'typed');
  await expect(card(chat)).toHaveAttribute('data-state', 'typed');
  expect(await run(page, 'terminalSendProof')).toMatchObject({ answers: [[id, true]] });
});

test('an expired line shows how it ended and offers no buttons', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { chat } = await open(page, true, { minutes: 0 });
  await expect(card(chat)).toHaveAttribute('data-state', 'expired');
  await expect(card(chat)).toContainText(text.terminalSend.outcome.expired);
  await expect(allow(chat)).toHaveCount(0);
  await expect(needsYou(page)).toHaveCount(0);
});

test('a session that is not the owner sees nothing and never asks', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { chat } = await open(page, false);
  await expect(chat).toBeVisible();
  await expect(card(page.locator('body'))).toHaveCount(0);
  await expect(needsYou(page)).toHaveCount(0);
  await page.screenshot({ path: capturePath('terminal-send-non-owner.png') });
  expect(await run(page, 'terminalSendProof')).toEqual({ reads: 0, answers: [] });
});
