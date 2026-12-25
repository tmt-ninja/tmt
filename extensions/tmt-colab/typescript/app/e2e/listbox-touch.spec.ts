import { expect, test, type Locator, type Page } from '@playwright/test';
import { destination } from '../test/ask-fixtures.js';

// A finger's tap chooses a row wherever the shared Listbox stands (#9338). WebKit gives a tap no click
// when `pointerdown` was prevented; Chromium does. So each case also reads that event, and the file
// passes in WebKit too: `TOUCH_ENGINE=webkit`.
const engine = process.env.TOUCH_ENGINE === 'webkit' ? 'webkit' : 'chromium';
test.use({
  browserName: engine,
  hasTouch: true,
  isMobile: true,
  viewport: { width: 390, height: 844 },
});

const id = (n: number) => `c01${String(n).padStart(5, '0')}-1111-4111-8111-000000000001`;

async function call(page: Page, path: string, method: string, ...args: unknown[]) {
  return page.evaluate(
    async ([path, method, args]) =>
      (await import(/* @vite-ignore */ path as string))[method as string](...(args as unknown[])),
    [path, method, args] as const,
  );
}

/** Taps the row and says whether the page kept the browser from making a click of it. */
async function tap(row: Locator) {
  await expect(row).toBeVisible();
  await row.evaluate((node) => {
    const seen = window as Window & { pressPrevented?: boolean };
    delete seen.pressPrevented;
    // After every handler of the page, on the window and in the bubble phase.
    window.addEventListener(
      'pointerdown',
      (event) => (seen.pressPrevented = event.defaultPrevented),
      {
        once: true,
      },
    );
    node.scrollIntoView({ block: 'nearest' });
  });
  const page = row.page();
  await row.tap();
  expect(
    await page.evaluate(() => (window as Window & { pressPrevented?: boolean }).pressPrevented),
  ).toBe(false);
}

test('a tap chooses a page for a new tab', async ({ page }) => {
  await page.goto('/');
  const origin = new URL(page.url()).origin;
  await page.route('**/colab/renderer.html', async (route) =>
    route.fulfill({ response: await route.fetch({ url: `${origin}/renderer.html` }) }),
  );
  await call(page, '/test/document-tabs-browser.tsx', 'mountTabs', `/colab/pages/${id(1)}`);
  await page.getByRole('button', { name: '1 tab', exact: true }).tap();
  await page.getByRole('button', { name: 'Open a page in a new tab' }).tap();
  const picker = page.getByRole('dialog', { name: 'Open a page in a new tab' });
  await tap(picker.getByRole('option', { name: /Core decisions/ }));
  await expect(picker).toHaveCount(0);
  await expect(page.getByRole('button', { name: '2 tabs', exact: true })).toBeVisible();
  await page.unrouteAll({ behavior: 'wait' });
});

test('a tap chooses a page in the page search', async ({ page }) => {
  await page.goto('/');
  await call(page, '/test/page-list-browser.tsx', 'mountPageList');
  const search = page.locator('#list-fixture').getByRole('combobox', { name: 'Search pages' });
  await search.tap();
  await page.keyboard.type('project:design');
  await tap(page.getByRole('option', { name: /^design \(\d+\)$/ }));
  await expect(
    page.locator('#list-fixture [data-kind=project]').filter({ hasText: 'project:design' }),
  ).toBeVisible();
});

test('a tap chooses who receives the answers', async ({ page }) => {
  await page.goto('/test/question-recipient-browser.html');
  await page.locator('.question-recipient-trigger').tap();
  await tap(page.getByRole('option', { name: 'Next builder' }));
  await expect(page.locator('.question-recipient-trigger')).toHaveText(/Next builder/);
});

for (const surface of ['chat', 'annotation'])
  test(`a tap mentions an agent in the message box, and typing goes on (${surface})`, async ({
    page,
  }) => {
    const fixture = '/test/annotation-browser.tsx';
    await page.goto('/');
    await call(page, fixture, 'setSurface', surface);
    await call(page, fixture, 'setAgents', [{ ...destination(), agentName: 'alpha' }]);
    await call(page, fixture, 'setCreator', false);
    await call(page, fixture, 'setDirectory', 'ok');
    await call(page, fixture, 'mount', 'accepted');
    const input = page.getByRole('combobox', { name: 'Message', exact: true });
    await expect(page.locator('.annotation-hint[role="status"]')).not.toContainText('Checking');
    await input.tap();
    await page.keyboard.type('Look, @al');
    await tap(page.getByRole('option', { name: /alpha/ }));
    await expect(input).toContainText('@alpha');
    // The focus never left the box, so the screen keyboard stays.
    await expect(input).toBeFocused();
    await page.keyboard.type('now');
    await expect(input).toHaveText(/^Look, @alpha.* now$/);
  });
