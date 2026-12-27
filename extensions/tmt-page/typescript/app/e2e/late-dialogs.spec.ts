import { expect, test, type Page, type Route } from '@playwright/test';
import { pageAction } from '../test/page-actions.js';

// The dialogs a person opens with a click are one late chunk (`src/late-dialogs.tsx`), so first
// paint does not carry them. These tests hold, drop or watch that chunk's files.
const FILES = /\/assets\/dialogs-[\w-]+\.(js|css)$/;

/** Answers the late files with `answer` and lists the ones asked for. */
async function lateFiles(page: Page, answer: (route: Route) => Promise<void>) {
  const asked: string[] = [];
  await page.route(FILES, async (route) => {
    asked.push(new URL(route.request().url()).pathname);
    await answer(route);
  });
  return asked;
}

async function openList(page: Page, size: 'work' | 'unmanaged' = 'work') {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(async (size) => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList(size);
  }, size);
  await expect(page.locator('#list-fixture .page-list-table [data-page-id]').first()).toBeVisible();
}
const newPage = (page: Page) =>
  page.locator('#list-fixture').getByRole('button', { name: 'New page', exact: true });

/** Waits until every idle callback asked for so far has run. */
const idle = (page: Page) =>
  page.evaluate(() => new Promise<void>((done) => requestIdleCallback(() => done())));

test('an owner has the dialogs once the app is idle, and the first click shows one at once', async ({
  page,
}) => {
  const asked = await lateFiles(page, (route) => route.continue());
  const loaded = page.waitForResponse((response) => /dialogs-[\w-]+\.js$/.test(response.url()));
  await openList(page);
  await (await loaded).finished();
  await idle(page);
  const before = asked.length;
  await newPage(page).click();
  await expect(page.getByRole('dialog', { name: 'New page' })).toBeVisible();
  expect(asked.length, 'the click asked for nothing more').toBe(before);
});

test('a person who cannot manage the space loads no dialog on idle', async ({ page }) => {
  const asked = await lateFiles(page, (route) => route.continue());
  await openList(page, 'unmanaged');
  // The app's own idle load, if it had one, was asked for before these.
  await idle(page);
  await idle(page);
  expect(asked).toEqual([]);
});

test('a slow dialog says it is opening, then takes focus and gives it back', async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((done) => (release = done));
  await lateFiles(page, async (route) => {
    await held;
    await route.continue();
  });
  await openList(page);
  await newPage(page).click();
  await expect(page.getByRole('dialog', { name: 'Opening…' })).toBeVisible();
  release();
  const dialog = page.getByRole('dialog', { name: 'New page' });
  await expect(dialog.getByRole('textbox', { name: 'Title' })).toBeFocused();
  await expect(page.getByRole('dialog')).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(newPage(page)).toBeFocused();
});

// After an upgrade an open tab asks for files the server no longer has.
test('a dialog whose files are gone says to reload and keeps the draft', async ({ page }) => {
  let gone = true;
  const asked = await lateFiles(page, (route) =>
    gone ? route.fulfill({ status: 404, body: '' }) : route.continue(),
  );
  await page.goto('/test/metadata-browser.html');
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Metadata page' }),
  ).toBeVisible();
  await (await pageAction(page, 'Source')).click();
  const source = page.getByRole('textbox', { name: 'Page source', exact: true });
  const draft = `${await source.inputValue()}\n<p>Keep this draft.</p>`;
  await source.fill(draft);
  await page.getByRole('button', { name: 'Close Source', exact: true }).click();
  await (await pageAction(page, 'Questions…')).click();
  const failed = page.getByRole('dialog', { name: 'This could not be opened' });
  await expect(failed).toContainText('reload the page');
  await expect(failed.getByRole('button', { name: 'Reload' })).toBeVisible();
  expect(asked.length).toBeGreaterThan(0);
  await page.keyboard.press('Escape');
  await expect(failed).toBeHidden();
  await (await pageAction(page, 'Source')).click();
  await expect(source).toHaveValue(draft);
  await page.getByRole('button', { name: 'Close Source', exact: true }).click();
  // The files are back, and a reload is what brings the dialog.
  gone = false;
  await page.reload();
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Metadata page' }),
  ).toBeVisible();
  await (await pageAction(page, 'Questions…')).click();
  await expect(page.getByRole('dialog', { name: 'Questions', exact: true })).toBeVisible();
});
