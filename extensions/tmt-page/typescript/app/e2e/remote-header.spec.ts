import { moreAction, pageAction } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';

async function fixture(
  page: Page,
  input: {
    count?: number;
    hidden?: boolean;
    home?: boolean;
    unconfirmed?: boolean;
    pending?: boolean;
    management?: boolean;
  } = {},
) {
  await page.goto('/');
  await page.evaluate(async (input) => {
    const path = '/test/remote-header-browser.tsx';
    await (await import(path)).mount(input);
  }, input);
}
async function readCount(page: Page) {
  return page.evaluate(async () => {
    const path = '/test/remote-header-browser.tsx';
    return (await import(path)).reads();
  });
}
async function capture(page: Page, name: string) {
  const directory = process.env.COLAB_REMOTE_HEADER_CAPTURES;
  if (!directory) return;
  mkdirSync(directory, { recursive: true });
  await page.screenshot({ path: `${directory}/${name}.png` });
}
/** The menu's pairing line (#7026) carries Remote's count: Colab draws no chip, tooltip or More entry
 * of its own. The closed menu keeps it in the tree, so its text reads without opening it. */
const pairing = (page: Page) => page.locator('#remote-header-fixture .tmt-ui-rail-pairing');
async function openMenu(page: Page) {
  const pill = page
    .locator('#remote-header-fixture')
    .getByRole('button', { name: /^tmt · / })
    .locator('visible=true')
    .first();
  if ((await pill.getAttribute('aria-expanded')) !== 'true') await pill.click();
  await expect(pairing(page)).toBeVisible();
  return pairing(page);
}
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`the menu's pairing line counts live sessions and opens Remote ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await fixture(page, { home: true });
      await expect(pairing(page)).toHaveText('Paired · 3 live sessions');
      await expect.poll(() => readCount(page)).toBe(1);
      // One Remote count, in the menu: no chip, no tooltip rows, no Remote control in the bar.
      await expect(
        page.locator('#remote-header-fixture').getByRole('button', { name: /^Remote:/ }),
      ).toHaveCount(0);
      await expect(page.locator('#remote-header-fixture .remote-header-chip')).toHaveCount(0);
      const line = await openMenu(page);
      await capture(page, `count-3-${width}-${theme}`);
      await line.hover();
      await expect(page.getByText('This browser · 1 session · active now')).toHaveCount(0);
      expect(await readCount(page)).toBe(1);
      await page.route('**/settings', (route) =>
        route.fulfill({ body: '<h1>Remote settings destination</h1>', contentType: 'text/html' }),
      );
      await line.click();
      await expect(page).toHaveURL(new URL('/settings', page.url()).href);
    });
    test(`zero, one, unconfirmed and hidden stay distinct ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      for (const count of [0, 1]) {
        await fixture(page, { count, home: true });
        const settings = new URL('/settings', page.url()).href;
        // A confirmed count, even zero, says this browser is paired; a positive count is named.
        // Either way the line opens Remote's settings, where the sessions are listed.
        await expect(pairing(page)).toHaveText(count ? 'Paired · 1 live session' : 'Paired');
        await expect(await openMenu(page)).toHaveAttribute('href', settings);
        await capture(page, `count-${count}-${width}-${theme}`);
      }
      // Without a confirmed count (the read failed, or there is no Remote source) Colab cannot say
      // this browser is paired, and the line opens the rail's Remote instead of its settings.
      for (const input of [{ unconfirmed: true }, { hidden: true }]) {
        await fixture(page, { ...input, home: true });
        await expect(pairing(page)).toHaveText('Not paired');
        await expect(await openMenu(page)).toHaveAttribute(
          'href',
          new URL('/remote/', page.url()).href,
        );
        await page.keyboard.press('Escape');
        await capture(page, `unconfirmed-${Object.keys(input)[0]}-${width}-${theme}`);
      }
      expect(await readCount(page)).toBe(0);
    });
  }

