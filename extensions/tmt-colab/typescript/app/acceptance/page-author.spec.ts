import { pageAction, readerAction } from '../test/page-actions.js';
import { expect, test } from '@playwright/test';
import { mkdirSync, readFileSync } from 'node:fs';
import { pairBrowser, startDoor, openReaderLink } from './harness/browser.js';
import {
  annotationInput,
  composeChat,
  composerText,
  type CreatedPage,
  createPage,
  expectAsks,
  openChat,
  openPage,
  patchArgs,
  run,
  sendChat,
} from './harness/ask.js';
import { until } from './harness/process.js';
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
test("the Owner under the title gets the page's new Chat, comments and answers (#9439)", async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const author = await world.startAgent('page-first');
    const next = await world.startAgent('page-next');
    world.linkExtensions();
    const cli = (args: string[], stdin?: string, pane?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], stdin, pane));
    const created = cli(
      ['page', 'create', '--title', 'One owner', '--no-open'],
      '',
      author.pane,
    ) as CreatedPage;
    const blockIds = ['Read the first line.', 'Which heading should we use?'].map(
      (words, index) =>
        cli([
          'block',
          'insert',
          created.pageId,
          '--type',
          index ? 'question' : 'paragraph',
          '--text',
          words,
          ...(index
            ? [
                '--props',
                JSON.stringify({
                  kind: 'single',
                  choices: ['Keep it', 'Change it'],
                  description: 'The current one wraps on a phone.',
                }),
              ]
            : []),
        ]).blockIds[0] as string,
    );
    const block = (index: number) => page.locator(`[data-block-id="${blockIds[index]}"]`);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'owner-picker', { talk: true });
    const page = await openPage(door, browser, created);
    const read = () => cli(['page', 'read', created.pageId]);
    const owner = page.locator('.page-mobile-title:visible .page-meta-owner');
    const choose = async (name: string) => {
      await owner.click();
      const panel = page.getByRole('dialog', { name: 'Change owner' });
      await panel.getByRole('button', { name, exact: true }).click();
      await panel.getByRole('button', { name: 'Done', exact: true }).click();
      await expect(owner).toHaveText('Owner ' + name);
    };
    await expect(owner).toHaveText('Owner ' + author.name);
    expect(read().owner).toEqual({ id: author.id, name: author.name });

    // The first message goes to the agent that made the page, and stays its own.
    await sendChat(page, await composeChat(page, author, 'For the first owner'));
    await until(() => author.received().length === 1, 'the first owner got the first message');
    await choose(next.name);
    expect(read()).toMatchObject({
      owner: { id: next.id, name: next.name },
      originalAuthor: author.name,
    });

    for (const [index, words] of ['before a reload', 'after a reload'].entries()) {
      if (index) await page.reload();
      await sendChat(page, await composeChat(page, next, `Chat ${words}`));
      await until(() => next.received().length === index + 1, `the new owner got Chat ${words}`);
      expect(next.received().at(-1)!.message).toContain(`Chat ${words}`);
    }
    await block(0).hover();
    await block(0).getByRole('button', { name: 'Comment on block', exact: true }).click();
    const window = page.getByRole('dialog', { name: 'Annotate selection' });
    const comment = await annotationInput(window, next.name);
    await expect.poll(() => composerText(comment)).toBe(`@${next.name} `);
    await comment.pressSequentially('A comment for the new owner');
    await expectAsks(window, next.name);
    await window.getByRole('button', { name: 'Comment', exact: true }).click();
    await until(() => next.received().length === 3, 'the new owner got the comment');
    const card = block(1).getByRole('group', { name: 'Which heading should we use?' });
    await card.getByLabel('Keep it', { exact: true }).check();
    await card.getByRole('button', { name: 'Send' }).click();
    await until(() => next.received().length === 4, 'the new owner got the answer');
    expect(author.received()).toHaveLength(1);

    // No owner: nobody is asked by itself.
    await choose('Unassigned');
    expect(read().owner).toBeUndefined();
    await openChat(page);
    const chat = await annotationInput(page.getByTestId('chat-panel'));
    await expect.poll(() => composerText(chat)).toBe('');
    // Both commands set the same Owner.
    cli(['page', 'set', created.pageId, '--owner', author.name]);
    await expect(owner).toHaveText('Owner ' + author.name);
    cli(['page', 'creator', created.pageId, next.name]);
    await expect(owner).toHaveText('Owner ' + next.name);
    expect(read().owner).toEqual({ id: next.id, name: next.name });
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
