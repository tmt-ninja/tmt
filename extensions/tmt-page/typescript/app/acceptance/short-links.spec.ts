import { sidePanelAtRest } from '../test/page-actions.js';
import { discussionThread } from '../test/comments-region.js';
import { mkdir } from 'node:fs/promises';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { backToPageList, workLanding, showAllPages, workTabs } from '../test/home-list.js';
import { openShellMenu } from '../test/shell-menu.js';
import {
  createPage,
  pageAddress,
  freePort,
  openPage,
  run,
  selectInRenderer,
} from './harness/ask.js';
import {
  openReaderLink,
  pairBrowser,
  restartColab,
  restartRemote,
  startDoor,
} from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
test('real Colab keeps public short entries across admission, reload and history', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const created = createPage(
      world,
      'Short routing proof',
      '<h1 id="proof">Short route content</h1>',
    );
    const shown = JSON.parse(
      run(world, world.binaries.colab, ['show', created.pageId, '--json']),
    ) as { link: string; shortLink: string; path: string; spaceId: string };
    const canonical = new URL(pageAddress(created), door.origin).href;
    expect(shown.link).toBe(shown.shortLink);
    expect(new URL(shown.link).pathname).toBe(created.path);
    expect(new URL(shown.link).hash).toBe('');
    const device = await pairBrowser(world, 'short-owner', { talk: true });
    const page = await openPage(door, device, created);
    const proof = () => page.frameLocator('iframe').locator('#proof');
    await expect(proof()).toHaveText('Short route content');
    expect(page.url()).toBe(canonical);
    await page.reload();
    await expect(proof()).toHaveText('Short route content');
    expect(page.url()).toBe(canonical);
    // The page's ID route opens it too, and shows the same address (#8075).
    await page.goto(new URL(`/page/${created.pageId}`, door.origin).href);
    await expect(proof()).toHaveText('Short route content');
    await expect(page).toHaveURL(canonical);
    await selectInRenderer(page, '#proof');
    await page.getByTestId('selection-ask').click();
    const compose = page.getByRole('dialog', { name: 'Annotate selection' });
    await compose
      .getByRole('combobox', { name: 'Message', exact: true })
      .fill('Short thread proof');
    await sidePanelAtRest(page);
    await compose.getByRole('button', { name: 'Comment', exact: true }).click();
    const thread = discussionThread(page);
    await expect(thread.locator('.comment-body')).toHaveText('Short thread proof');
    const threadId = await thread.getAttribute('data-thread-id');
    expect(threadId).not.toBeNull();
    const threadUrl = `${canonical}#t=${threadId}`;
    // Bookmarks and signed messages keep their old URL. The door preserves the thread
    // and the paired browser opens the target without another admission.
    for (const path of [
      `/colab/p/${created.workNumber}`,
      `/colab/pages/${created.pageId}`,
      `/p/${created.pageId}`,
    ]) {
      await page.goto(door.origin + path + '#t=' + threadId);
      await expect(page.getByTestId('comment-thread').locator('.comment-body')).toHaveText(
        'Short thread proof',
      );
      await expect(page).toHaveURL(threadUrl);
    }
    await page.goto(threadUrl);
    await expect(page.getByTestId('comment-thread').locator('.comment-body')).toHaveText(
      'Short thread proof',
    );
    expect(page.url()).toBe(threadUrl);
    await page.goto(shown.link);
    await expect(proof()).toHaveText('Short route content');
    await backToPageList(page);
    await showAllPages(page);
    await expect(
      page.locator(`[data-page-id="${created.pageId}"]`).getByRole('link'),
    ).toBeVisible();
    expect(new URL(page.url()).pathname).toBe('/page/work/list');
    await page.goBack();
    await expect(workLanding(page)).toBeVisible();
    expect(new URL(page.url()).pathname).toBe('/page/');
    await page.goBack();
    await expect(proof()).toHaveText('Short route content');
    expect(page.url()).toBe(canonical);
    await page.goForward();
    await expect(workLanding(page)).toBeVisible();
    expect(new URL(page.url()).pathname).toBe('/page/');
    await page.goForward();
    await expect(
      page.locator(`[data-page-id="${created.pageId}"]`).getByRole('link'),
    ).toBeVisible();
    expect(new URL(page.url()).pathname).toBe('/page/work/list');
    await page.goto(
      `${door.mounts}colab/#space=${shown.spaceId}&path=%2Fpages%2F${created.pageId}`,
    );
    await expect(proof()).toHaveText('Short route content');
    expect(page.url()).toBe(canonical);
    await page.reload();
    await expect(proof()).toHaveText('Short route content');
    expect(page.url()).toBe(canonical);
    for (const route of ['/page', '/page/']) {
      await page.goto(new URL(route, door.origin).href);
      // Bare entries open Work. Check the exact entry before All pages changes the route.
      await expect(workLanding(page)).toBeVisible();
      expect(new URL(page.url()).pathname).toBe(route);
      await backToPageList(page);
      await showAllPages(page);
      await expect(
        page.locator(`[data-page-id="${created.pageId}"]`).getByRole('link'),
      ).toBeVisible();
    }
    // A fresh public response supplies the current private mount after either process restarts.
    for (const restart of [restartColab, restartRemote]) {
      await restart(world, door);
      await page.goto(shown.link);
      await expect(proof()).toHaveText('Short route content');
      expect(page.url()).toBe(canonical);
      await page.reload();
      await expect(proof()).toHaveText('Short route content');
      expect(page.url()).toBe(canonical);
    }
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, unknown>;
    colab(['share', 'mode', created.pageId, 'link', '--yes']);
    const added = colab(['share', 'link', 'add', created.pageId, '--yes']);
    const readerPath = added.readerPath as string;
    const capability = new URL(readerPath, door.origin);
    expect(capability.pathname).toBe(`/read/${added.linkId}`);
    expect(added.readerUrl).toBe(capability.href);
    const reader = await openReaderLink(world, door, readerPath, 'short-reader');
    await expect(reader.page.frameLocator('iframe').locator('#proof')).toHaveText(
      'Short route content',
    );
    expect(reader.page.url()).toBe(`${door.origin}${capability.pathname}`);
    expect(
      reader.requests.every(
        (request) => !request.url.includes('#') && !request.url.includes('seed='),
      ),
    ).toBe(true);
    expect((await fetch(`${door.mounts}colab/index.html`)).status).toBe(403);
    colab(['share', 'link', 'remove', created.pageId, String(added.linkId), '--yes']);
    await expect(
      reader.page.getByRole('heading', { name: 'Access ended', level: 2 }),
    ).toBeVisible();
    const requestCount = reader.requests.length;
    await reader.page.goto(shown.link);
    await expect(
      reader.page.getByRole('link', { name: 'Pair this browser', exact: true }),
    ).toBeVisible();
    await expect(
      reader.page.getByRole('link', { name: 'Pair this browser', exact: true }),
    ).toHaveAttribute('href', '/remote/');
    expect(reader.page.url()).toBe(shown.link);
    await expect(reader.page.locator('iframe')).toHaveCount(0);
    expect(
      reader.requests.slice(requestCount).some((request) => request.url.includes('/api/pages')),
    ).toBe(false);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
  });
});

