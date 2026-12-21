import { pageAction, readerAction } from '../test/page-actions.js';
import { expect, test } from '@playwright/test';
import { mkdirSync, readFileSync } from 'node:fs';
import { pairBrowser, startDoor, openReaderLink } from './harness/browser.js';
import { patchArgs, createPage, openPage, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

test('About shows the configured retention period for each page (#8453)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'about-owner');
    for (const days of [30, null]) {
      const created = createPage(world, 'Retention', '<p>Keep this</p>');
      if (days === null)
        run(world, world.binaries.colab, ['retention', created.pageId, 'forever', '--json']);
      const page = await openPage(door, browser, created);
      await (await pageAction(page, 'About this page')).click();
      await expect(page.locator('.tmt-ui-drawer[data-panel="about"] .retention-hint')).toHaveText(
        days === null ? 'kept forever' : '30-day retention',
      );
      await page.close();
    }
  });
});
test('the Work owner changes without redirecting the page creator or default recipient', async () => {
  await withWorld(async (world) => {
    const creator = await world.startAgent('page-creator');
    const assignee = await world.startAgent('page-assignee');
    const created = createPage(world, 'Assignment', '<p>Assignment</p>', creator.pane);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'owner-picker');
    const page = await openPage(door, browser, created);
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, created.pageId, '--json']));
    const before = cli('page', 'read');
    expect(before.originalAuthor).toBe(creator.name);
    const owner = page.locator('.page-mobile-title:visible .page-meta-owner');
    const panel = page.getByRole('dialog', { name: 'Change owner' });
    for (const name of [assignee.name, 'Unassigned']) {
      await owner.click();
      await panel.getByRole('button', { name, exact: true }).click();
      await panel.getByRole('button', { name: 'Done', exact: true }).click();
      await expect(owner).toHaveText('Owner ' + name);
      expect(cli('show').page.owner).toEqual(
        name === assignee.name ? { id: assignee.id, name } : undefined,
      );
      const after = cli('page', 'read');
      expect(after.creator).toEqual(before.creator);
      expect(after.creationRecipient).toEqual(before.creationRecipient);
      expect(after.originalAuthor).toBe(creator.name);
    }
  });
});

test('original author survives later publishing and owner reload and reads to a reader without becoming a recipient', async () => {
  await withWorld(async (world) => {
    const creator = await world.startAgent('author-creator');
    const publisher = await world.startAgent('author-publisher');
    const created = createPage(world, 'Author record', '<h1>Created source</h1>', creator.pane);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'author-viewer');
    const page = await openPage(door, browser, created);
    // The bar names no author (#6611): About names the original author.
    const author = async () => {
      await expect(page.locator('.tmt-ui-topbar:visible .tmt-ui-caption')).toHaveCount(0);
      await (await pageAction(page, 'About this page')).click();
      await expect(page.locator('.page-attribution')).toContainText(
        `Original author${creator.name}`,
      );
      await page.getByRole('button', { name: 'Close About this page', exact: true }).click();
    };
    await author();
    // Browser Save carries no CLI label, so it removes the previous one; the original stays.
    await (await pageAction(page, 'Source')).click();
    const source = page.locator('.tmt-ui-drawer[data-panel=source]');
    await source
      .getByRole('textbox', { name: 'Page source', exact: true })
      .fill('<h1>Browser source</h1>');
    await source.getByRole('button', { name: 'Save source' }).click();
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Browser source' }),
    ).toBeVisible();
    await author();
    const read = JSON.parse(
      run(world, world.binaries.colab, ['page', 'read', created.pageId, '--json']),
    );
    run(
      world,
      world.binaries.colab,
      patchArgs(world, created.pageId, [
        '--file',
        '-',
        '--expected-revision',
        read.revision,
        '--json',
      ]),
      '<h1>Later source</h1>',
      publisher.pane,
    );
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Later source' }),
    ).toBeVisible();
    await author();
    await page.reload();
    await (await pageAction(page, 'About this page')).click();
    await expect(page.locator('.page-attribution')).toContainText(`Original author${creator.name}`);
    await expect(page.locator('.page-attribution')).toContainText(
      `Latest publisher${publisher.name}`,
    );
    const captures = process.env.COLAB_AUTHOR_NATIVE_CAPTURE_DIR;
    if (captures) {
      mkdirSync(captures, { recursive: true });
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 844 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
          await page.screenshot({ path: `${captures}/${width}-${theme}-owner.png` });
        }
      }
    }
    await page.setViewportSize({ width: 1440, height: 844 });
    await page.getByRole('button', { name: 'Close About this page', exact: true }).click();
    await (await pageAction(page, 'Export page')).click();
    const pending = page.waitForEvent('download');
    await page.getByRole('button', { name: /Download manifest.json/ }).click();
    const downloaded = await pending;
    expect(await downloaded.failure()).toBeNull();
    const manifest = JSON.parse(readFileSync((await downloaded.path())!, 'utf8'));
    expect(manifest.originalAuthor).toBe(creator.name);
    expect(manifest.publisherAgent).toBe(publisher.name);
    await page.locator('.tmt-ui-drawer[data-panel="export"] .tmt-ui-drawer-header button').click();
    run(world, world.binaries.colab, ['share', 'mode', created.pageId, 'link', '--yes', '--json']);
    const link = JSON.parse(
      run(world, world.binaries.colab, ['share', 'link', 'add', created.pageId, '--yes', '--json']),
    );
    const reader = await openReaderLink(world, door, link.readerPath, 'author-reader');
    await expect(reader.page.locator('.tmt-ui-caption')).toHaveText(`By ${creator.name}`);
    await (await readerAction(reader.page, 'Info')).click();
    await expect(reader.page.locator('.page-attribution')).toContainText(
      `Latest publisher${publisher.name}`,
    );
    await expect(reader.page.locator('textarea, [data-testid=ask-action]')).toHaveCount(0);
    if (captures) {
      for (const width of [1440, 390]) {
        await reader.page.setViewportSize({ width, height: 844 });
        for (const theme of ['light', 'dark']) {
          await reader.page.evaluate(
            (value) => (document.documentElement.dataset.theme = value),
            theme,
          );
          await reader.page.screenshot({ path: `${captures}/${width}-${theme}-reader.png` });
        }
      }
    }
    expect(creator.received()).toHaveLength(0);
    expect(publisher.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
  });
});