test('mount and visible are the only triggers, and concurrent triggers join one read', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await fixture(page, { home: true });
  await expect(pairing(page)).toHaveText('Paired · 3 live sessions');
  expect(await readCount(page)).toBe(1);
  await page.evaluate(async () => {
    const path = '/test/remote-header-browser.tsx';
    const f = await import(path);
    f.hold();
    f.setCount(1);
    f.visibility(false);
  });
  expect(await readCount(page)).toBe(1);
  await page.evaluate(async () => {
    const path = '/test/remote-header-browser.tsx';
    const f = await import(path);
    f.visibility(true);
    // A second visibility change while the read is held joins it.
    f.visibility(true);
  });
  await expect.poll(() => readCount(page)).toBe(2);
  // Hovering the line reads nothing: it has no tooltip of rows to refresh.
  await (await openMenu(page)).hover();
  expect(await readCount(page)).toBe(2);
  await page.keyboard.press('Escape');
  await page.evaluate(async () => {
    const path = '/test/remote-header-browser.tsx';
    (await import(path)).resume();
  });
  await expect(pairing(page)).toHaveText('Paired · 1 live session');
  await page.evaluate(async () => {
    const path = '/test/remote-header-browser.tsx';
    const f = await import(path);
    f.refuse();
    f.visibility(true);
  });
  await expect(pairing(page)).toHaveText(/^(Paired|Not paired)$/);
  expect(await readCount(page)).toBe(3);
});

test('a pending snapshot does not replace the open More menu or its focused row', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await fixture(page, { pending: true });
  const more = page.getByRole('button', { name: 'More', exact: true });
  await more.click();
  const source = page.getByRole('menuitem', { name: 'Source', exact: true });
  await source.focus();
  const original = await source.elementHandle();
  await page.evaluate(async () => {
    const path = '/test/remote-header-browser.tsx';
    (await import(path)).resume();
  });
  // The count reaches the pill's menu, not the open More menu, which has no Remote entry to replace.
  await expect(pairing(page)).toHaveText('Paired · 3 live sessions');
  await expect(page.getByRole('menuitem', { name: /^Remote:/ })).toHaveCount(0);
  await expect(source).toBeFocused();
  expect(await original!.evaluate((node) => node.isConnected)).toBe(true);
  expect(await readCount(page)).toBe(1);
});

test('page-action lookup finds an entry of the modal More that is already open', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await fixture(page);
  // The page title keeps the menu trigger.
  const more = moreAction(page.locator('#remote-header-fixture'));
  await more.click();
  await expect(await pageAction(page, 'Source')).toBeVisible();
  await expect(
    page.locator('[data-slot="dropdown-menu-content"], .tmt-ui-menu-surface[open]').first(),
  ).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(more).toBeFocused();
});

test('Manage captures the persistent More opener after the shared menu closes', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await fixture(page, { management: true });
  await (await pageAction(page, 'Manage page')).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Close Remote header', exact: true }).click();
  await expect(page.getByRole('button', { name: 'More', exact: true })).toBeFocused();
});

for (const width of [1440, 390])
  test(`the page bar keeps no Remote chip and More no Remote entry, and a Remote that cannot be confirmed shows a mark and a word at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await fixture(page);
    const bar = page.locator('#remote-header-fixture .tmt-ui-topbar');
    await expect(pairing(page)).toHaveText('Paired · 3 live sessions');
    await expect(bar.locator('.page-attention')).toHaveCount(0);
    await expect(bar.getByRole('button', { name: 'More', exact: true })).toHaveCount(0);
    await moreAction(page.locator('#remote-header-fixture')).click();
    const items = page.getByRole('menuitem');
    await expect(items.nth(0)).toHaveText(/^Comments/);
    await expect(items.nth(1)).toHaveText(/^Resources/);
    await expect(items.nth(2)).toHaveText('Questions…');
    await expect(items.nth(3)).toHaveText('Source');
    await expect(items.nth(4)).toHaveText('Export page');
    await expect(page.getByRole('menuitem', { name: /^Share…/ })).toHaveCount(0);
    await expect(page.getByRole('menuitem', { name: /^Remote:/ })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await fixture(page, { unconfirmed: true });
    const mark = bar.locator('.page-attention[data-attention="remote"]');
    await expect(mark).toContainText('Remote offline');
    await expect(mark.locator('[aria-hidden]')).toHaveText('△');
    if (width < 480)
      expect((await mark.locator('.page-attention-word').boundingBox())!.width).toBeLessThanOrEqual(
        1,
      );
  });