async function captureRecovery(page: Page, route: string) {
  const directory = process.env.COLAB_RESTART_RECOVERY_CAPTURE_DIR;
  if (!directory) return;
  await mkdir(directory, { recursive: true });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    for (const theme of ['light', 'dark']) {
      await page.evaluate((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.screenshot({
        path: path.join(directory, `${route}-${width}-${theme}.png`),
        animations: 'disabled',
      });
    }
  }
}

test('an open Colab tab recovers its page and home list after Colab restarts', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const created = createPage(world, 'Restart recovery', '<h1 id="proof">Recovered page</h1>');
    const browser = await pairBrowser(world, 'restart-owner');
    const page = await openPage(door, browser, created);
    const proof = page.frameLocator('iframe').locator('#proof');
    await expect(proof).toHaveText('Recovered page');
    const pageUrl = page.url();
    await backToPageList(page);
    await showAllPages(page);
    const homeUrl = page.url();

    const home = await openPage(door, browser, created);
    await expect(home.frameLocator('iframe').locator('#proof')).toHaveText('Recovered page');
    // Build the Work and list forward entries while its catalog is still reachable.
    const secondPageUrl = home.url();
    await backToPageList(home);
    await expect(home).toHaveURL(homeUrl);
    await home.goBack();
    await expect(workLanding(home)).toBeVisible();
    await home.goBack();
    await expect(home).toHaveURL(secondPageUrl);
    const row = home.locator(`[data-page-id="${created.pageId}"]`).getByRole('link');
    const overview = await openPage(door, browser, created);
    await expect(overview.frameLocator('iframe').locator('#proof')).toHaveText('Recovered page');
    const workUnavailable = overview.getByRole('alert');
    const waitForOutage = async (tab: Page, route: 'page' | 'home') => {
      const unavailable = tab.getByRole(route === 'page' ? 'status' : 'alert').filter({
        hasText: 'Pages registration unavailable (404)',
      });
      await expect(unavailable).toBeVisible();
      const retry = route === 'page' ? 'Retry' : 'Try again';
      await expect(unavailable.getByRole('button', { name: retry, exact: true })).toBeVisible();
      await expect(unavailable.getByText('Trying again…', { exact: true })).toBeVisible();
      await expect(
        unavailable.getByText(
          'Work isn’t answering right now. This view will come back on its own.',
        ),
      ).toBeVisible();
      const returnLink = unavailable.getByRole('link', { name: 'Return to space', exact: true });
      await expect(returnLink).toHaveAttribute('href', '/page/');
      await returnLink.click({ trial: true });
      await expect
        .poll(() =>
          returnLink.evaluate((link) => {
            const style = getComputedStyle(link);
            return (
              style.opacity === '1' &&
              style.color === getComputedStyle(link.closest('.tmt-ui-notice')!).color
            );
          }),
        )
        .toBe(true);
      await tab.mouse.move(0, 0);
      await captureRecovery(tab, route);
    };

    await restartColab(world, door, async () => {
      await page.bringToFront();
      await page.goBack();
      await expect(page).toHaveURL(new URL('/page/', door.origin).href);
      await page.goBack();
      await waitForOutage(page, 'page');
      await expect(page).toHaveURL(pageUrl);

      await home.bringToFront();
      await home.goForward();
      await expect(home).toHaveURL(new URL('/page/', door.origin).href);
      await home.goForward();
      await waitForOutage(home, 'home');
      await expect(home).toHaveURL(homeUrl);

      // A reader who takes the in-app route during the outage reaches Work's retry view.
      await overview.bringToFront();
      const menu = await openShellMenu(overview);
      await menu
        .getByRole('link', { name: 'Work', exact: true })
        .and(menu.locator('a.tmt-ui-rail-item[data-id="colab"]'))
        .click();
      await expect(overview).toHaveURL(new URL('/page/', door.origin).href);
      await expect(
        workUnavailable.getByRole('heading', { name: 'Page unavailable', exact: true }),
      ).toBeVisible();
      await expect(
        workUnavailable.getByRole('button', { name: 'Try again', exact: true }),
      ).toBeVisible();
      await expect(
        workUnavailable.getByRole('link', { name: 'Return to space', exact: true }),
      ).toHaveAttribute('href', '/page/');
      await expect(workTabs(overview)).toHaveCount(0);
      await page.bringToFront();
    });
    await expect(proof).toHaveText('Recovered page', { timeout: 8_000 });
    await expect(page).toHaveURL(pageUrl);
    await home.bringToFront();
    await expect(row).toBeVisible({ timeout: 8_000 });
    await expect(home).toHaveURL(homeUrl);
    await overview.bringToFront();
    await workUnavailable.getByRole('button', { name: 'Try again', exact: true }).click();
    await expect(workLanding(overview)).toBeVisible({ timeout: 8_000 });
    await backToPageList(overview);
    await expect(overview).toHaveURL(homeUrl);
    await expect(
      overview.locator(`[data-page-id="${created.pageId}"]`).getByRole('link'),
    ).toBeVisible();
  });
});
