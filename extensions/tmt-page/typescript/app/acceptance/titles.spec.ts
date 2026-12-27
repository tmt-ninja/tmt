import { backToPageList, homeList, workLanding, showAllPages } from '../test/home-list.js';
import { pageAction } from '../test/page-actions.js';
import { expect, test, type Page, type TestInfo } from '@playwright/test';
import { openColab, pairBrowser, startDoor } from './harness/browser.js';
import { createPage, freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

async function captureHeader(page: Page, testInfo: TestInfo, screen: 'page' | 'home') {
  const bar = page.locator('.tmt-ui-topbar:visible');
  await expect(bar).toHaveCount(1);
  for (const theme of ['light', 'dark']) {
    await page.evaluate((value) => {
      document.documentElement.dataset.theme = value;
    }, theme);
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await expect(bar).toHaveCSS('height', width === 390 ? '56px' : '62px');
      // The bar's pill carries the mark at every width (#7026).
      await expect(page.locator('.tmt-ui-shell-open-mark .tmt-brand-mark')).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      await expect(bar.getByRole('button', { name: /^tmt · / })).toBeVisible();
      if (screen === 'page') {
        const connection = bar.locator('.page-connection');
        await expect(connection).toHaveText('Private · Live');
        // Share and More are beside the title while it is in view.
        await expect(bar.getByRole('navigation', { name: 'Page actions' })).toHaveCount(0);
        const actions = page.getByRole('navigation', { name: 'Page actions' });
        const share = actions.getByRole('button', { name: 'Share', exact: true });
        await expect(share).toBeInViewport();
        await expect(share).toHaveAccessibleDescription('Private · Live');
        const more = actions.getByRole('button', { name: 'More', exact: true });
        await expect(more).toBeInViewport();
        await more.click();
        const menu = actions.getByRole('menu');
        for (const name of [
          /^Comments\b/,
          /^Resources\b/,
          'Agent status',
          'Files 0',
          'Source',
          'Put under a page…',
          'Archive…',
        ])
          await expect(menu.getByRole('menuitem', { name, exact: true })).toBeVisible();
        await expect(menu.getByRole('menuitem', { name: /^Remote:/ })).toHaveCount(0);
        await expect(menu.getByRole('menuitem', { name: /^Share…/ })).toHaveCount(0);
        await page.screenshot({
          path: testInfo.outputPath(`page-more-${width}-${theme}.png`),
          animations: 'disabled',
        });
        await page.keyboard.press('Escape');
        await expect(menu).toHaveCount(0);
        await expect(more).toBeFocused();
      }
      await page.screenshot({
        path: testInfo.outputPath(`one-row-${screen}-${width}-${theme}.png`),
      });
    }
  }
  await page.setViewportSize({ width: 1440, height: 900 });
}

test.afterEach(disposeActiveWorlds);
test('native page titles fill missing visible home labels without opening the page', async () => {
  const testInfo = test.info();
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const title = 'Planning & <notes>';
    const created = createPage(world, title, '<p>Title acceptance.</p>');
    const browser = await pairBrowser(world, 'title-browser');
    const sent: string[] = [];
    browser.context.on('page', (page) =>
      page.on('websocket', (socket) => {
        if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
        socket.on('framesent', ({ payload }) => {
          if (typeof payload === 'string') {
            const frame = JSON.parse(payload) as { type: string };
            sent.push(frame.type);
          }
        });
      }),
    );
    const page = await openColab(door, browser);
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(workLanding(page)).toBeVisible();
    await backToPageList(page);
    await showAllPages(page);
    const row = () => page.locator(`[data-page-id="${created.pageId}"]`);
    await expect(row().getByRole('link')).toHaveText(title);
    expect(sent).toContain('hello');
    expect(sent).not.toContain('subscribe');
    await row().getByRole('link').click();
    await expect(
      page
        .locator('.page-mobile-title')
        .getByRole('heading', { name: `W-1 ${title}`, exact: true }),
    ).toBeVisible();
    await expect(page).toHaveTitle(`${title} · Work`);
    await expect.poll(() => sent.filter((type) => type === 'subscribe').length).toBe(1);
    await captureHeader(page, testInfo, 'page');
    await (await pageAction(page, 'Manage page')).click();
    const dialog = page.getByRole('dialog', { name: title, exact: true });
    await expect(dialog.getByRole('heading', { name: title, exact: true })).toBeVisible();
    await expect(dialog.getByText('Active', { exact: true })).toBeVisible();
    await expect(dialog.getByText(`Page ID: ${created.pageId}`, { exact: true })).toBeHidden();
    for (const theme of ['light', 'dark']) {
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        await page.screenshot({ path: testInfo.outputPath(`title-dialog-${width}-${theme}.png`) });
        expect(await dialog.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      }
    }
    await page.setViewportSize({ width: 1440, height: 900 });
    await dialog.getByRole('button', { name: `Close ${title}`, exact: true }).click();
    await backToPageList(page);
    await showAllPages(page);
    await expect(row().getByRole('link')).toHaveText(title);
    await expect(page).toHaveTitle('Work');
    await page.reload();
    await expect(row().getByRole('link')).toHaveText(title);
    await captureHeader(page, testInfo, 'home');
    for (const theme of ['light', 'dark']) {
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        await page.screenshot({ path: testInfo.outputPath(`title-home-${width}-${theme}.png`) });
        expect(await row().evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      }
    }
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(homeList(page)).toBeVisible();
    await row()
      .getByRole('button', { name: `More for ${title}`, exact: true })
      .click();
    await browser.context.grantPermissions(['clipboard-read', 'clipboard-write'], {
      origin: new URL(page.url()).origin,
    });
    await page.getByRole('menuitem', { name: 'Copy page ID', exact: true }).click();
    await expect
      .poll(() => page.evaluate(() => navigator.clipboard.readText()))
      .toBe(created.pageId);
    const other = await pairBrowser(world, 'other-title-browser');
    const otherPage = await openColab(door, other);
    await expect(workLanding(otherPage)).toBeVisible();
    await backToPageList(otherPage);
    await showAllPages(otherPage);
    await expect(
      otherPage.locator(`[data-page-id="${created.pageId}"]`).getByRole('link'),
    ).toHaveText(title);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
  });
});
