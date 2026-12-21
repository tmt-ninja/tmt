import { fixturePage, runAsk as run } from './ask-fixture.js';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { pageAction } from '../test/page-actions.js';
import { captureForReview, capturePath, reviewScreenshot } from './captures.js';
import { text } from '../src/strings.js';

// A line an agent asked to type into another member's terminal (#7184): the owner's browser
// answers it inline in that agent's Chat; no other session sees it.
async function open(page: Page, owner = true, seed: Record<string, unknown> = {}) {
  await page.goto(fixturePage);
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
for (const theme of ['light', 'dark'] as const)
  for (const width of [1440, 390])
    test(`the waiting line shows in the agent's Chat: ${theme} ${width}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.setViewportSize({ width, height: 900 });
      const { chat } = await open(page);
      const waiting = card(chat);
      await expect(waiting).toHaveAttribute('data-state', 'pending');
      await expect(allow(waiting)).toBeEnabled();
      await expect(decline(waiting)).toBeEnabled();
      await waiting.scrollIntoViewIfNeeded();
      await reviewScreenshot(page, `terminal-send-chat-${theme}-${width}.png`);
    });

for (const state of ['denied', 'expired'] as const)
  test(`a focused terminal request hands focus to its ${state} outcome (#8503, #8504)`, async ({
    page,
  }) => {
    await page.clock.install();
    await page.setViewportSize({ width: 390, height: 844 });
    const { id, chat } = await open(page, true, { minutes: 1 });
    await run(page, 'seedTerminalSend', { line: 'echo review-two' });
    await page.clock.fastForward(4100);
    await expect(card(chat)).toHaveCount(2);
    await decline(chat).first().focus();
    if (state === 'denied') await page.keyboard.press('Enter');
    else await page.clock.fastForward(61000);
    const outcome = card(chat).first();
    await expect(outcome).toHaveAttribute('data-state', state);
    await expect(outcome).toBeFocused();
    const box = await outcome.boundingBox();
    const pending = await card(chat).last().boundingBox();
    expect(box!.x).toBeCloseTo(pending!.x, 0);
    expect(box!.width).toBeCloseTo(pending!.width, 0);
    const summary = outcome.locator('.terminal-send-summary');
    expect(await summary.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    const when = await outcome.locator('.terminal-send-when').boundingBox();
    const target = await outcome.locator('.terminal-send-target').boundingBox();
    expect(target!.y + target!.height <= when!.y || target!.x + target!.width <= when!.x).toBe(
      true,
    );
    await page.keyboard.press('Tab');
    await expect(allow(chat)).toBeFocused();
    expect((await run(page, 'terminalSendProof')).answers).toEqual(
      state === 'denied' ? [[id, false]] : [],
    );
  });

test('a double press answers once, and the card settles in Chat', async ({ page }) => {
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
  if (captureForReview)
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
  if (captureForReview)
    await card(chat).screenshot({ path: capturePath('terminal-send-declined-390.png') });
});

test('an expired line still reaches the agent’s Chat', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { chat } = await open(page, true, { minutes: 0 });
  await expect(card(chat)).toHaveAttribute('data-state', 'expired');
});

test('a session that is not the owner sees nothing and never asks', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { chat } = await open(page, false);
  await expect(chat).toBeVisible();
  await expect(card(page.locator('body'))).toHaveCount(0);
  await reviewScreenshot(page, 'terminal-send-non-owner.png');
  expect(await run(page, 'terminalSendProof')).toEqual({ reads: 0, answers: [] });
});
