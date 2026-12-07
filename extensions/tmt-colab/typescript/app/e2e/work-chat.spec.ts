import { expect, test } from '@playwright/test';

// A page under a team's Work page joins that page's Chat (#7314) through a second page binding:
// it opens only while asked for, closes with the Chat window or the route, and a viewer who
// cannot write the Work page stays on the page's own thread.
const fixture = '/test/work-chat-browser.tsx';
const events = (page: import('@playwright/test').Page) =>
  page.evaluate(async (path) => (await import(path)).events as string[], fixture);

test('the Work page binding opens with the Chat window and closes with it and the route', async ({
  page,
}) => {
  await page.goto('/');
  const state = page.locator('#work-chat output');
  await page.evaluate(async (path) => (await import(path)).mountWorkChat(undefined), fixture);
  await expect(state).toHaveText('none');
  expect(await events(page)).toEqual([]);
  // The window opens: one binding, subscribed once.
  await page.evaluate(async (path) => (await import(path)).mountWorkChat('work-page'), fixture);
  await expect(state).toHaveText('ready');
  expect(await events(page)).toEqual(['open:work-page', 'subscribe']);
  // The window closes: the binding closes, and nothing opens again.
  await page.evaluate(async (path) => (await import(path)).mountWorkChat(undefined), fixture);
  await expect(state).toHaveText('none');
  expect(await events(page)).toEqual(['open:work-page', 'subscribe', 'unsubscribe', 'close']);
  // Leaving the route while it is open closes it too.
  await page.evaluate(async (path) => (await import(path)).mountWorkChat('work-page'), fixture);
  await expect(state).toHaveText('ready');
  await page.evaluate(async (path) => (await import(path)).unmountWorkChat(), fixture);
  expect((await events(page)).slice(-2)).toEqual(['unsubscribe', 'close']);
  expect((await events(page)).filter((event) => event === 'close')).toHaveLength(2);
});

test('a viewer who cannot write the Work page stays on the page and the binding closes', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(
    async (path) => (await import(path)).mountWorkChat('work-page', false),
    fixture,
  );
  await expect(page.locator('#work-chat output')).toHaveText('unavailable');
  expect(await events(page)).toEqual(['open:work-page', 'close']);
});
