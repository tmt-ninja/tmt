import { expect, test, type Page } from '@playwright/test';
import { pageAction } from '../test/page-actions.js';
import { countRenders, frames, quiet, renders } from './component-renders.js';
import { sheetMarkers } from './sheet-markers.js';

/**
 * Typing in the Source editor of a page with many threads renders the editor and nothing else:
 * the page route, its thread panel and its other drawers are not rendered again for a keystroke.
 */
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );

test('typing in the Source editor renders only the editor', async ({ page }) => {
  await countRenders(page);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'largePage', { paragraphs: 200, threads: 60 });
  await expect(sheetMarkers(page)).toHaveCount(60);
  await (await pageAction(page, 'Source')).click();
  const area = page.locator('#source-edit:visible');
  await expect(area).toBeVisible();
  await area.focus();
  await area.evaluate((node: HTMLTextAreaElement) =>
    node.setSelectionRange(node.value.length, node.value.length),
  );
  const before = await quiet(page);
  const typed = 'abcdefghij';
  await page.keyboard.type(typed);
  await expect(area).toHaveValue(new RegExp(`${typed}$`));
  const after = await quiet(page);
  const caused = Object.fromEntries(
    Object.keys({ ...before, ...after }).map((name) => [
      name,
      (after[name] ?? 0) - (before[name] ?? 0),
    ]),
  );
  const { present } = await renders(page);
  // The watched parts are on the page, so a zero below is a skipped render, not a missing part.
  expect(present).toMatchObject({ OpenPage: 1, ThreadPanel: 1, SourceEditor: 1 });
  expect(present['BrowserDrawer:agents']).toBe(1);
  expect(caused.SourceEditor).toBe(typed.length);
  const others = Object.fromEntries(
    Object.entries(caused).filter(
      ([name]) => name !== 'SourceEditor' && name !== 'BrowserDrawer:source',
    ),
  );
  expect(others).toEqual(Object.fromEntries(Object.keys(others).map((name) => [name, 0])));
  // The Source drawer holds the editor and its Save, so it may render with it, never more.
  expect(caused['BrowserDrawer:source'] ?? 0).toBeLessThanOrEqual(typed.length);
});

test('unchanged scroll geometry does not render the page, dock or Chat turns', async ({ page }) => {
  await countRenders(page);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'chatPolish', 'messages');
  await (await pageAction(page, 'Chat')).click();
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  const before = await quiet(page);
  const { present } = await renders(page);
  expect(present).toMatchObject({ OpenPage: 1, PageFloatingActions: 1, ChatPanel: 1 });
  expect(present.CommentExchange).toBeGreaterThan(0);
  for (let i = 0; i < 30; i++) {
    await page.evaluate(() => window.dispatchEvent(new Event('scroll')));
    await frames(page);
  }
  const after = await quiet(page);
  for (const name of ['OpenPage', 'PageFloatingActions', 'ChatPanel', 'CommentExchange'])
    expect(after[name] - before[name], name).toBe(0);
});

// A new Chat message renders its own exchange only: the turns already in Chat are not rebuilt (#7064
// review: kept from the dock-era check, which also moved the dock).
test('a new Chat message renders without rebuilding unchanged turns', async ({ page }) => {
  await countRenders(page);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'chatPolish', 'messages');
  await (await pageAction(page, 'Chat')).click();
  const chat = page.getByTestId('chat-panel');
  await expect(chat).toBeVisible();
  const turns = await chat.locator('.tmt-chat-bubble-body').count();
  expect(turns).toBeGreaterThan(2);
  const before = await quiet(page);
  await run(page, 'conversation', {
    surface: 'chat',
    state: 'replied',
    message: 'A new admitted Chat message',
    reply: 'A fresh reply',
  });
  await expect(chat).toContainText('A new admitted Chat message');
  await expect(chat).toContainText('A fresh reply');
  const after = await quiet(page);
  const rendered = after.CommentExchange - before.CommentExchange;
  // The new exchange renders (its message, then its reply); none of the earlier turns does.
  expect(rendered).toBeGreaterThan(0);
  expect(rendered).toBeLessThanOrEqual(2);
});

test('cached Chat history follows read-only and connection changes while theme stays in CSS', async ({
  page,
}) => {
  await countRenders(page);
  await page.addInitScript(() => {
    document.documentElement.dataset.theme = 'light';
  });
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'chatPolish', 'messages');
  await (await pageAction(page, 'Chat')).click();
  const chat = page.getByTestId('chat-panel');
  const actions = chat.getByRole('button', { name: 'Message actions', exact: true });
  await expect(actions).toHaveCount(0);
  const body = chat.locator('.tmt-chat-bubble-body').first();
  const light = await body.evaluate((node) => getComputedStyle(node).color);
  const before = await quiet(page);
  await page.evaluate(() => {
    document.documentElement.dataset.theme = 'dark';
  });
  await expect.poll(() => body.evaluate((node) => getComputedStyle(node).color)).not.toBe(light);
  const themed = await quiet(page);
  expect(themed.CommentExchange - before.CommentExchange).toBe(0);
  await run(page, 'archive');
  await expect(actions).toHaveCount(0);
  await expect(chat.locator('.tmt-chat-bubble-body')).toHaveCount(3);
  await run(page, 'restore');
  await expect(actions).toHaveCount(0);
  await run(page, 'block');
  await expect(actions).toHaveCount(0);
  await expect(chat.locator('.tmt-chat-bubble-body')).toHaveCount(3);
});

test('a placement render after midnight refreshes Today without new Chat records', async ({
  page,
}) => {
  await page.clock.setFixedTime(new Date(2026, 10, 1, 12));
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'chatPolish', 'messages');
  await (await pageAction(page, 'Chat')).click();
  const days = page.getByTestId('chat-panel').locator('.chat-day');
  await expect(days.last()).toHaveText('Today');
  await page.clock.setFixedTime(new Date(2026, 10, 2, 12));
  await page.locator('#ask-page-fixture .frame-host').evaluate((host: HTMLElement) => {
    host.style.width = '70%';
    window.dispatchEvent(new Event('scroll'));
  });
  await expect(days.last()).not.toHaveText('Today');
  await expect(days).toHaveCount(2);
});
